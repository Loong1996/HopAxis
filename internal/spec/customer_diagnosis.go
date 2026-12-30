package spec

import (
	"net"
	"net/netip"
	"slices"
	"strconv"
)

// DiagnosisTarget is narrower than the permission to forward traffic.
// A public mode, subnet, port range, or DNS suffix alone cannot authorize
// an active check. A name also needs a finite set of literal addresses:
// the driver revalidates every DNS answer against both sets before dialing.
func (p *SelfDialPolicy) DiagnosisTarget(target string) bool {
	if p == nil || p.Validate() != nil || p.CheckAddress(target) != nil {
		return false
	}
	host, raw, _ := net.SplitHostPort(target)
	port, _ := strconv.Atoi(raw)
	exactPort := func(r SelfPortRange) bool { return r.First == r.Last && int(r.First) == port }
	if !slices.ContainsFunc(p.Ports, exactPort) && !slices.ContainsFunc(p.NarrowPorts, exactPort) {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		exactIP := func(prefix netip.Prefix) bool { return prefix.IsSingleIP() && prefix.Addr() == ip }
		return slices.ContainsFunc(p.Ranges, exactIP) || slices.ContainsFunc(p.Narrow, exactIP)
	}
	pins := func(items []netip.Prefix) bool {
		return len(items) > 0 && !slices.ContainsFunc(items, func(item netip.Prefix) bool { return !item.IsSingleIP() })
	}
	return slices.Contains(p.Domains, host) && (pins(p.Ranges) || pins(p.Narrow))
}
