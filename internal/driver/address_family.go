package driver

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func familyMatch(ip netip.Addr, selected string) bool {
	return ip.IsValid() && !ip.Is4In6() && (selected == "" || selected == "ipv4" && ip.Is4() || selected == "ipv6" && ip.Is6())
}
func (c *config) validateFamilies() error {
	if !c.HasFamily() {
		return nil
	}
	if c.Role != "entry" || !spec.ValidFamily(c.ListenFamily) || !spec.ValidFamily(c.TargetFamily) || !familyMatch(c.address.Addr(), c.ListenFamily) ||
		!slices.Contains([]string{"native", "socat", "nginx", "gost", "realm"}, c.Driver) || c.WireGuard != "" || c.Stream != nil || c.FXP != nil || c.Tunnel != nil || c.Strategy != "" {
		return errors.New("address family incompatible with listener")
	}
	targets := []string{c.Target}
	if c.Targets != nil {
		targets = append(targets, c.Targets.Addresses...)
	}
	for _, v := range targets {
		if ap, err := netip.ParseAddrPort(v); err == nil && !familyMatch(ap.Addr(), c.TargetFamily) {
			return errors.New("destination address family mismatch")
		}
	}
	return nil
}
func familyNetwork(network, family string) string {
	if family == "ipv4" {
		return network + "4"
	}
	if family == "ipv6" {
		return network + "6"
	}
	return network
}

// External commands do not share the Go dialer's address selection. Resolve
// once on launch to a checked literal, never passing an unfiltered hostname.
func (c *config) childTarget(ctx context.Context) (*config, error) {
	if c.TargetFamily == "" {
		return c, nil
	}
	if _, e := netip.ParseAddrPort(c.Target); e == nil {
		return c, nil
	}
	if c.SelfTargets != nil {
		return nil, spec.ErrSelfTarget
	}
	h, p, e := net.SplitHostPort(c.Target)
	if e != nil {
		return nil, e
	}
	query, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	ips, e := net.DefaultResolver.LookupNetIP(query, familyNetwork("ip", c.TargetFamily), h)
	if e != nil {
		return nil, errors.New("selected target family unavailable")
	}
	for _, ip := range ips {
		if !familyMatch(ip, c.TargetFamily) {
			continue
		}
		x := *c
		x.Target, e = c.target(net.JoinHostPort(ip.String(), p))
		if e != nil {
			return nil, e
		}
		return &x, nil
	}
	return nil, errors.New("no address in selected destination family")
}
