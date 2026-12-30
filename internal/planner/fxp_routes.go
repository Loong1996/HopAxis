package planner

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The FXP frames are opaque at each fixed transit. Each branch has its own
// reserved sockets, next-hop grant and independent end-to-end FXP credentials.
// No relay receives an FXP key. Entries never have a route around a fixed hop.
func (b *builder) expandFXP(t spec.Template, path spec.Path, entry *spec.Listener, scope string) spec.Route {
	relays := path.Hops
	var exits []string
	if t.Policy == nil {
		exits = relays[len(relays)-1:]
		relays = relays[:len(relays)-1]
	} else {
		exits = t.Policy.Exits
		entry.Strategy = t.Policy.Strategy
	}
	r := spec.Route{ServiceID: entry.ServiceID, Entry: entry.NodeID, Target: entry.Target}
	for _, exit := range exits {
		nodes := append([]string{entry.NodeID}, relays...)
		nodes = append(nodes, exit)
		ids := make([]string, len(nodes))
		ids[0] = entry.ID
		branch := identity("v2-route", scope, entry.ID, strings.Join(nodes, ","), entry.Target)
		last := len(nodes) - 1
		ids[last] = b.transit(t, branch, b.nodes[exit], b.nodes[nodes[last-1]], entry.Target, "")
		b.listeners[ids[last]].FXP.Routed = true
		carrier := t.Protocol
		if t.Driver == "fxp-v2udp" {
			carrier = "udp"
		}
		transit := spec.Template{Driver: "native", Protocol: carrier, TransitMeter: t.TransitMeter, WireGuard: t.WireGuard}
		for i := last - 1; i > 0; i-- {
			ids[i] = b.transit(transit, branch, b.nodes[nodes[i]], b.nodes[nodes[i-1]], "", ids[i+1])
			if t.WireGuard != "" {
				b.listeners[ids[i]].FXPRelayNext = ids[i+1]
			}
		}
		if r.ListenerIDs == nil {
			r.ListenerIDs = slices.Clone(ids)
		}
		r.Exits = append(r.Exits, spec.ExitBranch{NodeID: exit, ListenerID: ids[last], ListenerIDs: ids})
	}
	return r
}
func (b *builder) resolveFXP(r *spec.Route, entry *spec.Listener) error {
	seen := map[string]bool{}
	for i := range r.Exits {
		branch := &r.Exits[i]
		branch.Via = b.routeVia(branch.ListenerIDs, nil)
		branch.Endpoint = branch.Via[len(branch.Via)-1]
		addr := branch.Via[0]
		if seen[addr] {
			return fmt.Errorf("FXP 分支的第一跳地址冲突")
		}
		seen[addr] = true
		exit := b.listeners[branch.ListenerID].FXP
		link := spec.FXPLink{V3Transport: exit.V3Transport, V3Options: exit.V3Options.Clone(), LinkID: branch.ListenerID, Protocol: entry.Protocol, Routed: true, Endpoint: addr, Next: branch.ListenerIDs[1]}
		if i == 0 {
			entry.FXP = &link
		} else {
			entry.FXPAlternates = append(entry.FXPAlternates, link)
		}
	}
	return nil
}
