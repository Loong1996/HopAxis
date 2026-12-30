package observe

import (
	"io"
	"os"
	"os/exec"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// Refuse PATH overrides, scripts, symlinks and writable system directories.
func traceBinary(kind string) string {
	if kind != "traceroute" && kind != "mtr" {
		return ""
	}
	if !trustedToolDirectories() {
		return ""
	}
	if kind == "mtr" && traceExecutable("mtr-packet") == "" {
		return ""
	}
	if kind == "traceroute" {
		if p := traceExecutable("traceroute.db"); p != "" {
			return p
		}
	}
	return traceExecutable(kind)
}
func healthIperfBinary() string {
	if !trustedToolDirectories() {
		return ""
	}
	return traceExecutable("iperf3")
}
func trustedToolDirectories() bool {
	for _, dir := range []string{"/usr", "/usr/bin", "/usr/sbin"} {
		info, e := os.Lstat(dir)
		if e != nil || !info.IsDir() || !trustedTraceFile(info) {
			return false
		}
	}
	return true
}
func trustedTraceFile(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0 && info.Mode()&(os.ModeSetuid|os.ModeSetgid|0022) == 0
}

func traceExecutable(name string) string {
	for _, dir := range []string{"/usr/bin/", "/usr/sbin/"} {
		path := dir + name
		info, e := os.Lstat(path)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || !info.Mode().IsRegular() || !trustedTraceFile(info) || info.Mode()&0111 == 0 {
			return ""
		}
		f, e := os.Open(path)
		if e != nil {
			return ""
		}
		var header [4]byte
		_, e = io.ReadFull(f, header[:])
		f.Close()
		if e != nil || string(header[:]) != "\x7fELF" {
			return ""
		}
		return path
	}
	return ""
}

func runTraceCommand(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// no_new_privs is inherited by helpers. Retire this dedicated OS thread
	// when the goroutine exits so the flag never affects unrelated operations.
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			done <- err
			return
		}
		done <- cmd.Run()
	}()
	return <-done
}
