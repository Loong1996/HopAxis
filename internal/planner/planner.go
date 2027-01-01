// Package planner turns a HopAxis catalog into deterministic, per-Node
// forwarding instructions. Planning makes no network calls, takes no leases
// outside this operation, and never edits the supplied catalog or prior plan.
package planner

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type builder struct {
	portsByExit map[[2]string]spec.Mapping
	wg          spec.ManagedWGRoutes
	upstream    map[string][]string
	*inventory
	prior     map[string]spec.Listener
	listeners map[string]*spec.Listener
	requests  []request
	routes    []spec.Route
	next      map[string]string // listener ID -> managed downstream ID
}

// Build validates the entire proposed configuration, expands each enabled
// service along its fixed paths and returns a complete desired snapshot.
// On any error it returns a zero Plan, never a partial set of listeners.
// The caller must compare the preview revision and reserve it atomically
// before scheduling work. Prior port preferences are not authorization.
func Build(c spec.Catalog, previous spec.Plan) (spec.Plan, error) {
	var zero spec.Plan
	c, err := ResolveCatalog(c)
	if err != nil {
		return zero, err
	}
	inv, err := inspect(c, previous.IXSources)
	if err != nil {
		return zero, err
	}
	holds, err := inv.holdRequests(previous.EntryHolds)
	if err != nil {
		return zero, err
	}
	selfHolds, err := inv.selfHoldRequests(previous.SelfHolds)
	if err != nil {
		return zero, err
	}
	holds = append(holds, selfHolds...)
	b := builder{
		wg: previous.ManagedWG, upstream: map[string][]string{},
		inventory: inv, prior: make(map[string]spec.Listener), listeners: make(map[string]*spec.Listener),
		routes: []spec.Route{}, next: make(map[string]string), requests: holds,
	}
	for _, l := range previous.Listeners {
		if _, exists := b.prior[l.ID]; exists {
			return zero, fmt.Errorf("已有配置包含重复的监听 ID %s", l.ID)
		}
		b.prior[l.ID] = l
	}
	if err := b.reserveVendors(previous); err != nil {
		return zero, err
	}
	aclCount, hopCount := 0, 0
	for _, s := range inv.services {
		if s.Disabled {
			continue
		}
		t, err := selfTemplate(inv.templates[s.TemplateID], s)
		if err != nil {
			return zero, err
		}
		if len(b.routes)+len(t.Paths) > 32768 {
			return zero, fmt.Errorf("展开后超过 32768 条入口路径，请缩小入口组或减少线路")
		}
		// Compact templates can otherwise multiply into hundreds of MiB
		// of fully expanded ACLs or listener references in a single request.
		aclCount += len(t.Allow) * len(t.Paths)
		for _, p := range t.Paths {
			// Every relay variant, exit and target participates in loop
			// checks. Account for the whole graph before expanding it.
			edges := len(p.Hops)
			if t.Policy != nil {
				edges = (edges + 1) * len(t.Policy.Exits)
			}
			if s.Targets != nil {
				edges *= len(s.Targets.Addresses)
			}
			hopCount += edges * relayPathCount(p)
		}
		if aclCount > 262144 || hopCount > 65536 {
			return zero, fmt.Errorf("展开后的访问策略或中转数量超限，请减少来源或路径数量")
		}
		if err := b.expand(s, t); err != nil {
			return zero, err
		}
	}
	if err := b.authorizeWG(); err != nil {
		return zero, err
	}
	if err := b.allocate(); err != nil {
		return zero, err
	}
	if err := b.resolvePolicies(); err != nil {
		return zero, err
	}
	plan := b.resolve()
	plan.EntryHolds = previous.EntryHolds
	plan.MeterPools = previous.MeterPools
	plan.SelfHolds = previous.SelfHolds
	plan.ManagedWG = previous.ManagedWG
	plan.IXSources = previous.IXSources
	if err := applyLimits(c, &plan); err != nil {
		return zero, err
	}
	if err := applyTransport(c, &plan); err != nil {
		return zero, err
	}
	if err := applySelfDestinations(c, &plan); err != nil {
		return zero, err
	}
	if err := b.bindStageEdges(c, &plan); err != nil {
		return zero, err
	}
	graph := plan
	graph.Routes = b.targetRoutes(branchRoutes(plan.Routes))
	if err := b.checkLoops(graph); err != nil {
		return zero, err
	}
	if err := b.compare(&plan, previous); err != nil {
		return zero, err
	}
	return plan, nil
}

// IDs exclude display text, rate settings and runtime credentials. A changed
// ACL can split one shared transit without changing any unrelated entries.
// Validated components cannot contain NUL, so the encoding is unambiguous.
func identity(parts ...string) string {
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(digest[:12])
}

func (b *builder) expand(s spec.Service, t spec.Template) error {
	entry := request{proto: t.Protocol, description: "线路 " + s.ID, fixed: s.Port}
	scope := strings.Join(t.Allow, ",")
	if t.AccessGroup != "" {
		// A rule update only changes admission on entries. Keep authorized
		// adjacent IX peers and ports stable for the same logical group.
		scope = "access/" + t.AccessGroup
	}
	policy := identity(s.Owner, t.Driver, t.Protocol, scope, fmt.Sprint(t.TransitMeter))
	policy = selfServiceScope(policy, s)
	if t.Driver == "gost" && s.Targets != nil && s.Targets.KeepSessions {
		// Never carry a drained connection across owners or services. Opting
		// in allocates a separate relay even on an otherwise shared exit.
		policy = identity(policy, "retain", s.ID)
	}
	if t.WireGuard != "" {
		policy = identity(policy, "wireguard", t.WireGuard)
	}
	if t.FXPV3Options != nil {
		policy = identity(policy, "fxp-options", t.FXPV3Options.Scope())
	}
	if t.FXPV3Transport != "" {
		// Keep distinct V3 outer connections on separate exits and keys.
		policy = identity(policy, "fxp-v3", t.FXPV3Transport)
	}
	if t.Carrier != "" {
		// Different wire formats must never share a listening port,
		// credentials or an aggregate destination grant.
		policy = identity(policy, "carrier", t.Carrier)
	}
	for _, p := range t.Paths {
		dest := s.Target
		if p.Mapping != "" {
			m := b.vendors[p.Mapping]
			if !m.Confirmed {
				return fmt.Errorf("线路 %s · 商家映射 %s 尚未确认", s.ID, m.ID)
			}
			if m.Target != s.Target {
				return fmt.Errorf("线路 %s 落地 %s 与商家映射 %s 的固定落地 %s 不一致", s.ID, s.Target, m.ID, m.Target)
			}
			dest = m.Endpoint
		}
		n := b.nodes[p.Entry]
		bind, err := entryBinding(n, s.ListenFamily)
		if err != nil {
			return err
		}
		id := identity("entry", s.Owner, s.ID, n.ID)
		l := &spec.Listener{
			ExternalProfile: t.ExternalProfile, Targets: s.Targets, WireGuard: t.WireGuard, RestartToken: s.RestartToken, ID: id, Role: "entry", ServiceID: s.ID, NodeID: n.ID, Bind: bind, ListenFamily: s.ListenFamily, TargetFamily: s.TargetFamily,
			Driver: t.Driver, Protocol: t.Protocol, Allow: slices.Clone(t.Allow), Meter: t.Meter, Target: dest,
			AccessGroup: t.AccessGroup, AccessRevision: b.accessRevisions[t.AccessGroup],
			UpMbps: s.UpMbps, DownMbps: s.DownMbps, NodeUpMbps: n.UpMbps, NodeDownMbps: n.DownMbps,
		}
		entry.nodes = append(entry.nodes, n)
		entry.ids = append(entry.ids, id)
		if prior, ok := b.prior[id]; ok {
			entry.preferred = prior.Port
		}
		b.listeners[id] = l
		if t.Driver == "native" && t.Policy != nil {
			b.routes = append(b.routes, b.expandNative(t, p, l, policy))
			continue
		}
		if t.StreamProfile != "" {
			b.routes = append(b.routes, b.expandStream(t, p, l, policy))
			continue
		}
		if t.Driver == "fxp-v2udp" && t.Policy != nil && t.Policy.Strategy == "reverse" {
			b.routes = append(b.routes, b.expandRelay(t, p, l, policy))
			continue
		}
		if spec.FXPDriver(t.Driver) && (t.Policy != nil || len(p.Hops) > 1) {
			b.routes = append(b.routes, b.expandFXP(t, p, l, policy))
			continue
		}
		if t.Driver == "gost" && (t.Policy != nil || len(p.Hops) > 0) {
			scope := policy
			if spec.GOSTWireGuardCarrier(t.Carrier) {
				// The WireGuard peer replaces per-listener Relay credentials.
				// Never aggregate grants across services or source Nodes.
				scope = identity(policy, "wireguard-peer", id)
			}
			route := b.expandRelay(t, p, l, scope)
			if p.Mapping != "" {
				route.Target = s.Target
				route.Via = []string{dest}
			}
			b.routes = append(b.routes, route)
			continue
		}

		// Walk backwards from the destination. Intermediate identities use
		// the downstream logical ID before the allocator chooses any ports.
		chain := append([]string{p.Entry}, p.Hops...)
		ids := make([]string, len(chain))
		ids[0] = id
		downstream := ""
		for i := len(chain) - 1; i > 0; i-- {
			downstream = b.transit(t, policy, b.nodes[chain[i]], b.nodes[chain[i-1]], dest, downstream)
			ids[i] = downstream
		}
		if downstream != "" {
			b.next[id] = downstream
			if spec.FXPDriver(t.Driver) {
				l.FXP = &spec.FXPLink{LinkID: downstream, Protocol: t.Protocol, V3Transport: t.FXPV3Transport, V3Options: t.FXPV3Options.Clone()}
			}
		}
		route := spec.Route{ServiceID: s.ID, Entry: p.Entry, Target: s.Target, ListenerIDs: ids, Via: []string{}}
		if p.Mapping != "" {
			route.Via = append(route.Via, dest)
		}
		b.routes = append(b.routes, route)
	}
	b.requests = append(b.requests, entry)
	return nil
}

func (b *builder) transit(t spec.Template, policy string, n, prev *node, dest, downstream string) string {
	key := dest
	if downstream != "" {
		key = downstream
	}
	if t.Driver == "gost" {
		// The authenticated exit checks the aggregate destination allowlist.
		// Its TCP socket carries only one authorized business protocol set.
		key = "relay"
	}
	id := identity("transit", policy, n.ID, n.Bind, key)
	l := b.listeners[id]
	if l == nil {
		l = &spec.Listener{
			WireGuard: t.WireGuard, ID: id, Role: "transit", NodeID: n.ID, Bind: n.Bind, Target: dest,
			Driver: t.Driver, Protocol: t.Protocol, Meter: t.TransitMeter,
			NodeUpMbps: n.UpMbps, NodeDownMbps: n.DownMbps,
		}
		if t.Driver == "gost" {
			l.Target = ""
			l.Protocol = "tcp"
			l.Tunnel = &spec.Tunnel{Protocol: t.Protocol, RelayID: id, Carrier: t.Carrier}
		}
		if spec.FXPDriver(t.Driver) {
			l.FXP = &spec.FXPLink{LinkID: id, Protocol: t.Protocol, V3Transport: t.FXPV3Transport, V3Options: t.FXPV3Options.Clone()}
			if t.Driver == "fxp-v2udp" {
				l.Protocol = "udp"
			}
		}
		b.listeners[id] = l
		if downstream != "" {
			b.next[id] = downstream
		}
		b.requests = append(b.requests, request{
			nodes: []*node{n}, ids: []string{id}, proto: l.Protocol, description: "中转 " + n.ID,
			preferred: b.prior[id].Port,
		})
	}
	l.Allow = append(l.Allow, b.wgSources(l, prev)...)
	if l.Tunnel != nil && dest != "" {
		l.Tunnel.Targets = append(l.Tunnel.Targets, dest)
	}
	return id
}

func (b *builder) endpoint(id string) string {
	l := b.listeners[id]
	return b.nodes[l.NodeID].endpoint(l.Port)
}

func (b *builder) dialEndpoint(source, id string) string {
	l := b.listeners[id]
	n := b.nodes[l.NodeID]
	if l.WGVersion != 0 && l.Role == "transit" {
		return net.JoinHostPort(l.Bind, strconv.Itoa(l.Port))
	}
	if addr := n.ReachableFrom[source]; addr != "" {
		return net.JoinHostPort(addr, strconv.Itoa(n.external(l.Port)))
	}
	return b.endpoint(id)
}

func (b *builder) resolve() spec.Plan {
	out := spec.Plan{
		Routes: b.routes, Listeners: make([]spec.Listener, 0, len(b.listeners)),
		Changes: []string{}, Order: []string{},
	}
	for id, l := range b.listeners {
		if next := b.next[id]; next != "" {
			if l.FXP != nil {
				l.FXP.Endpoint = b.dialEndpoint(l.NodeID, next)
			} else if l.Tunnel != nil {
				l.Tunnel.Endpoint = b.dialEndpoint(l.NodeID, next)
			} else {
				l.Target = b.dialEndpoint(l.NodeID, next)
			}
		}
		if l.Role == "transit" {
			slices.Sort(l.Allow)
			l.Allow = slices.Compact(l.Allow)
			if l.Tunnel != nil {
				slices.Sort(l.Tunnel.Targets)
				l.Tunnel.Targets = slices.Compact(l.Tunnel.Targets)
			}
		}
		out.Listeners = append(out.Listeners, *l)
	}
	slices.SortFunc(out.Listeners, func(a, b spec.Listener) int {
		if a.NodeID != b.NodeID {
			return strings.Compare(a.NodeID, b.NodeID)
		}
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.ID, b.ID)
	})
	for i := range out.Routes {
		r := &out.Routes[i]
		r.Port = b.listeners[r.ListenerIDs[0]].Port
		r.Endpoint = b.endpoint(r.ListenerIDs[0])
		if b.listeners[r.ListenerIDs[0]].Strategy == "reverse" {
			r.Via = []string{r.Exits[0].Endpoint}
			continue
		}
		for i := range r.RelayPaths {
			branch := &r.RelayPaths[i]
			branch.Via = b.routeVia(branch.ListenerIDs, r.Via)
		}
		r.Via = b.routeVia(r.ListenerIDs, r.Via)
	}
	return out
}

func (b *builder) routeVia(ids, suffix []string) []string {
	via := make([]string, 0, len(ids)-1+len(suffix))
	for i, id := range ids[1:] {
		via = append(via, b.dialEndpoint(b.listeners[ids[i]].NodeID, id))
	}
	return append(via, suffix...)
}
