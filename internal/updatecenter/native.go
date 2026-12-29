package updatecenter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/updater"
	"golang.org/x/sys/unix"
)

type native struct {
	home, version, packages string
	args                    []string
	cmd                     *exec.Cmd
	active                  artifact
	staged                  artifact
	finished                chan struct{}
}

func Arch() string {
	if runtime.GOARCH == "arm" {
		return "armv7"
	}
	return runtime.GOARCH
}

func Source(dir string) string {
	if dir != "" {
		return "offline"
	}
	if os.Getenv("HOPAXIS_MIRROR_ONLY") == "1" {
		return "mirrors-only"
	}
	if os.Getenv("HOPAXIS_MIRRORS") != "" {
		return "mirrors"
	}
	return "github"
}

func (n *native) identity() string             { return "native/controller" }
func (n *native) binary(version string) string { return filepath.Join(n.home, "hopaxis-"+version) }
func hashFile(p string) (string, error) {
	fi, e := os.Lstat(p)
	if e != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0122 != 0100 ||
		fi.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || unix.Access(p, unix.X_OK) != nil {
		return "", errors.New("受管程序须可执行，且不允许其他用户修改")
	}
	f, e := os.Open(p)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (n *native) current(_ context.Context) (artifact, error) {
	own, err := os.Executable()
	if err != nil {
		return artifact{}, err
	}
	src, err := os.Open(own)
	if err != nil {
		return artifact{}, err
	}
	defer src.Close()
	dst, err := os.CreateTemp(n.home, ".original-")
	if err != nil {
		return artifact{}, err
	}
	defer os.Remove(dst.Name())
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Chmod(0700)
	}
	if err == nil {
		err = dst.Sync()
	}
	if err = errors.Join(err, dst.Close()); err != nil {
		return artifact{}, err
	}
	return n.install(dst.Name(), n.version, false)
}
func (n *native) stage(ctx context.Context, v string) (artifact, error) {
	// Never stage over an existing copy. Only link a fully verified
	// program into the version directory, on the same filesystem.
	tmp, err := os.MkdirTemp(n.home, ".stage-")
	if err != nil {
		return artifact{}, err
	}
	defer os.RemoveAll(tmp)
	path, err := updater.FetchRelease(ctx, tmp, n.packages, v, Arch(), false)
	if err != nil {
		return artifact{}, err
	}
	return n.install(path, v, true)
}

func (n *native) install(path, v string, staged bool) (artifact, error) {
	if !ValidVersion(v) {
		return artifact{}, ErrStale
	}
	digest, err := hashFile(path)
	if err != nil {
		return artifact{}, err
	}
	candidate := artifact{v, digest}
	err = os.Link(path, n.binary(v))
	if errors.Is(err, os.ErrExist) {
		if old, e := hashFile(n.binary(v)); e != nil || old != digest {
			return artifact{}, errors.New("同名本机程序已变更，请先核对已有文件")
		}
	} else if err != nil {
		return artifact{}, err
	} else if staged {
		n.staged = candidate
	}
	dir, err := os.Open(n.home)
	if err != nil {
		return artifact{}, err
	}
	defer dir.Close()
	return candidate, dir.Sync()
}

// Prune only exact managed copies made obsolete by a durable terminal
// record. Operator-provided files and the active rollback pair are untouched.
func (n *native) prune(j journal, retired artifact) {
	for _, a := range []artifact{retired, n.staged} {
		if j.Pending != nil || !ValidVersion(a.Version) || a.Version == j.Active.Version || a.Version == j.Previous.Version {
			continue
		}
		path := n.binary(a.Version)
		if digest, err := hashFile(path); err == nil && digest == a.Digest {
			_ = os.Remove(path)
		}
	}
	n.staged = artifact{}
}
func (n *native) verify(_ context.Context, a artifact) error {
	if !ValidVersion(a.Version) {
		return ErrStale
	}
	d, err := hashFile(n.binary(a.Version))
	if err != nil || d != a.Digest {
		return errors.New("受管程序摘要不匹配")
	}
	return nil
}
func (n *native) check(ctx context.Context, a artifact) error {
	if n.cmd == nil || n.active != a {
		return ErrStale
	}
	select {
	case <-n.finished:
		return errors.New("程序已退出")
	default:
		return n.verify(ctx, a)
	}
}
func (n *native) start(ctx context.Context, a artifact) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := n.verify(ctx, a); err != nil {
		return err
	}
	cmd := exec.Command(n.binary(a.Version), n.args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "HOPAXIS_CONTROLLER_CHILD=1")
	cmd.SysProcAttr = supervisedAttrs()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("受管程序启动失败: %w", err)
	}
	n.cmd, n.active = cmd, a
	done := make(chan struct{})
	n.finished = done
	go func() { _ = cmd.Wait(); close(done) }()
	return nil
}
func (n *native) exited() <-chan struct{} { return n.finished }
func (n *native) close() {
	if n.cmd == nil {
		return
	}
	_ = n.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-n.finished:
	case <-time.After(18 * time.Second):
		_ = n.cmd.Process.Kill()
		<-n.finished
	}
	n.cmd = nil
	n.finished = nil
}
func (n *native) replace(ctx context.Context, a artifact) error {
	if err := n.verify(ctx, a); err != nil {
		return err
	}
	n.close()
	return n.start(ctx, a)
}
func ControllerChild() bool          { return os.Getenv("HOPAXIS_CONTROLLER_CHILD") == "1" }
func NativeBridge(dir string) string { return filepath.Join(dir, "controller-updates", "bridge") }

func Supervise(ctx context.Context, dir, version, packages string, args []string) error {
	if runtime.GOOS != "linux" || !ValidVersion(version) {
		return errors.New("仅 Linux 正式版支持受管升级")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	bridge := NativeBridge(abs)
	if err = os.MkdirAll(bridge, 0700); err != nil {
		return err
	}
	home := filepath.Join(abs, "controller-updates", "private")
	if packages != "" && !filepath.IsAbs(packages) {
		return errors.New("离线源须为绝对路径")
	}
	n := &native{home: home, version: version, packages: packages, args: args}
	host := Host{Bridge: bridge, Role: Controller, StateDir: home, mode: Native, platform: n, Packages: packages}
	return host.run(ctx)
}

func noControl(s string) bool {
	return !strings.ContainsAny(s, "\r\n\x00")
}
