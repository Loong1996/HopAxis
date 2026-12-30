package driver

import (
	"context"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// DiagnosisEndpoint checks the live worker in addition to the immutable
// assignment. A local pause, exhausted wallet, closing gate or dead driver
// cannot be reported as a usable listener. No probe bytes enter a customer's
// forwarding socket merely to check entry readiness.
func (m *Manager) DiagnosisEndpoint(ctx context.Context, b spec.HealthBinding, target string, protected []string) (string, string) {
	if m == nil {
		return "", "unsupported"
	}
	m.mu.Lock()
	c, w := m.desired[b.Listener], m.running[b.Listener]
	if m.closed || c == nil || w == nil || !c.HealthEndpointAllowed(b, target) || w.health() != nil {
		m.mu.Unlock()
		return "", "listener"
	}
	_, open := w.admissionContext()
	if !open || w.flow.up.account.paused() || w.flow.up.guard != nil && w.flow.up.guard.state(time.Now()).Paused != "" {
		m.mu.Unlock()
		return "", "paused"
	}
	if g := w.flow.up.guard; g != nil {
		for _, wallet := range g.wallets {
			if wallet.reason(time.Now(), true) != "" {
				m.mu.Unlock()
				return "", "paused"
			}
		}
	}
	policy := c.SelfTargets
	m.mu.Unlock()
	if b.Role != "final" {
		return target, ""
	}
	if policy != nil {
		p := *policy
		p.Protected = append(slices.Clone(policy.Protected), protected...)
		literal, e := resolveSelfAccess(ctx, selfDNS, &p, target, c.targetAccess, &m.selfPeers)
		if e != nil {
			return "", "authorization"
		}
		return literal, ""
	}
	// Fixed destinations may include operator-owned private systems. They
	// are not a customer-facing network test grant. Reject them, including
	// legacy hostnames without a validated final-dial policy.
	ap, e := netip.ParseAddrPort(target)
	if e != nil || !spec.HealthIP(ap.Addr().String()) || slices.Contains(protected, ap.Addr().String()) {
		return "", "unsupported"
	}
	local, e := localSelfDestinations()
	if e != nil || local[ap.Addr().Unmap()] {
		return "", "authorization"
	}
	return target, ""
}
