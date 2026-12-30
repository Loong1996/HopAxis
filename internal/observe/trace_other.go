//go:build !linux

package observe

import (
	"errors"
	"os/exec"
)

func traceBinary(string) string       { return "" }
func runTraceCommand(*exec.Cmd) error { return errors.New("仅支持 Linux 路由诊断") }

func healthIperfBinary() string { return "" }
