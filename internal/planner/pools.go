package planner

import (
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"strconv"
	"strings"
)

type PortSummary struct {
	Total    int         `json:"total"`
	Used     int         `json:"used"`
	Free     int         `json:"free"`
	Blocked  int         `json:"blocked"`
	Excluded int         `json:"excluded"`
	Shared   int         `json:"shared"`
	Manual   bool        `json:"manual"`
	Ranges   []PortRange `json:"ranges"`
}
type PortRange struct {
	Start  int    `json:"start"`
	End    int    `json:"end"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// InspectPool classifies catalog reservations only; external processes can
// still bind a free port between planning and application.
func InspectPool(c spec.Catalog, plan spec.Plan, id, proto string) (PortSummary, error) {
	var result PortSummary
	if !validProtocol(proto) {
		return result, fmt.Errorf("协议无效")
	}
	inv, e := inspect(c, plan.IXSources)
	if e != nil {
		return result, e
	}
	n := inv.nodes[id]
	if n == nil {
		return result, fmt.Errorf("找不到节点")
	}
	refs := references(plan.Routes)
	used := map[int][]string{}
	shared := map[int]bool{}
	alloc := newAllocator(inv)
	holds, err := inv.holdRequests(plan.EntryHolds)
	if err != nil {
		return result, err
	}
	for _, r := range holds {
		alloc.reserve(r, r.fixed)
	}
	for _, l := range plan.Listeners {
		if l.Strategy == "reverse-exit" {
			continue
		}
		if l.Protocol != "both" && proto != "both" && l.Protocol != proto {
			continue
		}
		if l.NodeID != id {
			other := inv.nodes[l.NodeID]
			if other == nil {
				continue
			}
			key := socket{other.Address, other.external(l.Port)}
			o := alloc.advertised[key]
			o.add(l.Protocol, "节点 "+other.Name)
			alloc.advertised[key] = o
			continue
		}
		desc := l.Protocol + " · 入口 " + l.ServiceID
		if l.Role == "transit" {
			desc = l.Protocol + " · 中转 · " + strconv.Itoa(len(refs[l.ID])) + " 条路径"
			shared[l.Port] = len(refs[l.ID]) > 1
			if l.Strategy == "reverse-accept" {
				desc = "tcp · 反向隧道承载口"
			}
		}
		if n.nat[l.Port] != 0 {
			desc += " · NAT " + strconv.Itoa(n.nat[l.Port])
		}
		used[l.Port] = append(used[l.Port], desc)
	}
	result.Manual = len(n.ports) == 0
	for p := 1; p <= 65535; p++ {
		state, detail := "free", ""
		switch {
		case len(used[p]) != 0:
			result.Used++
			state, detail = "used", strings.Join(used[p], "，")
			if shared[p] {
				result.Shared++
				state = "shared"
			}
		case n.used[p].conflict(proto) != "":
			result.Blocked++
			state, detail = "blocked", n.used[p].conflict(proto)
			if n.nat[p] != 0 {
				detail += " · NAT " + strconv.Itoa(n.nat[p])
			}
		case result.Manual || n.ports.next(p) != p:
			continue
		case n.excluded[p]:
			result.Excluded++
			state = "excluded"
		default:
			detail = n.invalid(p)
			if detail == "" {
				detail = alloc.advertised[socket{n.Address, n.external(p)}].conflict(proto)
			}
			if detail != "" {
				result.Blocked++
				state = "blocked"
			} else {
				result.Free++
			}
		}
		result.Total++
		last := len(result.Ranges) - 1
		if last >= 0 && result.Ranges[last].End+1 == p && result.Ranges[last].State == state && result.Ranges[last].Detail == detail {
			result.Ranges[last].End = p
		} else {
			result.Ranges = append(result.Ranges, PortRange{p, p, state, detail})
		}
	}
	return result, nil
}
