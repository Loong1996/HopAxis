package control

import (
	"bufio"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

const (
	liveLibraryKey   = "plugin.live2d/library-v2"
	liveLibraryLimit = 24 << 20
	liveRuntimeLimit = 8 << 20
	liveHeaderLimit  = 4096
)

// Only the revision and reviewed digests travel with the database. An import
// cannot install executable bytes or choose any path on a destination host.
type liveRecord struct {
	Revision string
	Bundle   string
	Runtime  string
	Preset   bool
}

type liveReview struct {
	Expected    string `json:"expected"`
	Action      string `json:"action"`
	Size        int64  `json:"size"`
	RuntimeSize int64  `json:"runtime_size"`
	Bundle      string `json:"bundle_sha256"`
	Runtime     string `json:"runtime_sha256"`
	Licensed    bool   `json:"licensed"`
	Reviewed    bool   `json:"reviewed_runtime"`
	lifecycleApproval
}

type liveStatus struct {
	Revision    string       `json:"revision"`
	Stored      bool         `json:"stored"`
	Locked      bool         `json:"locked"`
	HostRuntime bool         `json:"host_runtime"`
	PinRequired bool         `json:"pin_required"`
	Available   bool         `json:"available"`
	Bundle      string       `json:"bundle_sha256,omitempty"`
	Runtime     string       `json:"runtime_sha256,omitempty"`
	License     string       `json:"license,omitempty"`
	Looks       []widgetLook `json:"looks,omitempty"`
}

type widgetAssets struct {
	loading  sync.Mutex
	changing atomic.Bool
	current  atomic.Pointer[widgetSnapshot]
}

// A request holds one immutable generation from audience and grant checks
// through content selection and CSP generation, even during replacement.
type widgetSnapshot struct {
	record      liveRecord
	looks       []widgetLook
	runtime     string
	runtimeHash string
	binding     string
	license     string
	digest      string
	payload     []byte
	commitment  string
}

func liveLocked() bool {
	return os.Getenv("HOPAXIS_LIVE2D_BUNDLE") != "" || os.Getenv("HOPAXIS_LIVE2D_SHA256") != ""
}
func (s *Server) liveDir(revision string) string {
	return filepath.Join(s.options.DataDir, "widget-library", revision)
}
func liveDigest(pin string) bool {
	_, err := hex.DecodeString(pin)
	return len(pin) == 64 && strings.ToLower(pin) == pin && err == nil
}

func (s *Server) readLiveSnapshot(record liveRecord) (*widgetSnapshot, error) {
	path, pin := os.Getenv("HOPAXIS_LIVE2D_BUNDLE"), os.Getenv("HOPAXIS_LIVE2D_SHA256")
	host := liveLocked()
	invalid := problem(422, "素材库不可用，请检查 v2 格式、文件权限及独立核验的 SHA-256")
	dir := s.liveDir(record.Revision)
	if !host {
		if !panelUploadID.MatchString(record.Revision) || !panelPrivate(filepath.Dir(dir), true) || !panelPrivate(dir, true) {
			return nil, invalid
		}
		path, pin = filepath.Join(dir, "assets"), record.Bundle
	}
	data, e := plugins.ReadLiveBundle(path, pin)
	if e != nil {
		return nil, invalid
	}
	a := &widgetSnapshot{record: record, license: data.License, digest: pin}
	cubism := false
	for _, v := range data.Looks {
		a.looks = append(a.looks, widgetLook{v.Character, v.Costume, v.Cubism()})
		cubism = cubism || v.Cubism()
	}
	var runtime []byte
	if cubism {
		file, allowed := os.Getenv("HOPAXIS_LIVE2D_RUNTIME"), os.Getenv("HOPAXIS_LIVE2D_RUNTIME_SHA256")
		a.runtime = allowed
		if !host {
			if !liveDigest(record.Runtime) || (allowed != "" && record.Runtime != allowed) || record.Preset && file != "" || !record.Preset && (file == "" || allowed == "") {
				return nil, problem(409, "Cubism 素材需要独立审核的运行时，且须符合本机授权")
			}
			if record.Preset {
				file = filepath.Join(dir, "renderer")
			}
			a.runtime = record.Runtime
		}
		runtime, e = plugins.ReadLiveRuntime(file, a.runtime)
		if e != nil || len(runtime)+liveBytes(data) > 16<<20 || !host && record.Preset && !plugins.ValidWebPreset(runtime) {
			return nil, problem(422, "运行时格式、摘要或总大小不符，请使用同版离线工具单独制作并核验运行时")
		}
		hash := sha256.Sum256(runtime)
		a.runtimeHash = base64.StdEncoding.EncodeToString(hash[:])
	} else if !host && (record.Runtime != "" || record.Preset) {
		return nil, problem(422, "PNG 素材库不能附加运行时")
	}
	packed, err := json.Marshal(frameOptions{Kind: "live2d", Bundle: data, Runtime: runtime})
	if err != nil {
		return nil, invalid
	}
	a.payload = packed
	a.binding = identity.Hash(pin + "/" + a.runtime)
	a.commitment = fmt.Sprintf("%x", sha256.Sum256(packed))
	return a, nil
}

func (s *Server) liveSnapshot(tx *sql.Tx) *widgetSnapshot {
	var record liveRecord
	if !liveLocked() && tgLoad(tx, liveLibraryKey, &record) != nil {
		return &widgetSnapshot{}
	}
	a := &s.widgetAssets
	if current := a.current.Load(); current != nil && current.record == record {
		return current
	}
	a.loading.Lock()
	defer a.loading.Unlock()
	if current := a.current.Load(); current != nil && current.record == record {
		return current
	}
	next, err := s.readLiveSnapshot(record)
	if err != nil {
		next = &widgetSnapshot{record: record}
	}
	a.current.Store(next)
	return next
}

func (s *Server) liveStatus(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅限主管理员操作")
	}
	tx, e := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	a := s.liveSnapshot(tx)
	return liveStatus{
		Revision: a.record.Revision, Stored: a.record.Bundle != "", Locked: liveLocked(),
		HostRuntime: os.Getenv("HOPAXIS_LIVE2D_RUNTIME") != "", PinRequired: os.Getenv("HOPAXIS_LIVE2D_RUNTIME_SHA256") != "",
		Available: a.digest != "", Bundle: a.digest, Runtime: a.runtime, License: a.license, Looks: a.looks,
	}, nil
}

func (s *Server) removeLive(rev string) {
	if !panelUploadID.MatchString(rev) {
		return
	}
	dir := s.liveDir(rev)
	if !panelPrivate(filepath.Dir(dir), true) || !panelPrivate(dir, true) {
		return
	}
	for _, name := range []string{"assets", "renderer"} {
		_ = os.Remove(filepath.Join(dir, name))
	}
	_ = os.Remove(dir)
}

func liveWrite(dir, name string, r io.Reader, n int64) error {
	f, e := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = io.CopyN(f, r, n)
	return errors.Join(e, f.Sync(), f.Close())
}

// No multipart filenames, user paths, URL imports or arbitrary renderer
// choice. The fixed first JSON line is bounded separately from the two
// byte streams, and the latter are never placed in logs or database rows.
func (s *Server) liveUpload(w http.ResponseWriter, r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅限主管理员操作")
	}
	if liveLocked() {
		return nil, problem(409, "本机已指定素材来源，网页不能覆盖")
	}
	if r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("X-HopAxis-Library") != "2" {
		return nil, problem(415, "请使用看板素材导入表单")
	}
	const limit = liveLibraryLimit + liveRuntimeLimit + liveHeaderLimit
	invalid := problem(422, "请核对素材格式、摘要、文件大小和授权声明")
	if r.ContentLength == 0 || r.ContentLength > limit {
		return nil, invalid
	}
	if !s.widgetAssets.changing.CompareAndSwap(false, true) {
		return nil, problem(409, "正在处理另一份看板素材")
	}
	defer s.widgetAssets.changing.Store(false)
	input := bufio.NewReaderSize(http.MaxBytesReader(w, r.Body, limit), liveHeaderLimit)
	header, e := input.ReadSlice('\n')
	var cmd liveReview
	if e != nil || !plugins.DecodeStrict(header, &cmd) || !cmd.Confirm || cmd.Size < 0 || cmd.Size > liveLibraryLimit {
		return nil, invalid
	}
	// Some reverse proxies stream the request without a Content-Length.
	runtimeSize := cmd.RuntimeSize
	if runtimeSize < 0 || runtimeSize > liveRuntimeLimit || r.ContentLength >= 0 && r.ContentLength != int64(len(header))+cmd.Size+runtimeSize {
		return nil, invalid
	}
	next := liveRecord{Revision: identity.Random(), Bundle: cmd.Bundle, Runtime: cmd.Runtime, Preset: runtimeSize != 0}
	current := liveRecord{}
	if err := tgLoad(s.db, liveLibraryKey, &current); err != nil {
		return nil, err
	}
	conflict := problem(409, "看板素材已变化，请重新打开配置")
	if current.Revision != cmd.Expected {
		return nil, conflict
	}
	snapshot := &widgetSnapshot{record: next}
	keep := false
	if cmd.Action == "save" {
		if !cmd.Licensed || !liveDigest(cmd.Bundle) || cmd.Size == 0 || (cmd.Runtime != "" && (!cmd.Reviewed || !liveDigest(cmd.Runtime))) || next.Preset && (cmd.Runtime == "" || os.Getenv("HOPAXIS_LIVE2D_RUNTIME") != "") {
			return nil, invalid
		}
		dir := s.liveDir(next.Revision)
		base := filepath.Dir(dir)
		writeErr := problem(409, "无法保存素材，请核对控制器私有数据目录及可用空间")
		if os.MkdirAll(base, 0700) != nil || !panelPrivate(base, true) || os.Mkdir(dir, 0700) != nil {
			return nil, writeErr
		}
		defer func() {
			if !keep {
				s.removeLive(next.Revision)
			}
		}()
		if liveWrite(dir, "assets", input, cmd.Size) != nil || next.Preset && liveWrite(dir, "renderer", input, runtimeSize) != nil {
			return nil, writeErr
		}
		if syncDirectory(dir) != nil || syncDirectory(base) != nil || syncDirectory(s.options.DataDir) != nil {
			return nil, writeErr
		}
		snapshot, e = s.readLiveSnapshot(next)
		if e != nil {
			return nil, e
		}
	} else if cmd.Action != "remove" || current.Bundle == "" || cmd.Bundle != "" || cmd.Runtime != "" || cmd.Size != 0 || next.Preset {
		return nil, invalid
	}
	if _, err := input.ReadByte(); err != io.EOF {
		return nil, invalid
	}
	e = s.approveLifecycle(r, cmd.lifecycleApproval, func(tx *sql.Tx) error {
		var prev liveRecord
		if err := tgLoad(tx, liveLibraryKey, &prev); err != nil {
			return err
		}
		if prev != current || liveLocked() {
			return conflict
		}
		widget, err := widgetRead(tx, liveID)
		if err != nil {
			return err
		}
		if widget.Settings.Source == "local" {
			if err = resetWidget(tx, liveID); err != nil {
				return err
			}
		}
		if err = persist.Save(tx, liveLibraryKey, next); err != nil {
			return err
		}
		return audit(tx, "admin", "widget_library_"+cmd.Action, liveID)
	}, func() { s.widgetAssets.current.Store(snapshot) })
	if e != nil {
		return nil, e
	}
	keep = true
	if current.Bundle != "" {
		s.removeLive(current.Revision)
	}
	return map[string]string{"revision": next.Revision}, nil
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /plugins/widgets/library", s.liveStatus)
		m.HandleFunc("POST /api/v2/plugins/widgets/library", func(w http.ResponseWriter, r *http.Request) {
			v, e := s.liveUpload(w, r)
			write(w, v, e)
		})
	}})
}
