package control

import (
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A minimal projection of the committed graph. Heartbeats cannot select
// arbitrary listener IDs, enlarge the index, or cause a probe of another hop.
type flowListener struct {
	ID                       string
	Node                     string `json:"node_id"`
	Role, Protocol, Strategy string
	Tunnel                   *struct {
		RelayID string `json:"relay_id"`
	}
	from []string
}

func (h *heartbeatIndex) flowChain(ids []string, exits []spec.ExitBranch) {
	connect := func(a, b string) {
		prev, next := h.flows[a], h.flows[b]
		if prev == nil || next == nil {
			return
		}
		if next.Strategy == "reverse-exit" {
			if prev.Strategy != "reverse" || prev.Tunnel == nil {
				return
			}
			prev, next = next, h.flows[prev.Tunnel.RelayID]
			if next == nil || next.Strategy != "reverse-accept" {
				return
			}
		}
		if next.Role == "transit" && !slices.Contains(next.from, prev.Node) {
			next.from = append(next.from, prev.Node)
		}
	}
	path := func(p []string) {
		for i := 1; i < len(p); i++ {
			connect(p[i-1], p[i])
		}
	}
	path(ids)
	for _, exit := range exits {
		if len(exit.ListenerIDs) > 0 {
			path(exit.ListenerIDs)
		} else if len(ids) == 1 && exit.Mapping == "" {
			connect(ids[0], exit.ListenerID)
		} else if len(ids) >= 2 {
			connect(ids[len(ids)-2], exit.ListenerID)
		}
	}
}
func (h *heartbeatIndex) indexFlowRoute(ids []string, exits []spec.ExitBranch, backup []spec.RelayBranch) {
	h.flowChain(ids, exits)
	for _, p := range backup {
		h.flowChain(p.ListenerIDs, p.Exits)
	}
}
func (h *heartbeatIndex) indexFlowPlan(plan spec.Plan) {
	h.flows = make(map[string]*flowListener, len(plan.Listeners))
	for _, l := range plan.Listeners {
		v := &flowListener{ID: l.ID, Node: l.NodeID, Role: l.Role, Protocol: l.Protocol, Strategy: l.Strategy}
		if l.Strategy == "reverse" && l.Tunnel != nil {
			v.Tunnel = &struct {
				RelayID string `json:"relay_id"`
			}{l.Tunnel.RelayID}
		}
		h.flows[v.ID] = v
	}
	for _, r := range plan.Routes {
		h.indexFlowRoute(r.ListenerIDs, r.Exits, r.RelayPaths)
	}
}
func (h *heartbeatIndex) flowOwner(node, listener, network string) *flowListener {
	if h == nil {
		return nil
	}
	v := h.flows[listener]
	if v == nil || v.Node != node || v.Protocol != "both" && v.Protocol != network {
		return nil
	}
	return v
}
