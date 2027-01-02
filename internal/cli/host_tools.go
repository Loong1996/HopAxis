package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
	"github.com/Loong1996/HopAxis/v2/scripts"
)

func hostStatus(version string) {
	fmt.Println("宿主机命令", version)
	for _, role := range []string{updatecenter.Controller, updatecenter.Node} {
		site := newSupervisorSite("", role, "")
		st, err := updatecenter.Read(site.base+"/mailbox", role)
		if err != nil || st.Mode != updatecenter.Docker || !updatecenter.ValidVersion(st.Version) {
			continue
		}
		state := "未连接"
		if st.Fresh(time.Now()) {
			state = "已连接"
		}
		fmt.Printf("%s · Docker %s · 监管服务%s\n", role, st.Version, state)
		if p, e := updatecenter.ReadPorts(site.base+"/mailbox", st); e == nil && updatecenter.ValidVersion(p.Supervisor) {
			fmt.Println("宿主监管程序", p.Supervisor)
			for _, addr := range p.Bindings() {
				fmt.Println("端口映射", addr)
			}
		} else if role == updatecenter.Controller {
			fmt.Println("未检测到端口管理能力，请检查监管服务版本和部署方式")
		}
	}
}

// The standalone Docker command is replaceable only with its own matching
// receipt. A native launcher may also carry a valid installation receipt.
func (s *supervisorSite) standaloneCommand() (string, error) {
	if s.candidate != s.root+"/usr/local/bin/hopaxis-cli" {
		if s.candidate != s.root+"/usr/local/bin/hopaxis" {
			return "", updatecenter.ErrStale
		}
		for _, role := range []string{"node", "controller", "bbr"} {
			for _, p := range []string{"/etc/hopaxis/" + role + ".env", "/etc/hopaxis/.installed-hopaxis-" + role, "/etc/hopaxis/.installed-hopaxis-" + role + ".service", "/etc/systemd/system/hopaxis-" + role + ".service", "/etc/init.d/hopaxis-" + role, "/usr/lib/systemd/system/hopaxis-" + role + ".service", "/lib/systemd/system/hopaxis-" + role + ".service"} {
				if _, err := os.Lstat(s.root + p); !os.IsNotExist(err) {
					return "", errors.New("保留原生服务使用的程序")
				}
			}
		}
		row, e := s.read(s.folder + "/.install")
		fields := strings.Fields(row)
		yaml, readErr := s.read(s.folder + "/compose.yaml")
		if e != nil || readErr != nil || len(fields) != 10 || !supervisorHex(fields[0], 32) || fields[9] != supervisorHash(yaml) || !strings.Contains(yaml, `io.hopaxis.install: "`+fields[0]+`"`) {
			return "", errors.New("请核对原一键安装记录，保留已有程序")
		}
		// Early Docker deployments ran update-host from the shared binary.
		if _, err := os.Lstat(s.unit); !os.IsNotExist(err) {
			if unit, err := s.read(s.unit); err != nil || strings.Contains(unit, "ExecStart="+s.candidate+" ") {
				return "", errors.New("保留已有监管服务共享的程序")
			}
		}
	}
	return s.binary(s.candidate, s.cliRecord(), io.Discard)
}

// Only the verified installer itself or a host-side verified Linux release
// is copied. No executable, digest or filesystem path is taken from the bridge.
func (s *supervisorSite) refreshCommand(ctx context.Context, src io.Reader, version string) (err error) {
	old, err := s.standaloneCommand()
	if err != nil {
		return err
	}
	prior, err := s.version(ctx, s.candidate)
	if err != nil || !updatecenter.Newer(version, prior) {
		return updatecenter.ErrStale
	}
	bin, stamp := supervisorSwap{path: s.candidate}, supervisorSwap{path: s.cliRecord()}
	defer func() {
		restore := err != nil
		for _, x := range []*supervisorSwap{&stamp, &bin} {
			err = errors.Join(err, x.finish(restore))
			if x.pending != "" {
				_ = os.Remove(x.pending)
			}
		}
	}()
	digest := sha256.New()
	if err = bin.prepare(0755, func(out io.Writer) error {
		n, e := io.Copy(io.MultiWriter(out, digest), io.LimitReader(src, 256<<20))
		if e != nil || n == 0 || n >= 256<<20 {
			return errors.New("维护命令大小无效")
		}
		return nil
	}); err != nil {
		return err
	}
	if v, e := s.version(ctx, bin.pending); e != nil || v != version {
		return errors.New("无法验证新版维护命令")
	}
	if err = stamp.prepare(0600, func(out io.Writer) error { _, e := fmt.Fprintf(out, "%x\n", digest.Sum(nil)); return e }); err != nil {
		return err
	}
	if now, e := s.standaloneCommand(); e != nil || now != old {
		return updatecenter.ErrStale
	}
	if err = bin.install(); err != nil {
		return err
	}
	return stamp.install()
}

func repairCommand(ctx context.Context, version, name string) error {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || !updatecenter.ValidVersion(version) || (name != "hopaxis" && name != "hopaxis-cli") {
		return updatecenter.ErrUnavailable
	}
	s := newSupervisorSite("", updatecenter.Controller, "/usr/local/bin/"+name)
	if _, err := os.Lstat(s.cliRecord()); os.IsNotExist(err) {
		py, err := pythonForLifecycle()
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, py, "-I", "-B", "-c", scripts.LinuxManager, "register-legacy", name)
		cmd.Env = []string{"PATH=" + hostPath, "LC_ALL=C.UTF-8"}
		if err := cmd.Run(); err != nil {
			return errors.New("旧版命令未能核验，已保留")
		}
	}
	f, e := os.Open("/proc/self/exe")
	if e != nil {
		return e
	}
	defer f.Close()
	return s.refreshCommand(ctx, f, version)
}

// Called only by the standard standalone root supervisor. A transient unit
// runs the existing verified, rollback-capable supervisor refresh separately,
// so stopping the old service cannot kill the process replacing it.
func hostSyncSite(c updatecenter.DockerConfig) *supervisorSite {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || c.Project != "hopaxis-panel" || c.Role != "controller" {
		return nil
	}
	for _, name := range []string{"hopaxis", "hopaxis-cli"} {
		site := newSupervisorSite("", c.Role, "/usr/local/bin/"+name)
		if site.files() != strings.Join(c.Files, "|") || c.Bridge != site.base+"/mailbox" || c.StateDir != site.base+"/private" || !supervisorSameFile(site.program, "/proc/self/exe") {
			return nil
		}
		if _, err := site.standaloneCommand(); err == nil {
			return site
		}
	}
	return nil
}
func syncHostCommand(ctx context.Context, c updatecenter.DockerConfig, version string) error {
	site := hostSyncSite(c)
	if site == nil || (version != c.Supervisor && !updatecenter.Newer(version, c.Supervisor)) {
		return updatecenter.ErrUnavailable
	}
	if err := site.checkUnit(ctx, true); err != nil {
		return err
	}
	if _, e := site.binary(site.program, site.stamp, io.Discard); e != nil {
		return e
	}
	if v, e := site.version(ctx, site.candidate); e != nil || v != version {
		scratch, err := os.MkdirTemp(c.StateDir, ".host-cli-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(scratch)
		path, err := updater.FetchRelease(ctx, scratch, c.Packages, version, updatecenter.Arch(), false)
		if err != nil {
			return err
		}
		in, err := os.Open(filepath.Clean(path))
		if err != nil {
			return err
		}
		defer in.Close()
		if err = site.refreshCommand(ctx, in, version); err != nil {
			return err
		}
	}
	if version == c.Supervisor {
		return nil
	}
	_, err := site.run(ctx, "/usr/bin/systemd-run", "--quiet", "--collect", "--on-active=5s", site.candidate, "update", "controller", "--supervisor", "--version", version, "--yes")
	return err
}
