package planner

import (
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// No implicit failover. A policy is a separate type of path with an explicit,
// ordered inventory of authorized exits. Never reinterpret a fixed hop list
// as a set of alternatives, even if one member is unavailable.
func (inv *inventory) validatePolicy(t spec.Template) error {
	p := t.Policy
	if p == nil {
		return nil
	}
	if p.PublishPrivate && p.Strategy != "reverse" {
		return fmt.Errorf("内网发布需使用反向连接")
	}
	if p.Strategy == "reverse" && t.Driver != "gost" && t.Driver != "fxp-v2udp" {
		return fmt.Errorf("反向连接仅支持 GOST 和 FXP V2 UDP")
	}
	if t.Driver == "native" {
		options := p.NativeOptions()
		if !options.ValidOptions(p.Strategy) || p.ProbeSeconds != 0 && t.Protocol == "udp" {
			return fmt.Errorf("请核对内置多出口的重试、超时和回切选项。TCP 探测间隔应为 5–3600 秒，连续次数为 1–10")
		}
		if t.WireGuard != "" || t.Transport != nil && (t.Transport.TLSServerName != "" || t.Transport.WebSocketPath != "") {
			return fmt.Errorf("内置多出口不能叠加专网、TLS 或 WebSocket")
		}
		for _, path := range t.Paths {
			if len(path.Hops) > 0 || len(path.HopCandidates) > 0 {
				return fmt.Errorf("内置多出口要求前置直达各出口，请移除固定中转和备选中转")
			}
		}
	} else if p.ProbeSeconds != 0 || p.ProbeFailures != 0 || p.ProbeSuccesses != 0 || p.RetrySeconds != 0 || p.DialTimeoutMS != 0 || p.NoFailback {
		return fmt.Errorf("仅内置多出口可配置重试间隔、超时和回切")
	}
	if t.Driver != "native" && t.Driver != "gost" && !spec.FXPDriver(t.Driver) && t.StreamProfile == "" {
		return fmt.Errorf("正向多出口仅支持内置转发、GOST、FXP 和 Nginx Stream")
	}
	if p.ReversePort < 0 || p.ReversePort > 65535 || p.Strategy != "reverse" && (p.ReverseAddress != "" || p.ReversePort != 0) {
		return fmt.Errorf("回连地址和独立承载端口仅适用于反向隧道")
	}
	if p.ReverseAddress != "" {
		if _, err := host(p.ReverseAddress); err != nil || len(t.Paths) != 1 {
			return fmt.Errorf("仅单入口可指定回连地址，请使用 IP 或域名")
		}
	}
	switch p.Strategy {
	case "failover", "round_robin", "latency", "random", "ip_hash":
		if len(p.Exits) < 2 || len(p.Exits) > 8 {
			return fmt.Errorf("请选择 2 至 8 个出口")
		}
	case "reverse":
		if len(p.Exits) != 1 {
			return fmt.Errorf("反向隧道每条回连对应一个入口和一个出口，模板只能指定一个出口")
		}
	default:
		return fmt.Errorf("无效的出口策略")
	}
	for i, id := range p.Exits {
		pool := len(inv.pools[id]) > 0
		if pool && (t.Driver != "native" || p.Strategy == "reverse") {
			return fmt.Errorf("商家端口池仅支持内置正向多出口")
		}
		if !pool && inv.nodes[id] == nil || slices.Contains(p.Exits[:i], id) {
			return fmt.Errorf("出口 %s 不存在或重复", id)
		}
	}
	for _, path := range t.Paths {
		if path.Mapping != "" {
			return fmt.Errorf("出口策略不能与商家映射混用")
		}
		if p.Strategy == "reverse" && len(path.Hops) != 0 {
			return fmt.Errorf("反向隧道不能与固定中转混用")
		}
		if slices.Contains(p.Exits, path.Entry) {
			return fmt.Errorf("入口 %s 不能同时作为出口", path.Entry)
		}
		last := inv.nodes[path.Entry]
		if last == nil {
			return fmt.Errorf("入口 %s 不存在", path.Entry)
		}
		// path validates all fixed edges. The final edge is dialed by the
		// last fixed hop (or, in reverse mode, by the outbound connector).
		for _, hop := range path.Hops {
			if slices.Contains(p.Exits, hop) {
				return fmt.Errorf("出口 %s 不能与固定中转重复", hop)
			}
			last = inv.nodes[hop]
			if last == nil {
				return fmt.Errorf("中转节点 %s 不存在", hop)
			}
		}
		for _, id := range p.Exits {
			if len(inv.pools[id]) > 0 {
				continue
			}
			from, to := last, inv.nodes[id]
			if p.Strategy == "reverse" {
				from, to = to, from
			}
			if err := inv.checkSource(t, from, to, p.ReverseAddress); err != nil {
				return err
			}
		}
	}
	return nil
}

// Without a policy, the last managed hop is the sole exit. Earlier hops
// carry only the next Relay's TLS stream and never see a business target.
func (b *builder) expandRelay(t spec.Template, path spec.Path, l *spec.Listener, policy string) spec.Route {
	p := t.Policy
	entry := b.nodes[path.Entry]
	r := spec.Route{ServiceID: l.ServiceID, Entry: l.NodeID, Target: l.Target}
	if p != nil && p.Strategy == "reverse" {
		l.Strategy = p.Strategy
		exit := b.nodes[p.Exits[0]]
		// Keys cover both endpoints, fixed target and ACL. A change in any of
		// them invalidates the old reverse channel before it can be repurposed.
		prefixes := b.sourcePrefixes(exit, entry, p.ReverseAddress, t.WireGuard)
		scope := exit.source.String()
		if !exit.source.IsValid() {
			scope = "ix/" + ixLink(exit.Node, entry.Node, p.ReverseAddress).Key
		}
		carrierID := identity("reverse", policy, l.ID, entry.Bind, exit.ID, l.Target, scope)
		backID := identity("reverse-exit", carrierID)
		if _, ok := b.wg[t.WireGuard]; ok {
			b.upstream[carrierID] = []string{exit.ID}
		}
		b.listeners[carrierID] = &spec.Listener{
			WireGuard: t.WireGuard, ID: carrierID, NodeID: entry.ID, Role: "transit", Driver: "gost", Strategy: "reverse-accept",
			Bind: entry.Bind, Protocol: "tcp", NodeUpMbps: entry.UpMbps, NodeDownMbps: entry.DownMbps,
			Allow:  slices.Clone(prefixes),
			Tunnel: &spec.Tunnel{RelayID: carrierID, Protocol: t.Protocol, Targets: []string{l.Target}},
		}
		b.requests = append(b.requests, request{nodes: []*node{entry}, ids: []string{carrierID}, proto: "tcp",
			fixed: p.ReversePort, description: "反向隧道承载 " + entry.ID, preferred: b.prior[carrierID].Port})
		// A connector has no listening socket and cannot consume an exit port.
		b.listeners[backID] = &spec.Listener{
			WireGuard: t.WireGuard, ID: backID, NodeID: exit.ID, Role: "transit", Driver: "gost", Strategy: "reverse-exit",
			Bind: exit.Bind, Protocol: t.Protocol, Target: l.Target, Meter: t.TransitMeter,
			NodeUpMbps: exit.UpMbps, NodeDownMbps: exit.DownMbps,
			Tunnel: &spec.Tunnel{RelayID: carrierID, Protocol: t.Protocol, Targets: []string{l.Target}},
		}
		l.Tunnel = &spec.Tunnel{RelayID: carrierID, Protocol: t.Protocol, Endpoint: p.ReverseAddress}
		if t.Driver == "fxp-v2udp" {
			// An outbound authenticated carrier transports only this link's
			// FXP datagrams. The remote Node opens no business listener.
			back := b.listeners[backID]
			l.Tunnel.Protocol = "udp"
			b.listeners[carrierID].Tunnel.Protocol = "udp"
			back.Tunnel.Protocol, back.Protocol, back.Driver = "udp", "udp", t.Driver
			l.FXP = &spec.FXPLink{LinkID: backID, Protocol: t.Protocol}
			back.FXP = &spec.FXPLink{LinkID: backID, Protocol: t.Protocol}
		}
		if p.ReverseAddress != "" && t.WireGuard != "" {
			b.listeners[carrierID].Bind = p.ReverseAddress
		}
		r.ListenerIDs = []string{l.ID, backID}
		r.Exits = []spec.ExitBranch{{NodeID: exit.ID, ListenerID: backID}}
		return r
	}
	hops := path.Hops
	var exits []string
	if p == nil {
		exits = hops[len(hops)-1:]
		hops = hops[:len(hops)-1]
		if len(hops) > 0 {
			l.Strategy = "chain-fixed"
		}
	} else {
		exits = p.Exits
		l.Strategy = p.Strategy
		if len(hops) > 0 {
			l.Strategy = "chain-" + p.Strategy
		}
	}
	variants := relayVariants(path)
	if len(variants) > 1 {
		// A Node which ignores relay_paths must reject the strategy.
		l.Strategy = "chain-backup-" + strings.TrimPrefix(l.Strategy, "chain-")
	}
	ids := make([][]string, len(variants))
	for i := range variants {
		ids[i] = make([]string, len(hops)+2)
		ids[i][0] = l.ID
	}
	upstream := func(nodes []string, depth int) *node {
		if depth == 0 {
			return entry
		}
		return b.nodes[nodes[depth-1]]
	}
	for j, id := range exits {
		var relayID string
		for k, nodes := range variants {
			relayID = b.transit(t, policy, b.nodes[id], upstream(nodes, len(hops)), l.Target, "")
			if j == 0 {
				ids[k][len(hops)+1] = relayID
			}
		}
		if l.Targets != nil {
			if l.Targets.KeepSessions {
				b.listeners[relayID].DrainService = l.ServiceID
			}
			tunnel := b.listeners[relayID].Tunnel
			tunnel.Targets = append(tunnel.Targets, l.Targets.Addresses[1:]...)
		}
		if p != nil {
			r.Exits = append(r.Exits, spec.ExitBranch{NodeID: id, ListenerID: relayID})
		}
	}
	// Share a relay only among paths with the same authorized downstream
	// set. Sorting the scope keeps its port stable when priorities change.
	t.Protocol = "tcp"
	exits = slices.Clone(exits)
	slices.Sort(exits)
	scope := identity("chain-exits", policy, strings.Join(exits, ","))
	for i := len(hops) - 1; i >= 0; i-- {
		layer := make([]string, len(variants))
		for k, nodes := range variants {
			id := b.transit(t, scope, b.nodes[nodes[i]], upstream(nodes, i), "", "")
			b.listeners[id].RelayHop = true
			ids[k][i+1], layer[k] = id, id
		}
		slices.Sort(layer)
		scope = identity("chain-hop", policy, strings.Join(slices.Compact(layer), ","))
	}
	r.ListenerIDs = ids[0]
	for _, pathIDs := range ids[1:] {
		r.RelayPaths = append(r.RelayPaths, spec.RelayBranch{ListenerIDs: pathIDs, Exits: slices.Clone(r.Exits)})
	}
	return r
}

// Keep these ports distinct from fixed paths: the IX consumes authenticated
// UDP checks itself. Entries may share an IX port for the same target and ACL.
func (b *builder) expandNative(t spec.Template, p spec.Path, l *spec.Listener, policy string) spec.Route {
	r := spec.Route{Entry: p.Entry, ServiceID: l.ServiceID, Target: l.Target}
	l.Strategy = t.Policy.Strategy
	options := t.Policy.NativeOptions()
	l.Native = &options
	scope := identity("native-exits", policy, fmt.Sprint(t.Policy.ProbeSeconds, t.Policy.ProbeFailures, t.Policy.ProbeSuccesses))
	for _, id := range t.Policy.Exits {
		if m, ok := b.portsByExit[[2]string{l.ServiceID, id}]; ok {
			if len(r.ListenerIDs) == 0 {
				r.ListenerIDs = []string{l.ID}
				r.Via = []string{m.Endpoint}
			}
			r.Exits = append(r.Exits, spec.ExitBranch{NodeID: id, ListenerID: identity("vendor", id, m.ID), Mapping: m.ID, Endpoint: m.Endpoint, ExpiresAt: m.ExpiresAt})
			continue
		}
		next := b.transit(t, scope, b.nodes[id], b.nodes[p.Entry], r.Target, "")
		b.listeners[next].Native = &spec.NativeRoute{ProbeSeconds: options.ProbeSeconds, ProbeFailures: options.ProbeFailures, ProbeSuccesses: options.ProbeSuccesses}
		if len(r.ListenerIDs) == 0 {
			r.ListenerIDs = []string{l.ID, next}
		}
		r.Exits = append(r.Exits, spec.ExitBranch{NodeID: id, ListenerID: next})
	}
	// No direct business address is ever supplied to the front.
	l.Target = ""
	return r
}

func (b *builder) resolvePolicies() error {
	for i := range b.routes {
		r := &b.routes[i]
		l := b.listeners[r.ListenerIDs[0]]
		if l.Native != nil {
			seen := map[string]bool{}
			for j := range r.Exits {
				br := &r.Exits[j]
				if br.Mapping == "" {
					br.Endpoint = b.dialEndpoint(r.Entry, br.ListenerID)
				}
				if seen[br.Endpoint] {
					return fmt.Errorf("入口 %s 的多个内置出口使用同一连接地址 %s", r.Entry, br.Endpoint)
				}
				seen[br.Endpoint] = true
			}
			l.Native.Branches = slices.Clone(r.Exits)
			continue
		}
		if l.Stream != nil {
			if err := b.resolveStream(r, l); err != nil {
				return err
			}
			continue
		}
		if spec.FXPDriver(l.Driver) && !l.ReverseFXP() && len(r.Exits) > 0 {
			if err := b.resolveFXP(r, l); err != nil {
				return err
			}
			continue
		}
		if l.Driver != "gost" && !l.ReverseFXP() || len(r.ListenerIDs) < 2 {
			continue
		}
		if l.Strategy == "reverse" {
			branch := &r.Exits[0]
			branch.Endpoint = b.dialEndpoint(branch.NodeID, l.Tunnel.RelayID)
			if l.Tunnel.Endpoint != "" {
				name, err := host(l.Tunnel.Endpoint)
				if err != nil {
					return err
				}
				_, port, _ := net.SplitHostPort(branch.Endpoint)
				branch.Endpoint = net.JoinHostPort(name, port)
			}
			l.Tunnel.Endpoint = branch.Endpoint
			if l.ReverseFXP() {
				l.FXP.Endpoint = branch.Endpoint
			}
			b.listeners[branch.ListenerID].Tunnel.Endpoint = branch.Endpoint
			continue
		}
		// A shared prefix can reach any member of the following layer.
		// Resolve addresses per upstream, rejecting aliases between siblings.
		seen := make(map[[2]string]string)
		primary, err := b.resolveRelay(l, r.ListenerIDs, r.Exits, seen)
		if err != nil {
			return err
		}
		l.RelayChain, l.Tunnel = primary.RelayChain, &primary.Exits[0]
		if len(primary.Exits) > 1 {
			l.Alternatives = primary.Exits[1:]
		}
		for _, branch := range r.RelayPaths {
			backup, err := b.resolveRelay(l, branch.ListenerIDs, branch.Exits, seen)
			if err != nil {
				return err
			}
			l.RelayPaths = append(l.RelayPaths, backup)
		}
	}
	return nil
}

func (b *builder) resolveRelay(entry *spec.Listener, ids []string, exits []spec.ExitBranch, seen map[[2]string]string) (spec.RelayPath, error) {
	var path spec.RelayPath
	prev := entry
	edge := func(id, protocol string) (spec.Tunnel, error) {
		addr := b.dialEndpoint(prev.NodeID, id)
		key := [2]string{prev.NodeID, addr}
		if other := seen[key]; other != "" && other != id {
			return spec.Tunnel{}, fmt.Errorf("入口 %s 的多个中转或出口使用同一连接地址 %s", entry.NodeID, addr)
		}
		seen[key] = id
		if prev.RelayHop {
			prev.Tunnel.Targets = append(prev.Tunnel.Targets, addr)
		}
		return spec.Tunnel{RelayID: id, Endpoint: addr, Protocol: protocol, Carrier: b.listeners[id].Tunnel.Carrier}, nil
	}
	for _, id := range ids[1 : len(ids)-1] {
		hop, err := edge(id, "tcp")
		if err != nil {
			return path, err
		}
		path.RelayChain = append(path.RelayChain, hop)
		prev = b.listeners[id]
	}
	if len(exits) == 0 {
		exits = []spec.ExitBranch{{ListenerID: ids[len(ids)-1]}}
	}
	for j := range exits {
		tunnel, err := edge(exits[j].ListenerID, entry.Protocol)
		if err != nil {
			return path, err
		}
		exits[j].Endpoint = tunnel.Endpoint
		path.Exits = append(path.Exits, tunnel)
	}
	return path, nil
}

// Keep client endpoints unique in the external API. Expand to independent
// dependency and cycle-check paths only for internal graph operations.
func branchRoutes(routes []spec.Route) []spec.Route {
	var out []spec.Route
	add := func(r spec.Route) {
		r.RelayPaths = nil
		if slices.ContainsFunc(r.Exits, func(br spec.ExitBranch) bool { return br.Mapping != "" }) {
			for _, br := range r.Exits {
				clone := r
				clone.ListenerIDs = []string{r.ListenerIDs[0]}
				if br.Mapping == "" {
					clone.ListenerIDs = append(clone.ListenerIDs, br.ListenerID)
				}
				clone.Via = []string{br.Endpoint}
				out = append(out, clone)
			}
			return
		}
		out = append(out, r)
		if len(r.Exits) < 2 || len(r.ListenerIDs) < 2 || len(r.Via) == 0 {
			return
		}
		for _, br := range r.Exits[1:] {
			clone := r
			if len(br.ListenerIDs) > 1 && len(br.Via) == len(br.ListenerIDs)-1 {
				clone.ListenerIDs = br.ListenerIDs
				clone.Via = br.Via
				out = append(out, clone)
				continue
			}
			clone.ListenerIDs = slices.Clone(r.ListenerIDs)
			clone.ListenerIDs[len(clone.ListenerIDs)-1] = br.ListenerID
			clone.Via = slices.Clone(r.Via)
			clone.Via[len(clone.Via)-1] = br.Endpoint
			out = append(out, clone)
		}
	}
	for _, r := range routes {
		add(r)
		for _, branch := range r.RelayPaths {
			r.ListenerIDs, r.Via, r.Exits = branch.ListenerIDs, branch.Via, branch.Exits
			add(r)
		}
	}
	return out
}
