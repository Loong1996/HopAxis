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
	if l.Native != nil {
		x := *l.Native
		x.Checks = nil
		l.Native = &x
	}
	if l.Stream != nil {
		x := *l.Stream
		x.Material = nil
		l.Stream = &x
	}
	l.FXPAlternates = slices.Clone(l.FXPAlternates)
	for i := range l.FXPAlternates {
		l.FXPAlternates[i].Key = ""
	}
	if l.FXP != nil {
		v := *l.FXP
		v.Key = ""
		l.FXP = &v
	}
	public := func(t spec.Tunnel) spec.Tunnel {
		return spec.Tunnel{Protocol: t.Protocol, RelayID: t.RelayID, Endpoint: t.Endpoint, Targets: t.Targets, Carrier: t.Carrier}
	}
	if t := l.Tunnel; t != nil {
		clean := public(*t)
		l.Tunnel = &clean
	}
	clean := func(tunnels []spec.Tunnel) []spec.Tunnel {
		tunnels = slices.Clone(tunnels)
		for i, t := range tunnels {
			tunnels[i] = public(t)
		}
		return tunnels
	}
	l.Alternatives = clean(l.Alternatives)
	l.RelayChain = clean(l.RelayChain)
	l.RelayPaths = slices.Clone(l.RelayPaths)
	for i, path := range l.RelayPaths {
		l.RelayPaths[i] = spec.RelayPath{RelayChain: clean(path.RelayChain), Exits: clean(path.Exits)}
	}
	return l
}

func label(l spec.Listener) string {
	if l.Strategy == "reverse-exit" {
		return fmt.Sprintf("%s · 反向回连 %s → %s", l.NodeID, l.Tunnel.Endpoint, l.Target)
	}
	role := "中转"
	if l.Role == "entry" {
		role = "入口 " + l.ServiceID
	}
	next := l.Target
	if l.Native != nil && l.Role == "entry" {
		var endpoints []string
		for _, b := range l.Native.Branches {
			endpoints = append(endpoints, b.Endpoint)
		}
		next = "Native " + l.Strategy + " [" + strings.Join(endpoints, "、") + "]"
	}
	if l.Stream != nil {
		next = "Nginx Stream · " + l.Stream.Ref + " → " + next
	}
	if l.FXP != nil && l.FXP.Endpoint != "" {
		next = l.FXP.Endpoint + " → " + l.Target
	}
	if l.FXP != nil && l.FXP.Routed && l.Role == "entry" {
		next = fmt.Sprintf("%s · %d 个授权分支 · %s", strings.ToUpper(l.Driver), len(l.FXPAlternates)+1, next)
	}
	if l.Driver == "fxp-v3" && l.FXP != nil {
		next = fxpV3Label(l.FXP) + " · " + next
		if l.FXP.V3Options != nil {
			next += " · 自定义连接参数"
		}
	}
	if t := l.Tunnel; t != nil {
		if t.Endpoint != "" {
			next = t.Endpoint + " → " + l.Target
			if len(l.Alternatives) > 0 {
				endpoints := []string{t.Endpoint}
				for _, alt := range l.Alternatives {
					endpoints = append(endpoints, alt.Endpoint)
				}
				mode := strings.TrimPrefix(strings.TrimPrefix(l.Strategy, "chain-"), "backup-")
				next = mode + " [" + strings.Join(endpoints, "、") + "] → " + l.Target
			}
			for i := len(l.RelayChain) - 1; i >= 0; i-- {
				next = l.RelayChain[i].Endpoint + " → " + next
			}
			if len(l.RelayPaths) > 0 {
				next += fmt.Sprintf("（另有 %d 条备用中转路径）", len(l.RelayPaths))
			}
			if l.Strategy == "reverse" {
				next = "反向隧道 " + next
			}
		} else {
			next = fmt.Sprintf("共享隧道（%d 个目标）", len(t.Targets))
			if l.DrainService != "" {
				next = fmt.Sprintf("保留已有连接的专用出口（%d 个目标）", len(t.Targets))
			} else if t.WireGuardCarrier() {
				next = fmt.Sprintf("WireGuard 专用出口（%d 个目标）", len(t.Targets))
			} else if l.Strategy == "reverse-accept" {
				next = "反向隧道承载口"
			} else if l.RelayHop {
				next = "固定中转 → " + strings.Join(t.Targets, "、")
			}
		}
		if t.Carrier != "" {
			next = "GOST " + t.Carrier + " · " + next
		}
	}
	return fmt.Sprintf("%s · %s · %s/%s → %s", l.NodeID, role, net.JoinHostPort(l.Bind, strconv.Itoa(l.Port)), l.Protocol, next)
}

func references(routes []spec.Route) map[string][]string {
	refs := map[string][]string{}
	for _, r := range routes {
		ref := r.ServiceID + "/" + r.Entry
		// Shared prefixes, exits and repeated references on standby paths
		// count once for the same public service and entry.
		add := func(id string) {
			list := refs[id]
			if len(list) == 0 || list[len(list)-1] != ref {
				refs[id] = append(list, ref)
			}
		}
		path := func(ids []string, exits []spec.ExitBranch) {
			for i, id := range ids {
				if i > 0 {
					add(id)
				}
			}
			for _, exit := range exits {
				add(exit.ListenerID)
				for i, id := range exit.ListenerIDs {
					if i != 0 {
						add(id)
					}
				}
			}
		}
		path(r.ListenerIDs, r.Exits)
		for _, branch := range r.RelayPaths {
			path(branch.ListenerIDs, branch.Exits)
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
	if !reflect.DeepEqual(withoutCredentials(old).Stream, l.Stream) {
		fields = append(fields, "Nginx Stream 授权、证书版本或出口调整")
	}
	if old.Driver == "fxp-v3" && l.Driver == old.Driver && old.FXP != nil && l.FXP != nil && old.FXP.V3Transport != l.FXP.V3Transport {
		fields = append(fields, "FXP 连接类型调整 "+fxpV3Label(old.FXP)+" → "+fxpV3Label(l.FXP))
	} else if !reflect.DeepEqual(withoutCredentials(old).FXP, l.FXP) || !reflect.DeepEqual(withoutCredentials(old).FXPAlternates, l.FXPAlternates) {
		fields = append(fields, "FXP 承载地址调整")
	}
	if old.TargetFamily != l.TargetFamily || old.ListenFamily != l.ListenFamily {
		fields = append(fields, "监听与回源地址族变更")
	}
	if l.Targets.Timed() && !reflect.DeepEqual(old.Targets, l.Targets) {
		if l.Targets.ProbeSeconds > 0 {
			fields = append(fields, fmt.Sprintf("每 %d 秒对 %d 个落地尝试 TCP 连接", l.Targets.ProbeSeconds, len(l.Targets.Addresses)))
		}
		if l.Targets.KeepSessions {
			fields = append(fields, "单独换目标时保留已有 TCP 会话")
		}
	}
	old = withoutCredentials(old)
	if old.ExternalProfile != l.ExternalProfile {
		fields = append(fields, "本机传输配置调整")
	}
	if old.WireGuard != l.WireGuard {
		fields = append(fields, "WireGuard 配置调整")
	}
	if old.Tunnel != nil && l.Tunnel != nil && old.Tunnel.Carrier != l.Tunnel.Carrier {
		fields = append(fields, "GOST 承载类型调整")
	}
	if old.Strategy != l.Strategy || !reflect.DeepEqual(old.Native, l.Native) || !reflect.DeepEqual(old.Alternatives, l.Alternatives) {
		fields = append(fields, "出口策略调整")
	}
	if old.RelayHop != l.RelayHop || !reflect.DeepEqual(old.RelayChain, l.RelayChain) {
		fields = append(fields, "固定中转调整")
	}
	if !reflect.DeepEqual(old.RelayPaths, l.RelayPaths) {
		fields = append(fields, "备用中转路径调整")
	}
	if !reflect.DeepEqual(old.Transport, l.Transport) {
		fields = append(fields, "传输选项调整")
	}
	if old.RestartToken != l.RestartToken {
		fields = append(fields, "重新启动入口")
	}
	if !reflect.DeepEqual(old.Limits, l.Limits) || !reflect.DeepEqual(old.NodeLimits, l.NodeLimits) {
		fields = append(fields, "限额策略调整")
	}
	if old.Bind != l.Bind || old.Port != l.Port {
		fields = append(fields, "原监听 "+net.JoinHostPort(old.Bind, strconv.Itoa(old.Port)))
	}
	if old.Target != "" && old.Target != l.Target {
		fields = append(fields, "原下一跳 "+old.Target)
	}
	if old.Driver != l.Driver {
		fields = append(fields, "内核 "+old.Driver+" → "+l.Driver)
	}
	if old.Protocol != l.Protocol {
		fields = append(fields, "原协议 "+old.Protocol)
	}
	if !reflect.DeepEqual(old.SelfTargets, l.SelfTargets) {
		if l.SelfTargets != nil && l.SelfTargets.AccessGroup != "" {
			fields = append(fields, "自助落地访问规则组 "+l.SelfTargets.AccessGroup)
		} else {
			fields = append(fields, "自助落地授权调整")
		}
	}
	if l.AccessGroup != "" && (old.AccessGroup != l.AccessGroup || l.AccessRevision != old.AccessRevision) {
		fields = append(fields, "入口访问规则组 "+l.AccessGroup)
	} else if !slices.Equal(old.Allow, l.Allow) {
		fields = append(fields, "来源 "+strings.Join(l.Allow, "、"))
	}
	if !reflect.DeepEqual(old.Targets, l.Targets) {
		fields = append(fields, "落地目标组或调度策略调整")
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
	if !reflect.DeepEqual(old.Tunnel, l.Tunnel) {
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
	for _, r := range branchRoutes(plan.Routes) {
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
	for _, r := range branchRoutes(previous.Routes) {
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
