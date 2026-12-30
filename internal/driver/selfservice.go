package driver

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Resolve on the actual egress, never on the control plane. A connection
// uses the checked IP, not a subsequent lookup by a different component.
type selfResolver interface {
	LookupCNAME(context.Context, string) (string, error)
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

var selfDNS = &net.Resolver{PreferGo: true, StrictErrors: true}

func localSelfDestinations() (map[netip.Addr]bool, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, spec.ErrSelfTarget
	}
	found := map[netip.Addr]bool{}
	for _, a := range addrs {
		host, _, _ := strings.Cut(a.String(), "/")
		if ip, e := netip.ParseAddr(host); e == nil {
			found[ip.Unmap()] = true
		}
	}
	return found, nil
}

func resolveSelfDestination(ctx context.Context, resolver selfResolver, p *spec.SelfDialPolicy, target string, guards ...*managementPeers) (string, error) {
	return resolveSelfAccess(ctx, resolver, p, target, nil, guards...)
}

func resolveSelfAccess(ctx context.Context, resolver selfResolver, p *spec.SelfDialPolicy, target string, groups *access.Runtime, guards ...*managementPeers) (string, error) {
	return resolveSelfFamily(ctx, resolver, p, target, groups, "", guards...)
}
func resolveSelfFamily(ctx context.Context, resolver selfResolver, p *spec.SelfDialPolicy, target string, groups *access.Runtime, family string, guards ...*managementPeers) (string, error) {
	if p == nil {
		return target, nil
	}
	if p.AccessGroup != "" && !groups.Valid(p.AccessGroup, p.AccessRevision) {
		return "", spec.ErrSelfTarget
	}
	var peers []string
	if len(guards) > 0 {
		peers = guards[0].snapshot()
	}
	if err := p.CheckAddress(target); err != nil {
		return "", err
	}
	host, raw, _ := net.SplitHostPort(target)
	if spec.SelfHostProtected(peers, host) {
		return "", spec.ErrSelfTarget
	}
	port, _ := strconv.Atoi(raw)
	local, err := localSelfDestinations()
	if err != nil {
		return "", err
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		if !familyMatch(ip, family) || local[ip.Unmap()] || p.AccessGroup != "" && !groups.AllowsAll(p.AccessGroup, []netip.Addr{ip}) {
			return "", spec.ErrSelfTarget
		}
		return target, nil
	}
	canonical, err := resolver.LookupCNAME(ctx, host+".")
	if err != nil {
		return "", spec.ErrSelfTarget
	}
	canonical = strings.ToLower(strings.TrimSuffix(canonical, "."))
	if _, err = p.Destination(canonical, port); err != nil || spec.SelfHostProtected(peers, canonical) {
		return "", spec.ErrSelfTarget
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", canonical+".")
	if err != nil || len(ips) == 0 || len(ips) > 64 {
		return "", spec.ErrSelfTarget
	}
	// Never use a cached source address as a destination. Check every fresh
	// egress answer against the additional group, then dial a checked literal.
	if p.AccessGroup != "" && !groups.AllowsAll(p.AccessGroup, ips) {
		return "", spec.ErrSelfTarget
	}
	var chosen string
	for _, ip := range ips {
		if local[ip.Unmap()] || slices.Contains(peers, ip.Unmap().String()) {
			return "", spec.ErrSelfTarget
		}
		value, e := p.Destination(ip.Unmap().String(), port)
		if e != nil {
			return "", spec.ErrSelfTarget
		}
		if chosen == "" && familyMatch(ip.Unmap(), family) {
			chosen = value
		}
	}
	if chosen == "" {
		return "", spec.ErrSelfTarget
	}
	return chosen, nil
}

func (m *Manager) prepareSelfDestination(c *config) error {
	if c.SelfTargets == nil {
		return nil
	}
	p := *c.SelfTargets
	if p.Validate() != nil {
		return spec.ErrSelfTarget
	}
	p.Protected = slices.Clone(p.Protected)
	p.Denied = slices.Clone(p.Denied)
	p.Domains = slices.Clone(p.Domains)
	p.Ports = slices.Clone(p.Ports)
	p.NarrowPorts = slices.Clone(p.NarrowPorts)
	p.Ranges = slices.Clone(p.Ranges)
	p.Narrow = slices.Clone(p.Narrow)
	if m.managementHost != "" {
		p.Protected = append(p.Protected, m.managementHost)
	}
	c.selfPeers = &m.selfPeers
	p.Protected = append(p.Protected, m.selfPeers.snapshot()...)
	c.SelfTargets = &p
	if c.RelayHop || c.Driver == "external" || c.Tunnel != nil && !(c.exit() || c.Strategy == "reverse-exit") {
		return spec.ErrSelfTarget
	}
	targets := []string{c.Target}
	if c.Targets != nil {
		targets = append(targets, c.Targets.Addresses...)
	}
	if c.Tunnel != nil && c.exit() {
		targets = c.Tunnel.Targets
	}
	if len(targets) == 0 {
		return spec.ErrSelfTarget
	}
	local, err := localSelfDestinations()
	if err != nil {
		return err
	}
	for _, value := range targets {
		if err := p.CheckAddress(value); err != nil {
			return err
		}
		addr, e := netip.ParseAddrPort(value)
		if e == nil {
			if local[addr.Addr().Unmap()] {
				return spec.ErrSelfTarget
			}
			continue
		}
		// A sidecar that resolves its own DNS would create a second,
		// unchecked lookup. These drivers may receive literals only.
		if c.Driver != "native" && !spec.ManagedNAT(c.Driver) && !(c.Driver == "gost" && c.Tunnel != nil) || c.Driver == "native" && c.WireGuard != "" {
			return spec.ErrSelfTarget
		}
	}
	return nil
}
