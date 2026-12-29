package planner

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Routes cannot repeat a Node internally. They can still accidentally return
// to their origin via a different service, a NAT alias or a vendor endpoint.
// Collapse each path into edges from its known addresses to its final target,
// then walk the graph independently for each business protocol.
func (b *builder) checkLoops(plan spec.Plan) error {
	for _, proto := range []string{"tcp", "udp"} {
		edges := map[string][]string{}
		for _, r := range plan.Routes {
			entry := b.listeners[r.ListenerIDs[0]]
			if entry.Protocol != "both" && entry.Protocol != proto {
				continue
			}
			last := b.listeners[r.ListenerIDs[len(r.ListenerIDs)-1]]
			target := r.Target
			if len(r.Via) == len(r.ListenerIDs) {
				// The last Via is a fixed mapping with no local namespace.
				mapping := r.Via[len(r.Via)-1]
				edges[mapping] = []string{target}
			} else {
				target = b.localAlias(last.NodeID, target)
			}
			for idx, id := range r.ListenerIDs {
				l := b.listeners[id]
				alias := b.endpoint(id)
				edges[alias] = append(edges[alias], target)
				if idx > 0 && r.Via[idx-1] != alias {
					actual := r.Via[idx-1]
					edges[actual] = append(edges[actual], target)
				}
				ip, _ := netip.ParseAddr(l.Bind)
				if !ip.IsUnspecified() && !ip.IsLoopback() {
					addr := net.JoinHostPort(l.Bind, strconv.Itoa(l.Port))
					if addr != alias {
						edges[addr] = append(edges[addr], target)
					}
				}
			}
		}
		const visiting, done = 1, 2
		state := map[string]uint8{}
		var walk func(string) bool
		walk = func(addr string) bool {
			switch state[addr] {
			case visiting:
				return true
			case done:
				return false
			}
			state[addr] = visiting
			for _, next := range edges[addr] {
				if walk(next) {
					return true
				}
			}
			state[addr] = done
			return false
		}
		for _, r := range plan.Routes {
			if p := b.listeners[r.ListenerIDs[0]].Protocol; p != "both" && p != proto {
				continue
			}
			loop := walk(r.Endpoint)
			for _, hop := range r.Via {
				if walk(hop) {
					loop = true
					break
				}
			}
			if loop {
				return fmt.Errorf("线路 %s 的入口 %s 存在 %s 转发循环，请检查落地和中转映射", r.ServiceID, r.Entry, proto)
			}
		}
	}
	return nil
}

// Loopback destinations refer to the forwarding Node, not the controller or
// other Nodes with the same listener port.
func (b *builder) localAlias(nodeID, target string) string {
	address, port, _ := net.SplitHostPort(target)
	n := b.nodes[nodeID]
	ip, _ := netip.ParseAddr(address)
	bind, _ := netip.ParseAddr(n.Bind)
	local := address == n.Bind || address == "localhost" && (bind.IsLoopback() || bind.IsUnspecified()) ||
		ip.IsLoopback() && bind.IsUnspecified() && ip.BitLen() == bind.BitLen()
	if local {
		num, _ := parsePort(port)
		if _, managed := n.used[num]; managed {
			return n.endpoint(num)
		}
	}
	return target
}
