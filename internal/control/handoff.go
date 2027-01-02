package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Every request, including Node exchange, is drained before taking the last
// snapshot. The same gate covers all handlers created by this Server.
type handoffState struct {
	gate    sync.RWMutex
	stopped bool
	offer   migrationOffer // guarded by Server.mu while accepting requests
}

// The caller owns the write gate and has already fenced new work with
// handoff.stopped or updates.draining. A cancelled DNS or route monitor
// may still need its last read lease to unwind. Wait without the writer,
// then take it back before checking the snapshot and making any changes.
func (s *Server) drainFencedWorkers() {
	s.stop()
	s.handoff.gate.Unlock()
	defer s.handoff.gate.Lock()
	s.workers.Wait()
}

const retiredDir = "handed-off"

type HandoffRecord struct {
	Driver      string    `json:"driver,omitempty"`
	Revision    int64     `json:"revision"`
	Fingerprint string    `json:"fingerprint"`
	Digest      string    `json:"sha256"`
	At          time.Time `json:"at"`
}
type HandoffRequest struct {
	Claim       *MigrationClaim `json:"claim,omitempty"`
	Driver      string          `json:"driver,omitempty"`
	Schema      string          `json:"schema,omitempty"`
	Revision    *int64          `json:"revision"`
	Fingerprint string          `json:"fingerprint"`
	Passphrase  string          `json:"passphrase"`
	Retire      bool            `json:"retire"`
}

type HandoffInfo struct {
	Driver      string `json:"driver"`
	Schema      string `json:"schema,omitempty"`
	Revision    int64  `json:"revision"`
	Fingerprint string `json:"fingerprint"`
	Version     string `json:"version"`
	CustomTLS   bool   `json:"custom_tls"`
	OTP         bool   `json:"otp"`
	Busy        bool   `json:"busy"`
}

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /handoff", s.handoffInfo)
	}})
}

func (s *Server) handoffInfo(_ *http.Request) (any, error) {
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	d, err := active(s.db)
	if err != nil {
		return nil, err
	}
	factor, err := readAdminFactor(s.db)
	if err != nil {
		return nil, err
	}
	info := HandoffInfo{Driver: "sqlite", Revision: cur.Revision, Fingerprint: s.fingerprint,
		Version: s.options.Version, CustomTLS: s.options.CertFile != "", OTP: factor.Mode == "enabled", Busy: d.Job.ID != ""}
	if s.db.External() {
		info.Driver, err = s.db.ExternalDriver()
		info.Schema = persist.ExternalArchiveSchema()
	}
	return info, err
}

// This fence lives outside the database. A restore on the new host therefore
// does not inherit a disabled state. A partial or malformed marker fails shut.
func checkHandoff(dir string) error {
	_, err := os.Lstat(filepath.Join(dir, retiredDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("控制器已交接，禁止重启旧写入端；请检查数据目录下的 handed-off 回执")
}

func RetiredSource(dir string) (HandoffRecord, error) {
	var rec HandoffRecord
	raw, err := os.ReadFile(filepath.Join(dir, retiredDir, "receipt.json"))
	if err != nil {
		return rec, err
	}
	if json.Unmarshal(raw, &rec) != nil || rec.Revision < 0 || len(rec.Digest) != 64 || len(rec.Fingerprint) != 64 || rec.At.IsZero() {
		return rec, errors.New("交接回执无效")
	}
	return rec, nil
}

func (s *Server) withHandoff(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.databaseProgress(w, r) {
			return
		}
		if r.Method == http.MethodPost && (r.URL.Path == "/api/v2/handoff" || r.URL.Path == "/api/v2/handoff/takeover") {
			if e := s.exportHandoff(w, r); e != nil {
				write(w, nil, e)
			}
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/v2/node/events" {
			s.managementEvents(w, r)
			return
		}
		s.handoff.gate.RLock()
		defer s.handoff.gate.RUnlock()
		if s.updates.draining && r.URL.Path != "/healthz" && !(r.Method == "GET" && r.URL.Path == "/api/v2/updates") {
			write(w, nil, problem(503, "控制器正在切换版本，请稍后刷新"))
			return
		}
		if s.handoff.stopped {
			write(w, nil, problem(503, "控制器已停止写入，请连接接管后的实例"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// capture receives the encrypted backup locally before any bytes are sent
// to the caller. Record copy errors also when ServeContent drops the error.
type capture struct {
	header http.Header
	w      io.Writer
	status int
	err    error
}

func (c *capture) Header() http.Header { return c.header }
func (c *capture) WriteHeader(n int)   { c.status = n }
func (c *capture) Write(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	n, e := c.w.Write(p)
	c.err = e
	return n, e
}
func syncDirectory(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}

func (s *Server) exportHandoff(w http.ResponseWriter, r *http.Request) error {
	paired := r.URL.Path == "/api/v2/handoff/takeover"
	if !paired && !s.primaryAdmin(r) {
		return problem(403, "交接需要管理员登录")
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/json" {
		return problem(415, "请使用 application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var req HandoffRequest
	if e := decode(r, &req); e != nil {
		return e
	}
	if paired && !s.validReceiver(req) {
		return problem(403, "迁移审批未完成或已失效")
	}
	if s.options.HAEnabled() {
		return problem(409, haMaintenance)
	}
	if !req.Retire || req.Revision == nil || req.Fingerprint != s.fingerprint || len(req.Passphrase) < 16 || len(req.Passphrase) > 1024 {
		return problem(400, "请确认源控制器指纹、目录版本、独立加密口令和停写操作")
	}
	s.handoff.gate.Lock()
	defer s.handoff.gate.Unlock()
	if s.updates.draining {
		return problem(409, "正在切换版本，请等待更新完成")
	}
	if s.handoff.stopped {
		return problem(409, "控制器已经交接或正在等待本机恢复")
	}
	if paired && !s.validReceiver(req) || !paired && !s.primaryAdmin(r) {
		return problem(403, "管理员会话已过期")
	}
	if !paired {
		if e := s.requireRecent(r); e != nil {
			return e
		}
	}
	if e := ensureNoWaves(s.db); e != nil {
		return e
	}
	if e := checkHandoff(s.options.DataDir); e != nil {
		return e
	}
	if s.db.External() {
		driver, err := s.db.ExternalDriver()
		if err != nil {
			return err
		}
		if req.Driver != driver || req.Schema != persist.ExternalArchiveSchema() {
			return problem(409, "请使用同一引擎、匹配版本的目标空库接收交接")
		}
	} else if req.Driver != "" || req.Schema != "" {
		return problem(409, "SQLite 控制器只能向本地 SQLite 空目录交接")
	}
	cur, e := current(s.db)
	if e != nil {
		return e
	}
	if cur.Revision != *req.Revision {
		return problem(409, "源目录版本已改变，请重新核对")
	}
	d, e := active(s.db)
	if e != nil {
		return e
	}
	if d.Job.ID != "" {
		return problem(409, "作业未结束，暂不能交接")
	}
	ssh, err := pendingSSH(s.db)
	if err != nil {
		return err
	}
	if len(ssh) > 0 {
		return problem(409, "SSH 安装未结束，暂不能交接")
	}
	if e = r.Context().Err(); e != nil {
		return e
	}
	if paired {
		if e = s.readyToUpdate(s.db, *req.Revision); e != nil {
			return e
		}
		if e = s.validateClaimScope(s.db, s.handoff.offer); e != nil {
			return e
		}
	}
	dir, e := os.MkdirTemp(s.options.DataDir, ".transfer-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	f, e := os.OpenFile(filepath.Join(dir, "controller.db.age"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()

	// Stop the alert, commerce and scheduling workers too. If staging fails
	// without writing the fence the original process must be restarted. Never
	// automatically resume a writer after an ambiguous network failure.
	s.handoff.stopped = true
	// Event streams do not hold the write fence. Drain their long-lived
	// management sessions as well so the old socket can be handed to relay.
	s.CloseManagementEvents()
	s.drainFencedWorkers()
	cur, e = current(s.db)
	if e != nil {
		return e
	}
	d, e = active(s.db)
	if e != nil {
		return e
	}
	if cur.Revision != *req.Revision || d.Job.ID != "" {
		return problem(409, "作业状态已改变，未交接。请重新启动原控制器")
	}
	if paired {
		if e = s.readyToUpdate(s.db, *req.Revision); e != nil {
			return e
		}
		if e = s.validateClaimScope(s.db, s.handoff.offer); e != nil {
			return e
		}
		if e = persist.Save(s.db, takeoverKey, s.handoff.offer.Record); e != nil {
			return e
		}
	}
	if err := audit(s.db, "admin", "handoff", fmt.Sprint(cur.Revision)); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Minute)
	defer cancel()
	sum := sha256.New()
	var size int64
	if s.db.External() {
		if e = s.writeExternalBackup(ctx, f, req.Passphrase); e != nil {
			return e
		}
		if _, e = f.Seek(0, io.SeekStart); e != nil {
			return e
		}
		if size, e = io.Copy(sum, f); e != nil {
			return e
		}
	} else {
		data, e := json.Marshal(map[string]string{"passphrase": req.Passphrase})
		if e != nil {
			return e
		}
		backupReq, _ := http.NewRequestWithContext(context.WithoutCancel(r.Context()), "POST", "/api/v2/backup/encrypted", strings.NewReader(string(data)))
		out := &capture{header: make(http.Header), w: io.MultiWriter(f, sum)}
		if err := s.backup(out, backupReq); err != nil {
			return err
		}
		if out.err != nil {
			return out.err
		}
		if out.status != http.StatusOK {
			return errors.New("生成交接快照失败")
		}
		if err := f.Sync(); err != nil {
			return err
		}
		size, e = f.Seek(0, io.SeekCurrent)
		if e != nil || size <= 0 || out.header.Get("Content-Length") != fmt.Sprint(size) {
			return errors.New("交接快照长度不一致")
		}
	}
	rec := HandoffRecord{Driver: req.Driver, Revision: cur.Revision, Fingerprint: s.fingerprint, Digest: hex.EncodeToString(sum.Sum(nil)), At: time.Now().UTC()}
	receipt, e := os.OpenFile(filepath.Join(dir, "receipt.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if e = json.NewEncoder(receipt).Encode(rec); e == nil {
		e = receipt.Sync()
	}
	closed := receipt.Close()
	if e != nil || closed != nil {
		return errors.Join(e, closed)
	}
	if e = syncDirectory(dir); e != nil {
		return e
	}
	if _, e = f.Seek(0, io.SeekStart); e != nil {
		return e
	}
	if e = os.Rename(dir, filepath.Join(s.options.DataDir, retiredDir)); e != nil {
		return e
	}
	if e = syncDirectory(s.options.DataDir); e != nil {
		return e
	}
	if s.db.External() {
		// Fence the primary too, even if the old installation is started
		// with a different local data directory. Send no bytes on failure.
		if e = s.db.RetireExternal(ctx); e != nil {
			return e
		}
		w.Header().Set("X-HopAxis-Driver", rec.Driver)
	}
	// The old process is now fenced even on restart. A dropped download can be
	// recovered only from this source's final encrypted file and receipt.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprint(size))
	w.Header().Set("X-HopAxis-SHA256", rec.Digest)
	w.Header().Set("X-HopAxis-Revision", fmt.Sprint(cur.Revision))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
	return nil
}
