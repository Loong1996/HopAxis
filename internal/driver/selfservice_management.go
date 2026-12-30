package driver

import (
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
)

// The active, authenticated management connection identifies the endpoint
// even behind a separately advertised DNS name, NAT or a relay. Per-Node
// snapshots are immutable and reused by all active self-service workers.
type managementPeers struct{ value atomic.Pointer[[]string] }

func (g *managementPeers) snapshot() []string {
	if g == nil {
		return nil
	}
	raw := g.value.Load()
	if raw == nil {
		return nil
	}
	return *raw
}
func (m *Manager) RememberManagementPeer(raw string) {
	if m == nil || raw == "" {
		return
	}
	if host, _, e := net.SplitHostPort(raw); e == nil {
		raw = host
	}
	if ip, e := netip.ParseAddr(raw); e == nil {
		raw = ip.Unmap().String()
	} else {
		raw = strings.TrimSuffix(strings.ToLower(raw), ".")
	}
	peers := &m.selfPeers
	for {
		prior := peers.value.Load()
		var next []string
		if prior != nil {
			if slices.Contains(*prior, raw) {
				return
			}
			next = slices.Clone(*prior)
			if len(next) >= 128 {
				next = next[len(next)-127:]
			}
		}
		next = append(next, raw)
		if peers.value.CompareAndSwap(prior, &next) {
			return
		}
	}
}
