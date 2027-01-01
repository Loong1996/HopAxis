// Package updater supports opt-in supervised upgrades. A remote request
// specifies a semantic release only, never an executable URL or command.
package updater

import (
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
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/mod/semver"
	"golang.org/x/sys/unix"
)

var ErrRestart = errors.New("restarting under local supervisor")

const (
	exitRestart   = 85
	baseProgram   = "base"
	supervisorEnv = "HOPAXIS_NODE_SUPERVISOR"
)

type state struct {
	// Keep the v2.1.0 field names and paths for mixed-version restarts.
	Current   string
	Previous  string
	Candidate string
	ID        string
	PriorID   string
	Error     string

	Format          int    `json:",omitempty"`
	CurrentDigest   string `json:",omitempty"`
	PreviousDigest  string `json:",omitempty"`
	CandidateDigest string `json:",omitempty"`
	BaseVersion     string `json:",omitempty"`
	Attempted       bool   `json:",omitempty"`
	Retired         string `json:",omitempty"`
	RetiredDigest   string `json:",omitempty"`
}

func release(v string) bool {
	return spec.ValidVersion(v) && semver.IsValid(v)
}

func safeOwner(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || int(st.Uid) == os.Geteuid()) &&
		fi.Mode().Perm()&0022 == 0 && fi.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0
}

// With DynamicUser=yes, systemd makes StateDirectory=hopaxis/node a
// root-owned link into a private mount. Only trust that exact layout, with
// neither the service UID nor other users able to replace the link or target.
func systemdNodeDirectory(link os.FileInfo, target string, lstat func(string) (os.FileInfo, error)) bool {
	const private = "/var/lib/private/hopaxis/node"
	st, ok := link.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 || link.Mode()&os.ModeSymlink == 0 ||
		(target != "../private/hopaxis/node" && target != private) {
		return false
	}
	directory := func(path string, uid int) (os.FileMode, bool) {
		fi, err := lstat(path)
		if err != nil || !fi.IsDir() || !safeOwner(fi) {
			return 0, false
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		return fi.Mode().Perm(), ok && int(st.Uid) == uid
	}
	for _, parent := range []string{"/var", "/var/lib", "/var/lib/hopaxis", "/var/lib/private", "/var/lib/private/hopaxis"} {
		if _, ok := directory(parent, 0); !ok {
			return false
		}
	}
	mode, ok := directory(private, os.Geteuid())
	return ok && mode == 0700
}

func safeNodeDirectory(dir string) bool {
	fi, err := os.Lstat(dir)
	if err != nil {
		return false
	}
	if fi.IsDir() {
		// A trailing slash or "/." makes Lstat follow a final symlink.
		if clean := filepath.Clean(dir); clean != dir {
			other, err := os.Lstat(clean)
			if err != nil || !os.SameFile(fi, other) {
				return false
			}
		}
		return safeOwner(fi)
	}
	if runtime.GOOS != "linux" || dir != "/var/lib/hopaxis/node" {
		return false
	}
	target, err := os.Readlink(dir)
	return err == nil && systemdNodeDirectory(fi, target, os.Lstat)
}

func read(dir string) (state, error) {
	var s state
	if !safeNodeDirectory(dir) {
		return s, errors.New("请使用仅本机服务用户可写的节点数据目录")
	}
	f, err := os.OpenFile(filepath.Join(dir, "update.json"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer f.Close()
	fi, err := f.Stat()
	const limit = 64 << 10
	if err != nil || !fi.Mode().IsRegular() || !safeOwner(fi) || fi.Size() > limit {
		return s, errors.New("升级记录文件无效")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) > limit || json.Unmarshal(b, &s) != nil || s.Current == "" ||
		s.Format < 0 || s.Format > 1 || s.BaseVersion != "" && !release(s.BaseVersion) ||
		s.Current == s.Candidate || s.Current == s.Previous || s.Attempted && s.Candidate == "" {
		return state{}, errors.New("升级记录无效")
	}
	for _, v := range []string{s.Current, s.Previous, s.Candidate, s.Retired} {
		if v != "" && v != baseProgram && !release(v) {
			return state{}, errors.New("升级记录中的版本无效")
		}
	}
	return s, nil
}

func syncDirectory(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func save(dir string, s state) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".update-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, "update.json")); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func Outcome(dir, id string) (string, bool) {
	s, e := read(dir)
	return s.Error, e == nil && s.PriorID == id && id != ""
}

type programs struct {
	dir, base string
}

func (p programs) path(v string) string {
	if v == baseProgram {
		return p.base
	}
	return filepath.Join(p.dir, "hopaxis-"+v)
}

// The base is always the supervisor, even when Stage is called by a previously
// downloaded child. A v2.1.0 parent didn't export its pathname.
func childPrograms(dir, current string) (programs, error) {
	base := os.Getenv(supervisorEnv)
	if base == "" {
		own, err := os.Executable()
		if err != nil {
			return programs{}, err
		}
		base = own
		if runtime.GOOS == "linux" && Managed() && release(current) && sameProgram(own, filepath.Join(dir, "hopaxis-"+current)) {
			base, err = os.Readlink(fmt.Sprintf("/proc/%d/exe", os.Getppid()))
			if err != nil {
				return programs{}, errors.New("无法确认本机监管程序")
			}
		}
	}
	return programs{dir, base}, nil
}

func sameProgram(a, b string) bool {
	fi, e := os.Stat(a)
	fj, err := os.Stat(b)
	return e == nil && err == nil && os.SameFile(fi, fj)
}

// The owner must be able to execute the file. An execute bit for some
// other user, or permission to replace the contents as a group, won't do.
func programDigest(path string, flush bool) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", errors.New("受管程序缺失或无法读取")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !safeOwner(fi) || fi.Mode().Perm()&0100 == 0 ||
		fi.Size() <= 0 || fi.Size() >= 128<<20 || unix.Access(path, unix.X_OK) != nil {
		return "", errors.New("受管程序大小或执行权限无效")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, 128<<20))
	after, statErr := os.Lstat(path)
	if err != nil || n != fi.Size() || statErr != nil || !os.SameFile(fi, after) ||
		after.Mode() != fi.Mode() || !after.ModTime().Equal(fi.ModTime()) {
		return "", errors.New("读取受管程序时文件已变更")
	}
	if flush && f.Sync() != nil {
		return "", errors.New("同步受管程序失败")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (p programs) verify(v, want string) error {
	if !validDigest(want) {
		return errors.New("缺少有效的本机程序摘要")
	}
	got, err := programDigest(p.path(v), false)
	if err != nil {
		return err
	}
	if got != want {
		return errors.New("本机程序 SHA-256 与升级记录不符")
	}
	return nil
}

func (p programs) verifyCandidate(s state) error {
	if s.Candidate == s.Previous && s.CandidateDigest != s.PreviousDigest {
		return errors.New("候选程序与回退记录不符")
	}
	return p.verify(s.Candidate, s.CandidateDigest)
}

// Legacy records have no hashes. Adopt only local executable files once;
// a missing or corrupt pin in a new record must never become a fresh pin.
func (p programs) adopt(s *state) error {
	if s.Format != 0 {
		return nil
	}
	if s.CurrentDigest != "" || s.PreviousDigest != "" || s.CandidateDigest != "" || s.Attempted || s.Retired != "" {
		return errors.New("升级记录格式不匹配")
	}
	var err error
	s.CurrentDigest, err = programDigest(p.path(s.Current), false)
	if err != nil {
		return err
	}
	// An unusable old fallback must not prevent the confirmed Node starting.
	// An unusable candidate is withdrawn by the supervisor before execution.
	if s.Previous != "" {
		s.PreviousDigest, _ = programDigest(p.path(s.Previous), false)
	}
	if s.Candidate != "" {
		s.CandidateDigest, _ = programDigest(p.path(s.Candidate), true)
	}
	s.Format = 1
	return nil
}

// Only collect an exact, superseded copy after the new record is durable.
// A crash between the commit and unlink is harmless. Never glob the data dir.
func (p programs) collect(s state) {
	v := s.Retired
	if !release(v) || v == s.Current || v == s.Previous || v == s.Candidate {
		return
	}
	p.removeCopy(v, s.RetiredDigest)
}

func (p programs) removeCopy(v, sum string) {
	path := p.path(v)
	if release(v) && !sameProgram(p.base, path) && p.verify(v, sum) == nil && os.Remove(path) == nil {
		_ = syncDirectory(p.dir)
	}
}

func (p programs) finish(s state, reason string) error {
	if reason == "" {
		s.Retired, s.RetiredDigest = s.Previous, s.PreviousDigest
		s.Previous, s.PreviousDigest = s.Current, s.CurrentDigest
		s.Current, s.CurrentDigest = s.Candidate, s.CandidateDigest
	} else {
		s.Retired, s.RetiredDigest = s.Candidate, s.CandidateDigest
	}
	s.Candidate, s.CandidateDigest, s.Attempted = "", "", false
	s.Error, s.PriorID = reason, s.ID
	if err := save(p.dir, s); err != nil {
		return err
	}
	p.collect(s)
	return nil
}

// Keep the confirmed files in place and leave room for a rollback and
// journal writes, including after an optional cache write.
func (p programs) checkSpace(current string) error {
	fi, err := os.Stat(p.path(current))
	var fs unix.Statfs_t
	if err != nil || unix.Statfs(p.dir, &fs) != nil || fs.Bsize <= 0 ||
		uint64(fs.Bavail)*uint64(fs.Bsize) < uint64(fi.Size())+(8<<20) {
		return errors.New("升级目录空间不足，需预留当前程序大小和 8 MiB")
	}
	return nil
}

func (p programs) download(ctx context.Context, local, v, proxy string, s state) (string, error) {
	if noExecMount(p.dir) {
		return "", executionDenied
	}
	if err := p.checkSpace(s.Current); err != nil {
		return "", err
	}
	asset := "hopaxis-linux-" + runtime.GOARCH
	if runtime.GOARCH == "arm" {
		asset += "v7"
	}
	dir := p.dir
	path := p.path(v)
	// The normal downloader renames over its destination. Never replace
	// an existing local file. Reuse identical bytes only after a fresh check
	// against a trusted source (e.g. a crash just before the journal commit).
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		if err != nil || sameProgram(path, p.base) {
			return "", errors.New("目标路径与本机程序冲突")
		}
		dir, err = os.MkdirTemp(p.dir, ".node-release-")
		if err != nil {
			return "", errors.New("暂存目录不可写")
		}
		defer os.RemoveAll(dir)
	}
	if err := fetch(ctx, dir, local, v, asset, proxy); err != nil {
		return "", err
	}
	sum, err := programDigest(path, true)
	if err != nil {
		return "", err
	}
	if dir != p.dir {
		got, err := programDigest(filepath.Join(dir, "hopaxis-"+v), false)
		if err != nil || got != sum {
			return "", errors.New("目标程序已存在且与本次下载不符")
		}
	}
	// If this attempt consumed the reserve or the running program was
	// replaced during download, release only the bytes we just installed.
	if err = syncDirectory(p.dir); err != nil {
		err = errors.New("同步升级目录失败")
	} else if err = p.checkSpace(s.Current); err == nil {
		err = p.running(s.Current, s.CurrentDigest)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if dir == p.dir {
			p.removeCopy(v, sum)
		}
		return "", err
	}
	return sum, nil
}

// Versions exposes no data directory paths, hashes or source configuration.
// A v2.1.0 record may refer to an unversioned base. Let that node check the
// pinned executable locally instead of guessing an earlier version number.
func Versions(dir string) *spec.UpdateState {
	s, err := read(dir)
	if err != nil {
		return &spec.UpdateState{Busy: true}
	}
	previous := s.version(s.Previous)
	if previous == "" && s.Previous == baseProgram {
		return nil
	}
	return &spec.UpdateState{Previous: previous, Busy: s.Candidate != ""}
}

func Stage(ctx context.Context, dir, local, current string, task spec.Maintenance, proxy string) error {
	if p, _ := ctx.Value(preparedKey{}).(*Prepared); p != nil && p.task != task.ID {
		return errors.New("预取任务已变化")
	}
	if runtime.GOOS != "linux" || !release(current) {
		return errors.New("仅 Linux 正式版支持自升级")
	}
	s, err := read(dir)
	if err != nil {
		return errors.New("升级记录无效")
	}
	if s.Candidate != "" {
		return errors.New("另一版本仍在验证")
	}
	if s.Current == "" {
		s.Current = baseProgram
	}
	switch task.Action {
	case "rollback":
		if s.Previous == "" {
			return errors.New("没有可用的旧版本")
		}
		if task.Version != "" && s.version(s.Previous) != task.Version {
			return errors.New("节点上一个版本已变化，请重新确认回滚")
		}
	case "downgrade":
		if !release(task.Version) || semver.Compare(current, task.Version) <= 0 || semver.Compare(task.Version, "v2.2.0") < 0 {
			return errors.New("请选择支持更新回执的较早正式版本")
		}
	case "upgrade":
		if !release(task.Version) || semver.Compare(current, task.Version) >= 0 {
			return errors.New("需要更高的 v2.x.y 版本")
		}
	default:
		return errors.New("无效维护任务")
	}
	if s.Current == baseProgram && s.BaseVersion == "" {
		s.BaseVersion = current
	}
	if current != s.version(s.Current) {
		return errors.New("当前程序版本与升级记录不符")
	}
	p, err := childPrograms(dir, s.Current)
	if err != nil {
		return err
	}
	if err = p.adopt(&s); err != nil {
		return err
	}
	p.collect(s)
	if err = p.running(s.Current, s.CurrentDigest); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if task.Action == "rollback" || s.version(s.Previous) == task.Version {
		// Reapplying the previous release must never overwrite our fallback.
		s.Candidate, s.CandidateDigest = s.Previous, s.PreviousDigest
		if err = p.verifyCandidate(s); err != nil {
			return err
		}
	} else {
		s.Candidate = task.Version
		s.CandidateDigest, err = p.download(ctx, local, task.Version, proxy, s)
		if err != nil {
			return err
		}
	}
	s.ID = task.ID
	if err = save(dir, s); err != nil {
		return errors.New("写入升级记录失败")
	}
	return nil
}

func (s state) version(v string) string {
	if v == baseProgram {
		return s.BaseVersion
	}
	return v
}

func (p programs) running(v, want string) error {
	if err := p.checkProcess(v); err != nil {
		return err
	}
	return p.verify(v, want)
}

func (p programs) checkProcess(v string) error {
	if runtime.GOOS == "linux" && (v == baseProgram || os.Getenv(supervisorEnv) != "") && !sameProgram("/proc/self/exe", p.path(v)) {
		return errors.New("正在运行的程序已被替换")
	}
	return nil
}

func Ready(dir string) error { return ready(dir, "", false, false) }

// ReadyVersion binds the first successful controller exchange to the exact
// release running in this child. Ready remains available to older callers.
func ReadyVersion(dir, current string) error { return ReadyWithSource(dir, current, "") }

// An offline root can point at the same directory as the conventional
// private update cache. Never infer ownership from that path alone.
func ReadyWithSource(dir, current, local string) error {
	return ready(dir, current, true, local == "" && os.Getenv("HOPAXIS_PACKAGE_DIR") == "")
}
func ready(dir, current string, checkVersion, prune bool) error {
	if !Managed() {
		return nil
	}
	s, err := read(dir)
	if err != nil || s.Candidate == "" {
		return err
	}
	if os.Getenv(supervisorEnv) != "" && !s.Attempted {
		return errors.New("候选程序尚未由监管进程启动")
	}
	if checkVersion {
		if s.Candidate == baseProgram && s.BaseVersion == "" {
			s.BaseVersion = current // previously unversioned v2.1.0 base
		}
		if !release(current) || s.version(s.Candidate) != current {
			return errors.New("实际节点版本与候选程序不符")
		}
	}
	p, err := childPrograms(dir, s.Candidate)
	if err != nil {
		return err
	}
	if err = p.adopt(&s); err != nil {
		return err
	}
	if err = p.verifyCandidate(s); err != nil {
		return err
	}
	if err = p.checkProcess(s.Candidate); err != nil {
		return err
	}
	if err = p.verify(s.Current, s.CurrentDigest); err != nil {
		return err
	}
	if err = p.finish(s, ""); err != nil {
		return err
	}
	if prune && s.Candidate != baseProgram {
		PruneDownload(dir, current, nativeArch(), false, s.CandidateDigest)
	}
	if prune && s.Current != baseProgram {
		PruneDownload(dir, s.Current, nativeArch(), false, s.CurrentDigest)
	}
	return nil
}

func Managed() bool { return os.Getenv("HOPAXIS_MANAGED_CHILD") == "1" }
func ExitCode() int { return exitRestart }

func Supervise(ctx context.Context, dir string, args []string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	own, err := os.Executable()
	if err != nil {
		return err
	}
	return (programs{dir, own}).supervise(ctx, args, 90*time.Second)
}

func (p programs) supervise(ctx context.Context, args []string, timeout time.Duration) error {
	// The Node DB lock is released between child processes. Serialize this
	// window too, so a second supervisor cannot withdraw a live candidate.
	lock, err := os.Open(p.dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return errors.New("此节点已经有监管进程")
	}
	for ctx.Err() == nil {
		s, err := read(p.dir)
		if err != nil {
			return err
		}
		if s.Current == "" {
			s.Current = baseProgram
			if _, err = programDigest(p.base, false); err != nil {
				return err
			}
		} else if s.Format == 0 {
			if err = p.adopt(&s); err != nil {
				return err
			}
			if err = save(p.dir, s); err != nil {
				return err
			}
		}
		p.collect(s)
		if s.Format != 0 {
			if err = p.verify(s.Current, s.CurrentDigest); err != nil {
				return err
			}
		}
		chosen := s.Current
		if s.Candidate != "" {
			// The first restart after Stage is allowed one attempt. A second
			// restart without a durable Ready must restore the confirmed copy.
			if s.Attempted || p.verifyCandidate(s) != nil {
				if err = p.finish(s, "候选程序验证中断或校验失败，已撤回"); err != nil {
					return err
				}
				continue
			}
			s.Attempted = true
			if err = save(p.dir, s); err != nil {
				return err
			}
			chosen = s.Candidate
		}
		cmd := exec.CommandContext(ctx, p.path(chosen), args...)
		// A detached child still owns this data directory until it exits.
		cmd.ExtraFiles = []*os.File{lock}
		cmd.Env = append(os.Environ(), "HOPAXIS_MANAGED_CHILD=1", supervisorEnv+"="+p.base)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
		cmd.WaitDelay = 20 * time.Second
		err = cmd.Start()
		if err == nil {
			if s.Candidate == "" {
				err = cmd.Wait()
			} else {
				err = p.waitCandidate(cmd, s, timeout)
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		updated, e := read(p.dir)
		if e != nil {
			return e
		}
		// Even exitRestart from an unconfirmed child is a failed attempt.
		// A confirmed child may already have staged a different task.
		if s.pending(updated) {
			// Restore the pre-launch pins, never child-supplied replacements.
			if e = p.finish(s, "新版未能在 90 秒内启动并回连，已撤回"); e != nil {
				return e
			}
			continue
		}
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == exitRestart && updated.Candidate != "" {
			continue
		}
		if err != nil {
			return fmt.Errorf("node: %w", err)
		}
		return nil
	}
	return nil
}

func (s state) pending(now state) bool {
	return s.Candidate != "" && (now.Current != s.Candidate || now.Previous != s.Current || now.PriorID != s.ID || now.Error != "")
}

func (p programs) waitCandidate(cmd *exec.Cmd, s state, timeout time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		if record, err := read(p.dir); err != nil || s.pending(record) {
			_ = cmd.Process.Kill()
		}
		return <-done
	}
}
