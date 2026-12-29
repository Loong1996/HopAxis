//go:build !linux

package updatecenter

import "syscall"

func supervisedAttrs() *syscall.SysProcAttr { return nil }
