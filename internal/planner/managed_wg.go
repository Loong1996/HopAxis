package planner

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The overlay lives only on these exact private adjacent edges. It does not
// rewrite the catalog, entry address, or the same host's other routes.
func (b *builder) wgSource(l *spec.Listener, previous *node) string {
	if _, ok := b.wg[l.WireGuard]; ok {
		b.upstream[l.ID] = append(b.upstream[l.ID], previous.ID)
	}
	return netip.PrefixFrom(previous.source, previous.source.BitLen()).String()
}
func (b *builder) authorizeWG() error {
	if len(b.wg) == 0 {
		return nil
	}
	for _, profile := range b.wg {
		for id, node := range profile {
			if node.Listen == 0 || b.nodes[id] == nil {
				continue
			}
			used := b.nodes[id].used[int(node.Listen)]
			used.add("udp", "WireGuard 承载")
			b.nodes[id].used[int(node.Listen)] = used
		}
	}
	for _, l := range b.listeners {
		members, ok := b.wg[l.WireGuard]
		if !ok {
			continue
		}
		self, ok := members[l.NodeID]
		if !ok || self.Version == 0 {
			return fmt.Errorf("托管专网 %s 尚未授权节点 %s", l.WireGuard, l.NodeID)
		}
		l.WGVersion = self.Version
		if l.Role == "entry" && l.Strategy == "reverse" && l.Tunnel.Endpoint != "" && l.Tunnel.Endpoint != self.Local.String() {
			return fmt.Errorf("托管回连地址须使用入口的专网地址")
		}
	}
	for i := range b.requests {
		r := &b.requests[i]
		if len(r.ids) != 1 {
			continue
		}
		l := b.listeners[r.ids[0]]
		if l == nil || l.WGVersion == 0 || l.Role != "transit" {
			continue
		}
		members := b.wg[l.WireGuard]
		self := members[l.NodeID]
		l.Bind = self.Local.String()
		l.Allow = nil
		src := b.upstream[l.ID]
		if len(src) == 0 {
			return fmt.Errorf("托管专网缺少授权上游")
		}
		var ports []uint16
		for i, from := range src {
			peer := members[from]
			if !peer.Local.IsValid() {
				return fmt.Errorf("托管专网缺少上游 %s", from)
			}
			l.Allow = append(l.Allow, netip.PrefixFrom(peer.Local, peer.Local.BitLen()).String())
			set := self.Allowed[from]
			if l.Tunnel.WireGuardCarrier() {
				set = self.GOST[from]
			}
			if i == 0 {
				ports = slices.Clone(set)
			} else {
				ports = slices.DeleteFunc(ports, func(p uint16) bool { return !slices.Contains(set, p) })
			}
		}
		slices.Sort(ports)
		clone := *r.nodes[0]
		clone.ports = nil
		clone.nat, clone.inverse = nil, nil
		clone.Address = l.Bind
		for _, p := range ports {
			if r.nodes[0].invalid(int(p)) == "" {
				clone.ports = append(clone.ports, span{int(p), int(p)})
			}
		}
		if len(clone.ports) == 0 {
			return fmt.Errorf("节点 %s 的专网端口授权与端口池无交集", l.NodeID)
		}
		r.nodes = []*node{&clone}
		// Different peers' allowed sets can be disjoint even on the same host.
		r.cursorScope = l.WireGuard + "/" + strings.Join(src, ",") + "/"
		if l.Tunnel != nil {
			r.cursorScope += l.Tunnel.Carrier
		}
	}
	return nil
}
