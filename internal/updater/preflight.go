package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

// localFailure means the transfer succeeded or the local environment
// cannot stage it. Never try another origin for such a failure.
type localFailure string

func (e localFailure) Error() string { return string(e) }

const (
	executionDenied   localFailure = "升级目录禁止执行（noexec），请在节点维护中打开升级预检并修复"
	stagingDenied     localFailure = "升级目录不可写或没有执行权限，请核对服务账号和目录权限"
	insufficientSpace localFailure = "升级目录空间不足，请为预取、程序切换和回退预留空间"
	wrongArchitecture localFailure = "候选程序的格式或处理器架构与本机不符"
)

// Preflight is also used by the heartbeat. It checks the service's view of
// the filesystem and never spawns a process or contacts a download server.
func Preflight(dir string) (string, error) {
	switch nativeArch() {
	case "amd64", "arm64", "armv7":
	default:
		return "arch", wrongArchitecture
	}
	if !safeNodeDirectory(dir) {
		return "permission", stagingDenied
	}
	if noExecMount(dir) {
		return "noexec", executionDenied
	}
	if unix.Access(dir, unix.W_OK|unix.X_OK) != nil {
		return "permission", stagingDenied
	}
	exe, e := os.Executable()
	if e != nil {
		return "record", localFailure("无法核实当前节点程序")
	}
	fi, e := os.Stat(exe)
	var fs unix.Statfs_t
	if e != nil || unix.Statfs(dir, &fs) != nil || fs.Bsize <= 0 {
		return "permission", localFailure("无法核对升级目录及剩余空间")
	}
	// Estimate the next binary from the running one. Preparation and final
	// staging coexist until the task is acknowledged. Reserve room for a
	// rollback and the journal, never require space for an optional cache.
	if uint64(fs.Bavail)*uint64(fs.Bsize) < spaceNeeded(uint64(fi.Size()), uint64(fi.Size()), false) {
		return "space", insufficientSpace
	}
	return "ok", nil
}

// Before download we need two new copies, afterwards one staging copy.
func spaceNeeded(running, candidate uint64, prepared bool) uint64 {
	required := running + candidate + (8 << 20)
	if !prepared {
		required += candidate
	}
	return required
}

// Keep enough free space for the final copy and the actual running binary
// even when the release is larger than estimated during preflight.
func preparedRoom(dir, path string, cache bool) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	curr, err := os.Stat(exe)
	if err != nil {
		return false
	}
	candidate, err := os.Stat(path)
	if err != nil || candidate.Size() <= 0 || candidate.Size() >= 128<<20 {
		return false
	}
	var fs unix.Statfs_t
	if unix.Statfs(dir, &fs) != nil || fs.Bsize <= 0 {
		return false
	}
	need := spaceNeeded(uint64(curr.Size()), uint64(candidate.Size()), true)
	if cache {
		// The manifest, signature and small trust records also consume blocks.
		need += uint64(candidate.Size()) + (2 << 20)
	}
	return uint64(fs.Bavail)*uint64(fs.Bsize) >= need
}

func localIO(err error) error {
	switch {
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return insufficientSpace
	case errors.Is(err, unix.EROFS), errors.Is(err, os.ErrPermission):
		return stagingDenied
	default:
		return localFailure("暂存文件写入或同步失败，请检查本机存储")
	}
}

// Version output is never echoed verbatim into the maintenance record.
type versionOutput struct {
	b        []byte
	overflow bool
}

func (w *versionOutput) Write(b []byte) (int, error) {
	if len(w.b)+len(b) > 96 {
		w.overflow = true
		return len(b), nil
	}
	w.b = append(w.b, b...)
	return len(b), nil
}
func verifyProgram(ctx context.Context, file, target string) error {
	child, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, file, "version")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.WaitDelay = time.Second
	var out versionOutput
	cmd.Stdout = &out
	err := cmd.Run()
	if err != nil {
		switch {
		case errors.Is(child.Err(), context.DeadlineExceeded):
			return localFailure("候选程序版本检查超时，请核对节点负载和下载耗时")
		case child.Err() != nil:
			return localFailure("候选程序版本检查已取消")
		case errors.Is(err, os.ErrPermission):
			if noExecMount(file) {
				return executionDenied
			}
			return localFailure("本机拒绝执行候选程序，请检查服务权限和安全策略")
		case errors.Is(err, unix.ENOEXEC):
			return wrongArchitecture
		case errors.Is(err, unix.ENOMEM), errors.Is(err, unix.EAGAIN):
			return localFailure("无法启动候选程序，请核对内存和进程数限制")
		case errors.Is(err, unix.ETXTBSY):
			return localFailure("候选程序仍被占用，请稍后重试")
		}
		var ex *exec.ExitError
		if errors.As(err, &ex) {
			if ex.ExitCode() < 0 {
				return localFailure("候选程序版本检查被系统终止，请检查内存和安全日志")
			}
			return localFailure(fmt.Sprintf("候选程序版本检查异常退出（退出码 %d）", ex.ExitCode()))
		}
		return localFailure("候选程序未能启动，请核对本机执行环境")
	}
	got := strings.TrimSpace(string(out.b))
	if out.overflow || !spec.ValidVersion(got) {
		return errors.New("候选程序没有输出有效的正式版本号")
	}
	if got != target {
		return fmt.Errorf("程序版本与目标不匹配，实际 %s，目标 %s", got, target)
	}
	return nil
}
