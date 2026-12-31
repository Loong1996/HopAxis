package observe

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Default permission still requires the panel's single-use approval,
// current assignment and its exact adjacent managed endpoint.
// The command cannot supply a tool path, flags or a different destination.
func traceTarget(c spec.ProbeCommand, node string, a spec.Assignment) (netip.Addr, error) {
	denied := errors.New("路由诊断未授权或与本机生效配置不符")
	b := c.Trace
	if b == nil || b.Operation == "" || b.Operation != a.Operation || b.Generation <= 0 || b.Generation != a.Generation ||
		b.Node == "" || b.Node == node || b.Listener == "" || b.Listener == c.ListenerID || c.ListenerID == "" ||
		c.ID == "" || c.Receive || c.Port != 0 || c.NextPort != 0 || c.Peer != "" || c.Secret != "" || c.NextSecret != "" ||
		(c.Kind != "traceroute" && c.Kind != "mtr") || !TraceAllowed(c.ListenerID, b.Node, c.Endpoint) {
		return netip.Addr{}, denied
	}
	ep, err := netip.ParseAddrPort(c.Endpoint)
	if err != nil || !ep.Addr().IsGlobalUnicast() || ep.Addr().Is4In6() || ep.Addr().Zone() != "" || ep.Port() == 0 {
		return netip.Addr{}, denied
	}
	for _, l := range a.Listeners {
		if l.ID != c.ListenerID || l.NodeID != node {
			continue
		}
		if l.TraceEndpoint(b.Listener) == c.Endpoint {
			return ep.Addr(), nil
		}
	}
	return netip.Addr{}, denied
}

func tracePolicy() (automatic bool, entries []string) {
	raw := strings.TrimSpace(os.Getenv("HOPAXIS_OBSERVE_TRACE"))
	switch strings.ToLower(raw) {
	case "", "1", "true", "auto", "on":
		return true, nil
	case "0", "off", "false", "disabled":
		return false, nil
	}
	for s := range strings.SplitSeq(raw, ",") {
		s = strings.TrimSpace(s)
		if strings.Count(s, "@") == 2 {
			entries = append(entries, s)
		}
	}
	return false, entries
}
func traceEnabled() bool { auto, entries := tracePolicy(); return auto || len(entries) > 0 }

func TraceAllowed(listener, peer, endpoint string) bool {
	if listener == "" || peer == "" || endpoint == "" || strings.ContainsAny(listener+peer+endpoint, ",@") {
		return false
	}
	auto, entries := tracePolicy()
	return auto || slices.Contains(entries, listener+"@"+peer+"@"+endpoint)
}

func traceArgs(kind string, ip netip.Addr) []string {
	family := "-4"
	if ip.Is6() {
		family = "-6"
	}
	switch kind {
	case "traceroute":
		return []string{family, "-n", "-q", "1", "-w", "1", "-m", "12", ip.String()}
	case "mtr":
		return []string{family, "-n", "-r", "-c", "3", "-m", "12", ip.String()}
	}
	return nil
}

type TraceRunner struct {
	mu   sync.Mutex
	last time.Time
}

func (r *TraceRunner) reserve(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.last.IsZero() && now.Sub(r.last) < time.Minute {
		return false
	}
	r.last = now
	return true
}

func (r *TraceRunner) Run(ctx context.Context, c spec.ProbeCommand, node string, a spec.Assignment) spec.ProbeResult {
	out := spec.ProbeResult{ID: c.ID, Status: "failed"}
	ip, e := traceTarget(c, node, a)
	if e != nil {
		out.Error = e.Error()
		return out
	}
	ttl := time.Until(c.Expires)
	if ttl <= 0 || ttl > 30*time.Second || ctx.Err() != nil {
		out.Error = "路由诊断任务已过期或时间异常"
		return out
	}
	path := traceBinary(c.Kind)
	if !r.reserve(time.Now()) {
		out.Error = "本机路由诊断至少间隔 60 秒"
		return out
	}
	child, cancel := context.WithTimeout(ctx, min(ttl, 15*time.Second))
	defer cancel()
	if path == "" {
		return managedTrace(child, c.ID, c.Kind, ip)
	}
	cmd := exec.CommandContext(child, path, traceArgs(c.Kind, ip)...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/usr/sbin", "LC_ALL=C", "HOME=/nonexistent"}
	cmd.WaitDelay = time.Second
	var buf traceOutput
	cmd.Stdout = &buf
	e = runTraceCommand(cmd)
	switch {
	case child.Err() != nil:
		out.Error = "路由诊断已取消或超时"
	case buf.overflow:
		out.Error = "诊断输出超过 8 KiB"
	case e != nil || strings.TrimSpace(buf.String()) == "":
		out.Error = "工具运行失败，请核查系统支持和已有权限"
	default:
		out.Output = strings.Map(func(ch rune) rune {
			if ch == '\t' || ch == '\n' || (ch >= 32 && ch <= 126) {
				return ch
			}
			return -1
		}, buf.String())
		if strings.TrimSpace(out.Output) == "" {
			out.Error = "诊断结果无效"
			return out
		}
		out.Status = "done"
	}
	return out
}

type traceOutput struct {
	strings.Builder
	overflow bool
}

func (b *traceOutput) Write(p []byte) (int, error) {
	if len(p) > spec.TraceOutputLimit-b.Len() {
		b.overflow = true
		return 0, errors.New("诊断输出过长")
	}
	return b.Builder.Write(p)
}
