package updatecenter

import "syscall"

// Never leave a detached server behind when the native supervisor exits.
func supervisedAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
