package control

import (
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func recentInterfaces(x *spec.Resources, now time.Time) bool {
	return x != nil && !x.SampledAt.IsZero() && !x.SampledAt.After(now) && now.Sub(x.SampledAt) < 3*time.Minute &&
		len(x.Addresses) <= 64 && len(x.Public) <= 64
}

// Public is the Node's explicit subset. Older Nodes can supply just this
// list. Never infer external reachability from a private interface or from a
// stored preference. Keep the original order of a Node's public candidates.
func interfaceIPs(x *spec.Resources) (public, local []netip.Addr) {
	all := make(map[netip.Addr]bool, len(x.Addresses))
	for _, raw := range x.Addresses {
		if ip, err := netip.ParseAddr(raw); err == nil && ip.IsGlobalUnicast() && ip.Zone() == "" && !ip.Is4In6() && !all[ip] {
			local = append(local, ip)
			all[ip] = true
		}
	}
	for _, raw := range x.Public {
		ip, err := netip.ParseAddr(raw)
		if err != nil || len(x.Addresses) != 0 && !all[ip] || slices.Contains(public, ip) {
			continue
		}
		if dnsupdate.Public(ip, "A") || dnsupdate.Public(ip, "AAAA") {
			public = append(public, ip)
		}
	}
	local = slices.DeleteFunc(local, func(ip netip.Addr) bool { return slices.Contains(public, ip) })
	return public, local
}

// Address preferences never change the advertised host, NAT, source policy
// or per-upstream overrides. In particular, do not cross network scopes when
// falling back from a pinned interface.
func primaryAddresses(n spec.Node, st spec.NodeStatus, now time.Time) spec.PrimaryAddresses {
	var out spec.PrimaryAddresses
	switch {
	case !st.Enrolled || !st.Online || st.Diverged || st.Error != "":
		out.Reason = "节点未接入、离线或运行异常"
	case !recentInterfaces(st.Resources, now):
		out.Reason = "缺少最近 3 分钟的网卡采样"
	default:
		public, local := interfaceIPs(st.Resources)
		all := append(public, local...)
		out.IPv4 = primaryFamily(n.PrimaryIPv4, all, true)
		out.IPv6 = primaryFamily(n.PrimaryIPv6, all, false)
		if len(all) == 0 {
			out.Reason = "网卡未上报可用单播地址"
		}
	}
	return out
}

var sharedIPv4 = netip.MustParsePrefix("100.64.0.0/10")

func primaryFamily(pin string, ips []netip.Addr, v4 bool) spec.PrimaryAddress {
	want, _ := netip.ParseAddr(pin)
	var out spec.PrimaryAddress
	for _, ip := range ips {
		if ip.Is4() != v4 {
			continue
		}
		out.Candidates = append(out.Candidates, ip.String())
		sameScope := ip.IsPrivate() == want.IsPrivate() && sharedIPv4.Contains(ip) == sharedIPv4.Contains(want)
		if ip == want || out.Selected == "" && (pin == "" || sameScope) {
			out.Selected = ip.String()
		}
	}
	out.Fallback = pin != "" && out.Selected != "" && out.Selected != want.String()
	return out
}

// Do not trust a claimed "primary" field on the wire. Only the controller
// knows the preference stored in the committed catalog.
func setPrimaryStatus(n spec.Node, st *spec.NodeStatus, now time.Time) {
	if st.Resources != nil {
		p := primaryAddresses(n, *st, now)
		st.Resources.Primary = &p
	}
}

// Preserve the old priority of a configured address. An explicit interface-
// only rule can follow the Node even when the manual address is a literal.
func dnsAddresses(n spec.Node, st spec.NodeStatus, now time.Time) []netip.Addr {
	var out []netip.Addr
	if ip, err := netip.ParseAddr(n.Address); err == nil {
		out = append(out, ip)
	}
	if !recentInterfaces(st.Resources, now) {
		return out
	}
	public, _ := interfaceIPs(st.Resources)
	for i, pin := range []string{n.PrimaryIPv4, n.PrimaryIPv6} {
		f := primaryFamily(pin, public, i == 0)
		if f.Selected == "" {
			continue
		}
		for _, raw := range append([]string{f.Selected}, f.Candidates...) {
			ip := netip.MustParseAddr(raw)
			if !slices.Contains(out, ip) {
				out = append(out, ip)
			}
		}
	}
	return out
}

func (r *dnsSource) loadAddresses(n spec.Node, st spec.NodeStatus, rule dnsupdate.Rule, now time.Time) {
	if rule.InterfacesOnly {
		n.Address = ""
	}
	r.ips = dnsAddresses(n, st, now)
}
