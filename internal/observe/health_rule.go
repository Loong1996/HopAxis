package observe

import (
	"context"
	"net"
	"net/netip"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type HealthAuthority interface {
	DiagnosisEndpoint(context.Context, spec.HealthBinding, string, []string) (string, string)
}

func init() { healthMethods["rule"] = runRuleHealth }
func runRuleHealth(ctx context.Context, run healthRun) spec.HealthResult {
	task := run.task
	b := task.Binding
	a := run.assignment
	denied := healthUnavailable("authorization")
	if run.authority == nil || b == nil || b.Operation == "" || b.Operation != a.Operation || b.Generation <= 0 || b.Generation != a.Generation || task.TimeoutMS > 3000 ||
		task.Expected != 0 || task.Family != 0 || task.Iperf != nil || task.Endpoint.Address != "" || slices.Contains(run.blocked, b.Next) || slices.Contains(run.blocked, b.Listener) {
		return denied
	}
	for _, l := range a.Listeners {
		if l.ID != b.Listener || l.NodeID != run.node {
			continue
		}
		if b.Role == "final" && l.SelfTargets != nil && !l.SelfTargets.DiagnosisTarget(task.Endpoint.Target) {
			return denied
		}
		if !l.HealthEndpointAllowed(*b, task.Endpoint.Target) {
			return denied
		}
		if task.Endpoint.Kind != l.HealthMethod(b.Role) {
			return denied
		}
		endpoint, cause := run.authority.DiagnosisEndpoint(ctx, *b, task.Endpoint.Target, task.Protected)
		if cause != "" {
			return healthUnavailable(cause)
		}
		if b.Role == "entry" {
			return spec.HealthResult{State: "ok", Code: "listening"}
		}
		ap, e := netip.ParseAddrPort(endpoint)
		if e != nil || ap.Port() == 0 {
			return denied
		}
		if b.Role == "final" && healthDenied(task, ap.Addr().String()) {
			return denied
		}
		ep := spec.HealthEndpoint{Kind: task.Endpoint.Kind, Target: endpoint}
		if ep.Kind == "ping" {
			ep.Target = ap.Addr().String()
		}
		return healthMeasure(ctx, ep, 0, (&net.Dialer{}).DialContext, nil)
	}
	return denied
}
