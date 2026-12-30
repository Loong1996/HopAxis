//go:build hopaxis_lite && linux

package nativepack

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

const Split = true
const maxBinary = 32 << 20

// Set by the build that also compiled the native modules. Store the pins
// inside the host instead of trusting a manifest downloaded alongside code.
var Pins string

type config struct {
	root, version, offline, source string
	official                       bool
	records                        map[string]Record
}

var active atomic.Pointer[config]
var slots = make(chan struct{}, 6)

func Configure(data, version string, official bool) error {
	arch := runtime.GOARCH
	if arch == "arm" {
		arch = "armv7"
	}
	specifier := strings.Split(Pins, ",")
	if len(specifier) != len(IDs)+2 || version != specifier[0] || arch != specifier[1] || !spec.ValidVersion(version) && version != "dev" {
		return errors.New("精简控制器缺少同版本与架构的组件指纹，请使用正式构建入口")
	}
	base, err := filepath.Abs(data)
	if err != nil {
		return err
	}
	cfg := &config{root: filepath.Join(base, "native-modules", version), version: version, records: map[string]Record{}, offline: os.Getenv("HOPAXIS_MODULE_DIR"), official: official}
	switch {
	case cfg.offline != "":
		if !filepath.IsAbs(cfg.offline) || filepath.Clean(cfg.offline) != cfg.offline {
			return errors.New("HOPAXIS_MODULE_DIR 须为本机可信目录的规范绝对路径")
		}
		cfg.source = "local"
	case os.Getenv("HOPAXIS_MIRRORS") != "":
		cfg.source = "mirror"
	case official && os.Getenv("HOPAXIS_MIRROR_ONLY") != "1" && version != "dev":
		cfg.source = "official"
	default:
		cfg.source = "none"
	}
	for i, id := range IDs {
		pin := specifier[i+2]
		b, e := hex.DecodeString(pin)
		if e != nil || len(b) != sha256.Size || pin != strings.ToLower(pin) {
			return errors.New("构建内的组件摘要无效")
		}
		cfg.records[id] = Record{ID: id, File: "hopaxis-module-" + id + "-linux-" + arch + ".gz", Digest: pin, Source: cfg.source}
	}
	for _, dir := range []string{filepath.Dir(cfg.root), cfg.root} {
		if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
			return e
		}
		info, e := os.Lstat(dir)
		if e != nil || !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return errors.New("组件目录必须由当前用户独占，权限 0700")
		}
	}
	active.Store(cfg)
	return nil
}
func (c *config) binary(id string) string { return filepath.Join(c.root, id) }
func verified(path, digest string) (*os.File, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	info, e := f.Stat()
	if e == nil && info.Mode() == 0500 && info.Size() > 0 && info.Size() <= maxBinary && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) {
		h := sha256.New()
		if n, e := io.Copy(h, io.LimitReader(f, maxBinary+1)); e == nil && n == info.Size() && hex.EncodeToString(h.Sum(nil)) == digest {
			return f, nil
		}
	}
	_ = f.Close()
	return nil, Missing
}
func (c *config) status(id string) Record {
	v, ok := c.records[id]
	if !ok {
		return Record{}
	}
	f, e := verified(c.binary(id), v.Digest)
	switch {
	case e == nil:
		v.State = "ready"
		if st, e := f.Stat(); e == nil {
			v.Size = st.Size()
		}
		f.Close()
	case os.IsNotExist(e):
		v.State = "missing"
	default:
		v.State = "invalid"
	}
	return v
}
func Inventory() []Record {
	c := active.Load()
	var out []Record
	if c != nil {
		for _, id := range IDs {
			out = append(out, c.status(id))
		}
	}
	return out
}
func Ready(id string) bool {
	c := active.Load()
	return !Known(id) || c != nil && c.status(id).State == "ready"
}

type staged struct {
	conf     *config
	snapshot Record
	temp     string
	remove   bool
	original os.FileInfo
}

func (s *staged) Close() {
	if s.temp != "" {
		_ = os.Remove(s.temp)
	}
}
func (s *staged) Commit() error {
	if s.conf != active.Load() || s.conf.status(s.snapshot.ID) != s.snapshot {
		return errors.New("组件状态已改变，请重新检查")
	}
	path := s.conf.binary(s.snapshot.ID)
	if s.original != nil {
		st, err := os.Lstat(path)
		if err != nil || !os.SameFile(st, s.original) || st.Mode() != s.original.Mode() || st.Size() != s.original.Size() || st.Sys().(*syscall.Stat_t).Ctim != s.original.Sys().(*syscall.Stat_t).Ctim {
			return errors.New("组件文件在确认后已被替换，请重新核对")
		}
	}
	if s.remove {
		if err := os.Remove(path); err != nil {
			return err
		}
	} else {
		f, e := verified(s.temp, s.snapshot.Digest)
		if e != nil {
			return Missing
		}
		f.Close()
		if s.snapshot.State == "missing" {
			// A file placed here after the preview must never be overwritten.
			if e = os.Link(s.temp, path); e != nil {
				return e
			}
			s.Close()
		} else {
			if e = os.Rename(s.temp, path); e != nil {
				return e
			}
		}
		s.temp = ""
	}
	folder, e := os.Open(s.conf.root)
	if e != nil {
		return e
	}
	defer folder.Close()
	return folder.Sync()
}
func (s *staged) consume(r io.Reader) error {
	br := bufio.NewReader(io.LimitReader(r, maxBinary+1))
	gz, err := gzip.NewReader(br)
	if err != nil {
		return Missing
	}
	defer gz.Close()
	gz.Multistream(false)
	f, e := os.CreateTemp(s.conf.root, ".component-")
	if e != nil {
		return e
	}
	s.temp = f.Name()
	ok := false
	defer func() {
		f.Close()
		if !ok {
			s.Close()
			s.temp = ""
		}
	}()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(gz, maxBinary+1))
	if e != nil || n == 0 || n > maxBinary || hex.EncodeToString(h.Sum(nil)) != s.snapshot.Digest {
		return Missing
	}
	if _, e = br.ReadByte(); e != io.EOF {
		return Missing
	}
	if err = f.Chmod(0500); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	ok = true
	return nil
}
func prepare(ctx context.Context, r PackageRequest) (Candidate, error) {
	c := active.Load()
	if c == nil {
		return nil, Missing
	}
	row := c.status(r.ID)
	if r.Digest != row.Digest {
		return nil, errors.New("请核对同版本的原生组件摘要")
	}
	item := &staged{conf: c, snapshot: row, remove: r.Action == "remove"}
	if item.remove || row.State == "invalid" {
		st, err := os.Lstat(c.binary(r.ID))
		if err != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return nil, errors.New("拒绝替换链接或不属于当前用户的文件")
		}
		item.original = st
	}
	if item.remove {
		if row.State != "ready" {
			return nil, errors.New("仅可卸载已核验的本版组件")
		}
		return item, nil
	}
	if r.Action == "repair" && row.State != "invalid" || r.Action == "install" && row.State != "missing" {
		return nil, errors.New("请重新检查本地组件")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var e error
	switch c.source {
	case "local":
		raw, err := os.OpenFile(filepath.Join(c.offline, row.File), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, Missing
		}
		defer raw.Close()
		st, err := raw.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxBinary {
			return nil, Missing
		}
		e = item.consume(raw)
	case "mirror", "official":
		e = updater.FetchComponent(ctx, c.version, row.File, c.official, item.consume)
	default:
		return nil, errors.New("请先配置本地组件目录或可信下载来源")
	}
	if e != nil {
		item.Close()
		return nil, e
	}
	return item, nil
}

type limitedOutput struct{ data bytes.Buffer }

func (w *limitedOutput) Write(b []byte) (int, error) {
	if w.data.Len()+len(b) > maxReply {
		return 0, errors.New("组件回执过大")
	}
	return w.data.Write(b)
}

// One fixed, verified worker runs one bounded request. No parameters,
// endpoint credentials or parent environment are passed on the command line.
func Call(ctx context.Context, id string, in, out any) error {
	c := active.Load()
	if c == nil || !Known(id) {
		return Missing
	}
	ctx, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	f, e := verified(c.binary(id), c.records[id].Digest)
	if e != nil {
		return Missing
	}
	defer f.Close()
	inner, e := json.Marshal(in)
	if e != nil || len(inner) > maxRequest {
		return errors.New("组件请求超出上限")
	}
	raw, e := json.Marshal(envelope{Protocol: WireVersion, ID: id, Version: c.version, Body: inner})
	if e != nil || len(raw) > maxRequest {
		return errors.New("组件请求无效")
	}
	var buf limitedOutput
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{f}
	cmd.Dir = "/"
	cmd.Env = []string{"GOMAXPROCS=2", "LANG=C"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Stdout = &buf
	cmd.WaitDelay = time.Second
	var reply envelope
	if cmd.Run() != nil || buf.data.Len() > maxReply || json.Unmarshal(buf.data.Bytes(), &reply) != nil || reply.Version != c.version || reply.ID != id || reply.Protocol != WireVersion {
		return errors.New("原生组件运行失败或回执不匹配，请检查目录执行权限")
	}
	if reply.Error != "" {
		return fmt.Errorf("%s 组件请求未成功，请核对通道状态", id)
	}
	if out != nil {
		return json.Unmarshal(reply.Body, out)
	}
	return nil
}
