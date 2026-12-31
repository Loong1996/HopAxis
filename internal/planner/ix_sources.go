package planner

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// IXLink is a directed business hop, not a management connection. Its key
// also scopes observations to the address used from that exact predecessor.
type IXLink struct {
	Key, From, To, Domain, Host, Bind, Protocol string
}

func ixLink(from, to spec.Node, override string) IXLink {
	host := override
	if host == "" {
		host = to.ReachableFrom[from.ID]
	}
	if host == "" {
		host = to.Address
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	domain := strings.ToLower(strings.TrimSuffix(from.Address, "."))
	bind := to.Bind
	if bind == "" {
		bind = "0.0.0.0"
		if strings.Contains(to.Address, ":") {
			bind = "::"
		}
	} else if a, err := netip.ParseAddr(bind); err == nil {
		bind = a.String()
	}
	key := identity("ix-sources/v1", from.ID, to.ID, domain, host, bind)
	return IXLink{Key: key, From: from.ID, To: to.ID, Domain: domain, Host: host, Bind: bind}
}

// IXSourceKey selects the same directed edge as the listener planner.
// The override is the actual host already checked against the committed path.
func IXSourceKey(from, to spec.Node, host string) string { return ixLink(from, to, host).Key }

// AutomaticIX enumerates only the adjacent pairs in a validated, resolved
// catalog. Never probe user-controlled targets, merchant endpoints, management
// addresses or WireGuard links. Candidate layers form a product only with
// their immediate neighbours.
func AutomaticIX(c spec.Catalog) map[string]IXLink {
	nodes := make(map[string]spec.Node, len(c.Nodes))
	auto := make(map[string]bool)
	for _, n := range c.Nodes {
		nodes[n.ID] = n
		if n.Address != "" && n.EgressIP == "" {
			auto[n.ID] = true
		}
	}
	if len(auto) == 0 {
		return nil
	}
	out := map[string]IXLink{}
	add := func(from, to, override, proto string) {
		if !auto[from] || nodes[to].ID == "" || from == to {
			return
		}
		e := ixLink(nodes[from], nodes[to], override)
		e.Protocol = proto
		if old, ok := out[e.Key]; ok && old.Protocol != proto {
			e.Protocol = "both"
		}
		out[e.Key] = e
	}
	for _, t := range c.Templates {
		if t.WireGuard != "" {
			continue
		}
		proto := t.Protocol
		switch {
		case t.Driver == "gost" || t.StreamProfile != "" || t.Policy != nil && t.Policy.Strategy == "reverse":
			proto = "tcp"
		case t.Driver == "fxp-v2udp":
			proto = "udp"
		}
		for _, p := range t.Paths {
			prev := []string{p.Entry}
			for i, hop := range p.Hops {
				next := []string{hop}
				if i < len(p.HopCandidates) {
					next = append(next, p.HopCandidates[i]...)
				}
				for _, a := range prev {
					for _, b := range next {
						add(a, b, "", proto)
					}
				}
				prev = next
			}
			if t.Policy != nil {
				for _, id := range t.Policy.Exits {
					if t.Policy.Strategy == "reverse" {
						add(id, p.Entry, t.Policy.ReverseAddress, proto)
						continue
					}
					for _, a := range prev {
						add(a, id, "", proto)
					}
				}
			}
		}
	}
	return out
}

var ErrIXPending = errors.New("来源不明确，尚未确认实际出口 IP")

// A missing source may be saved as a template, never as a live grant.
// Explicit egress_ip is authoritative. A literal remains usable before a probe.
func (inv *inventory) checkSource(t spec.Template, from, to *node, override string) error {
	v4 := !strings.Contains(to.Bind, ":")
	if from.source.IsValid() {
		if from.source.Is4() != v4 {
			return fmt.Errorf("节点 %s 出口 IP 与 %s 监听地址的地址族不匹配", from.ID, to.ID)
		}
		if from.EgressIP != "" || t.WireGuard != "" {
			return nil
		}
	}
	if t.WireGuard == "" {
		e := ixLink(from.Node, to.Node, override)
		if inv.domains == nil {
			inv.domains = map[string]bool{}
		}
		inv.domains[e.Key] = true
		if len(inv.domains) > 16384 {
			return errors.New("域名中转相邻路径超过 16384 组，请缩小入口组或候选范围")
		}
		if sources := inv.ix[e.Key]; len(sources) > 0 {
			for _, prefix := range sources {
				if strings.Contains(prefix, ":") == v4 {
					return fmt.Errorf("节点 %s 与 %s 出站源地址族不匹配", from.ID, to.ID)
				}
			}
			return nil
		}
		if from.source.IsValid() || !inv.live[t.ID] {
			return nil
		}
		return fmt.Errorf("节点 %s 连接 %s 的%w。请先保存模板并等待域名解析或相邻节点核验，或在上游节点手动填写「出站源 IP」", from.ID, to.ID, ErrIXPending)
	}
	return fmt.Errorf("节点 %s 连接 %s 的专网来源不明确，请填写实际出口 IP", from.ID, to.ID)
}

// Only controller-owned single addresses of the expected family are eligible.
// Never reinterpret an absent IP or DNS answer as an unrestricted listener.
func (inv *inventory) sourcePrefixes(from, to *node, override, wireguard string) []string {
	if from.EgressIP != "" || wireguard != "" && from.source.IsValid() {
		return []string{netip.PrefixFrom(from.source, from.source.BitLen()).String()}
	}
	found := inv.ix[ixLink(from.Node, to.Node, override).Key]
	if !from.source.IsValid() {
		return found
	}
	prefix := netip.PrefixFrom(from.source, from.source.BitLen()).String()
	if slices.Contains(found, prefix) {
		return found
	}
	return append([]string{prefix}, found...)
}

func (inv *inventory) attachIX(c spec.Catalog, sources map[string][]string) error {
	inv.live = map[string]bool{}
	for _, s := range c.Services {
		if !s.Disabled {
			inv.live[s.TemplateID] = true
		}
	}
	if len(sources) == 0 {
		return nil
	}
	inv.ix = map[string][]string{}
	// Don't trust a restored cache or compute the graph of an unvalidated
	// draft. Validate the family again when the edge is actually referenced.
	for key, ips := range sources {
		if len(ips) > spec.MaxIXSources {
			return fmt.Errorf("中转出站源 IP 数量超限")
		}
		var prefixes []string
		for _, raw := range ips {
			ip, ok := ipAddress(raw, false)
			if !ok || ip.IsLinkLocalUnicast() {
				return fmt.Errorf("中转出站源 IP 无效")
			}
			prefixes = append(prefixes, netip.PrefixFrom(ip, ip.BitLen()).String())
		}
		slices.Sort(prefixes)
		inv.ix[key] = slices.Compact(prefixes)
	}
	return nil
}

// IXProbePort returns a high, otherwise unused tuple in the operator's pool.
// It never rents a business port or assumes that NAT is identity-mapped.
func IXProbePort(n spec.Node, plan spec.Plan, protocol string, offset int) (int, int) {
	v, err := newNode(n)
	if err != nil || len(v.ports) == 0 || offset < 0 || offset > 15 {
		return 0, 0
	}
	used := map[int]bool{}
	for _, l := range plan.Listeners {
		if l.NodeID == n.ID && l.Strategy != "reverse-exit" && (l.Protocol == protocol || l.Protocol == "both") {
			used[l.Port] = true
		}
	}
	for _, h := range plan.EntryHolds {
		if slot, ok := h.Ports[n.ID]; ok {
			used[slot.Port] = true
		}
	}
	for _, h := range plan.SelfHolds {
		for _, slot := range h.Ports[n.ID] {
			used[slot.Port] = true
		}
	}
	for _, group := range plan.ManagedWG {
		if w, ok := group[n.ID]; ok {
			used[int(w.Listen)] = true
		}
	}
	if p := n.IXProbePort; p != 0 {
		if used[p] {
			return 0, 0
		}
		return p, v.external(p)
	}
	var candidates []int
	for i := len(v.ports) - 1; i >= 0 && len(candidates) <= offset; i-- {
		for port := v.ports[i].last; port >= max(1024, v.ports[i].first) && len(candidates) <= offset; port-- {
			if !used[port] && v.invalid(port) == "" && v.external(port) >= 1024 {
				candidates = append(candidates, port)
			}
		}
	}
	if len(candidates) == 0 {
		return 0, 0
	}
	p := candidates[offset%len(candidates)]
	return p, v.external(p)
}
