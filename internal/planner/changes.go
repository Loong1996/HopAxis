package planner

import (
	"fmt"
	"maps"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// TLS material is added by the controller after preview. It must neither
// force a change on every plan nor appear in preview/history messages.
func withoutCredentials(l spec.Listener) spec.Listener {
	if t := l.Tunnel; t != nil {
		l.Tunnel = &spec.Tunnel{Protocol: t.Protocol, RelayID: t.RelayID, Endpoint: t.Endpoint, Targets: t.Targets}
	}
	return l
}

func label(l spec.Listener) string {
	role := "中转"
	if l.Role == "entry" {
		role = "入口 " + l.ServiceID
	}
	next := l.Target
	if t := l.Tunnel; t != nil {
		if t.Endpoint != "" {
			next = t.Endpoint + " → " + l.Target
		} else {
			next = fmt.Sprintf("共享隧道（%d 个目标）", len(t.Targets))
		}
	}
	return fmt.Sprintf("%s · %s · %s/%s → %s", l.NodeID, role, net.JoinHostPort(l.Bind, strconv.Itoa(l.Port)), l.Protocol, next)
}

func references(routes []spec.Route) map[string][]string {
	refs := map[string][]string{}
	for _, r := range routes {
		for i, id := range r.ListenerIDs {
			if i > 0 {
				refs[id] = append(refs[id], r.ServiceID+"/"+r.Entry)
			}
		}
	}
	return refs
}

func (b *builder) compare(plan *spec.Plan, previous spec.Plan) error {
	after, before := references(plan.Routes), references(previous.Routes)
	added, removed := map[string]string{}, map[string]string{}
	for _, l := range plan.Listeners {
		old, found := b.prior[l.ID]
		switch {
		case !found:
			plan.Changes = append(plan.Changes, "新增 "+label(l))
			added[l.ID] = l.NodeID
		case !reflect.DeepEqual(l, withoutCredentials(old)):
			plan.Changes = append(plan.Changes, "变更 "+label(l)+" · "+difference(old, l))
			added[l.ID] = l.NodeID
			removed[l.ID] = l.NodeID
		}
		if n := len(after[l.ID]); n > 0 && (found || n > 1) && !slices.Equal(before[l.ID], after[l.ID]) {
			plan.Changes = append(plan.Changes, fmt.Sprintf("复用 %s · 共 %d 条路径", label(l), n))
		}
	}
	for _, old := range previous.Listeners {
		if b.listeners[old.ID] == nil {
			plan.Changes = append(plan.Changes, "删除 "+label(old))
			removed[old.ID] = old.NodeID
		}
	}
	// Public endpoint changes are important even if no Node needs a reload.
	endpoints := map[string]string{}
	for _, r := range previous.Routes {
		if len(r.ListenerIDs) > 0 {
			endpoints[r.ListenerIDs[0]] = r.Endpoint
		}
	}
	for _, r := range plan.Routes {
		if old := endpoints[r.ListenerIDs[0]]; old != "" && old != r.Endpoint {
			plan.Changes = append(plan.Changes, fmt.Sprintf("线路 %s · 入口 %s 对外地址 %s → %s", r.ServiceID, r.Entry, old, r.Endpoint))
		}
	}
	return sequence(plan, previous, added, removed)
}

func difference(old, l spec.Listener) string {
	var fields []string
	if old.Bind != l.Bind || old.Port != l.Port {
		fields = append(fields, "原监听 "+net.JoinHostPort(old.Bind, strconv.Itoa(old.Port)))
	}
	if old.Target != l.Target {
		fields = append(fields, "原下一跳 "+old.Target)
	}
	if old.Driver != l.Driver {
		fields = append(fields, "内核 "+old.Driver+" → "+l.Driver)
	}
	if old.Protocol != l.Protocol {
		fields = append(fields, "原协议 "+old.Protocol)
	}
	if !slices.Equal(old.Allow, l.Allow) {
		fields = append(fields, "来源 "+strings.Join(l.Allow, "、"))
	}
	if old.Meter != l.Meter {
		fields = append(fields, "计量设置调整")
	}
	if old.UpMbps != l.UpMbps || old.DownMbps != l.DownMbps {
		fields = append(fields, fmt.Sprintf("线路上/下行限速 %d/%d Mbps", l.UpMbps, l.DownMbps))
	}
	if old.NodeUpMbps != l.NodeUpMbps || old.NodeDownMbps != l.NodeDownMbps {
		fields = append(fields, fmt.Sprintf("节点上/下行限速 %d/%d Mbps", l.NodeUpMbps, l.NodeDownMbps))
	}
	if !reflect.DeepEqual(withoutCredentials(old).Tunnel, l.Tunnel) {
		fields = append(fields, "隧道设置调整")
	}
	return strings.Join(fields, "，")
}

// For an update each Node receives one complete snapshot, so a Node
// participating in a replacement obeys setup order. Retire-only Nodes are
// scheduled after affected upstreams have switched away from them.
func sequence(plan *spec.Plan, previous spec.Plan, added, removed map[string]string) error {
	deps := map[string]map[string]bool{}
	for _, node := range added {
		deps[node] = map[string]bool{}
	}
	active := maps.Clone(deps)
	for _, node := range removed {
		deps[node] = map[string]bool{}
	}
	for _, r := range plan.Routes {
		up := ""
		for _, id := range r.ListenerIDs {
			if here := added[id]; here != "" {
				if up != "" && up != here {
					deps[up][here] = true
				}
				up = here
			}
		}
	}
	for _, r := range previous.Routes {
		up := ""
		for _, id := range r.ListenerIDs {
			if here := removed[id]; here != "" {
				if up != "" && up != here && active[here] == nil {
					deps[here][up] = true
				}
				up = here
			}
		}
	}
	nodes := slices.Sorted(maps.Keys(deps))
	for len(deps) > 0 {
		last := len(deps)
		for _, node := range nodes {
			ready := deps[node] != nil
			for dependency := range deps[node] {
				if deps[dependency] != nil {
					ready = false
					break
				}
			}
			if ready {
				plan.Order = append(plan.Order, node)
				delete(deps, node)
			}
		}
		if len(deps) == last {
			return fmt.Errorf("节点 %s 需要相互等待，请分批调整相关线路", strings.Join(slices.Sorted(maps.Keys(deps)), "、"))
		}
	}
	return nil
}
