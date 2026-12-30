package planner

import (
	"net"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A short external test uses a dedicated high port. Exclude all business
// ranges (including unallocated slots), fixed listeners, NAT mappings and
// paid holds before starting, and repeat on every live authorization.
func NetworkTestPort(n spec.Node, plan spec.Plan, p spec.HealthIperf) bool {
	checked, e := newNode(n)
	if e != nil || p.Validate() != nil || checked.excluded[p.Port] || len(checked.ports) > 0 && checked.ports.next(p.Port) == p.Port {
		return false
	}
	for _, m := range n.NAT {
		if m.Port == p.Port || m.External == p.Port {
			return false
		}
	}
	endpoint := net.JoinHostPort(p.Address, strconv.Itoa(p.Port))
	for _, l := range plan.Listeners {
		if l.NodeID == n.ID && l.Port == p.Port {
			return false
		}
	}
	for _, r := range plan.Routes {
		if r.Endpoint == endpoint {
			return false
		}
	}
	for _, hold := range plan.EntryHolds {
		for node, v := range hold.Ports {
			if node == n.ID && v.Port == p.Port || v.Endpoint == endpoint {
				return false
			}
		}
	}
	for _, hold := range plan.SelfHolds {
		for node, entries := range hold.Ports {
			for _, v := range entries {
				if node == n.ID && v.Port == p.Port || v.Endpoint == endpoint {
					return false
				}
			}
		}
	}
	return true
}
