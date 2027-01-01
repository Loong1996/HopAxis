//go:build !linux

package observe

import (
	"context"
	"errors"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net/netip"
	"os/exec"
)

func traceBinary(string) string       { return "" }
func runTraceCommand(*exec.Cmd) error { return errors.New("仅支持 Linux 路由诊断") }

func managedTrace(_ context.Context, id, kind string, ip netip.Addr, _ ...int) spec.ProbeResult {
	return spec.ProbeResult{ID: id, Status: "failed", Error: "仅支持 Linux 路由诊断"}
}

func healthIperfBinary() string { return "" }
