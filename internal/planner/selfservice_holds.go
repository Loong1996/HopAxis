package planner

import (
	"errors"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Count materialized (entry, port) tuples, including other active and pending
// entitlements. Allow full-width segments on multiple independent entries
// while bounding planner memory for large fan-outs.
const maxSelfHoldSlots = 4 * 65535

// The source may hold whole ports with no Service rows yet. Exact local
// and advertised tuples must keep matching even on unrelated catalog edits.
// A used part of a reservation is represented by its actual listener; the
// unused protocol remains reserved on that port.
func (inv *inventory) selfHoldRequests(holds map[string]spec.SelfPortHold) ([]request, error) {
	if len(holds) == 0 {
		return nil, nil
	}
	type slot struct {
		source, node string
		port         int
	}
	claimed := map[slot]occupied{}
	for _, v := range inv.services {
		if v.Self == nil || v.Disabled {
			continue
		}
		h, ok := holds[v.Self.Source]
		if !ok {
			continue
		}
		t, err := selfTemplate(inv.templates[v.TemplateID], v)
		if err != nil {
			return nil, err
		}
		if v.Owner != h.Owner || v.Port < h.First || v.Port > h.Last {
			return nil, errors.New("权益规则超出原保留端口")
		}
		for _, path := range t.Paths {
			if len(h.Ports[path.Entry]) == 0 {
				return nil, errors.New("新入口尚未取得该权益的保留端口")
			}
			k := slot{v.Self.Source, path.Entry, v.Port}
			p := claimed[k]
			p.add(t.Protocol, v.ID)
			claimed[k] = p
		}
	}
	var out []request
	total := 0
	for id, h := range holds {
		if id == "" || h.Owner == "" || h.First < 1 || h.Last < h.First || h.Last > 65535 || len(h.Ports) == 0 {
			return nil, errors.New("保留端口记录无效")
		}
		for entry, slots := range h.Ports {
			n := inv.nodes[entry]
			total += len(slots)
			if n == nil || len(slots) != h.Last-h.First+1 || total > maxSelfHoldSlots {
				return nil, errors.New("保留端口超过上限或仍被移除的入口占用")
			}
			for i, ep := range slots {
				if ep.Port != h.First+i || n.invalid(ep.Port) != "" || n.endpoint(ep.Port) != ep.Endpoint {
					return nil, errors.New("入口端口池或 NAT 变更影响已预留的自助端口")
				}
				used := claimed[slot{id, entry, ep.Port}]
				proto := "both"
				switch {
				case used.tcp != "" && used.udp != "":
					continue
				case used.tcp != "":
					proto = "udp"
				case used.udp != "":
					proto = "tcp"
				}
				out = append(out, request{nodes: []*node{n}, proto: proto, description: "已售自助权益预留", fixed: ep.Port})
			}
		}
	}
	return out, nil
}

// Reserve one contiguous intersection across all templates in this product.
// A renewal or a sync must preserve the existing segment. Compute the
// materialized endpoint here, before any catalog or host can change.
func SelfPortReservation(c spec.Catalog, previous spec.Plan, templates []string, owner, source string, first, last, count, preferred int) (spec.SelfPortHold, error) {
	var result spec.SelfPortHold
	if first < 1 || last > 65535 || first > last || count < 1 || last-first+1 < count {
		return result, errors.New("连续保留端口数量超出可用区间")
	}
	seen := map[string]bool{}
	var t spec.Template
	for _, item := range c.Templates {
		if !slices.Contains(templates, item.ID) {
			continue
		}
		for _, p := range item.Paths {
			if !seen[p.Entry] {
				t.Paths = append(t.Paths, p)
				seen[p.Entry] = true
			}
		}
	}
	slots := len(t.Paths) * count
	for id, existing := range previous.SelfHolds {
		if id != source {
			for _, entries := range existing.Ports {
				slots += len(entries)
			}
		}
	}
	if slots > maxSelfHoldSlots {
		return result, errors.New("预留入口元组达到上限")
	}
	// Ignore only the existing listeners of this exact entitlement when
	// reclaiming its own segment, never another product of the same account.
	own := map[string]bool{}
	for _, v := range c.Services {
		if v.Self != nil && v.Owner == owner && v.Self.Source == source {
			own[v.ID] = true
		}
	}
	previous.Listeners = slices.DeleteFunc(slices.Clone(previous.Listeners), func(l spec.Listener) bool { return l.Role == "entry" && own[l.ServiceID] })
	ports, err := SelfCandidatePorts(c, previous, t, "both", first, last, "", source)
	if err != nil {
		return result, err
	}
	run := 0
	for i, port := range ports {
		if i == 0 || port != ports[i-1]+1 {
			run = 0
		}
		run++
		if run >= count && (preferred == 0 || port-count+1 == preferred) {
			result = spec.SelfPortHold{Owner: owner, First: port - count + 1, Last: port, Ports: map[string][]spec.EntryPort{}}
			break
		}
	}
	if result.First == 0 {
		return result, errors.New("没有连续的共同可用端口，或原保留段已与入口池、NAT、其他库存冲突")
	}
	for _, nodeSpec := range c.Nodes {
		if !seen[nodeSpec.ID] {
			continue
		}
		n, e := newNode(nodeSpec)
		if e != nil {
			return result, e
		}
		for i := result.First; i <= result.Last; i++ {
			result.Ports[n.ID] = append(result.Ports[n.ID], spec.EntryPort{Port: i, Endpoint: n.endpoint(i)})
		}
	}
	return result, nil
}
