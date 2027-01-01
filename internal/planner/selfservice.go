package planner

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A user may narrow a dual-protocol template but never edits the shared
// object. PROXY receive and its trusted source list always come from it.
func selfTemplate(t spec.Template, s spec.Service) (spec.Template, error) {
	r := s.Self
	if r == nil {
		return t, nil
	}
	if !strings.HasPrefix(s.Owner, "selfservice-") || !strings.HasPrefix(s.ID, "ss-") || r.Source == "" ||
		len(r.Stops) > 0 && !s.Disabled {
		return t, errors.New("自助规则归属或停用状态不一致")
	}
	if r.IX {
		if r.Mode != "custom" || r.Proxy != "" && r.Proxy != "inherit" {
			return t, errors.New("纯 IX 仅允许直连自定义落地")
		}
		var err error
		t.Allow, err = IXAllow(t, r.Fronts)
		if err != nil {
			return t, err
		}
	} else if len(r.Fronts) > 0 {
		return t, errors.New("前置白名单仅供纯 IX 套餐使用")
	}
	if r.Protocol != "" {
		if !validProtocol(r.Protocol) || t.Protocol != "both" && t.Protocol != r.Protocol {
			return t, errors.New("协议超出模板范围")
		}
		// An FXP V3 outer connection preference belongs only to TCP.
		// A UDP-only rule never instantiates the template's TCP carrier.
		if r.Protocol == "udp" && t.Protocol == "both" && t.Driver == "fxp-v3" {
			t.FXPV3Transport = ""
			t.FXPV3Options = nil
		}
		if r.Protocol == "udp" && t.Driver == "native" && t.Policy != nil && t.Policy.ProbeSeconds != 0 {
			return t, errors.New("请关闭内置多出口的 TCP 探测后再单选 UDP")
		}
		t.Protocol = r.Protocol
	}
	if r.Proxy != "" && r.Proxy != "inherit" {
		if t.Protocol != "tcp" || kernelNAT(t.Driver) || t.Driver == "external" {
			return t, errors.New("本线路不支持向目标覆盖 PROXY Protocol")
		}
		v := spec.Transport{}
		if t.Transport != nil {
			v = *t.Transport
		}
		switch r.Proxy {
		case "v1", "v2":
			v.ProxySend = r.Proxy
		case "off":
			v.ProxySend = ""
		default:
			return t, errors.New("未知的 PROXY Protocol 版本")
		}
		if err := v.Validate(t.Protocol, t.Driver); err != nil {
			return t, err
		}
		t.Transport = &v
	}
	switch r.Mode {
	case "fixed":
		if s.DestinationID == "" || r.Policy != nil || s.Targets != nil {
			return t, errors.New("固定落地只接受已授权选项")
		}
	case "custom":
		if s.DestinationID != "" || r.Policy.Validate() != nil || r.Policy.CheckAddress(s.Target) != nil {
			return t, spec.ErrSelfTarget
		}
		if err := SelfTemplateSupport(t, len(r.Policy.Domains) > 0 || r.Policy.AccessGroup != "", s.Targets != nil); err != nil {
			return t, err
		}
		if s.Targets != nil {
			for _, a := range s.Targets.Addresses {
				if err := r.Policy.CheckAddress(a); err != nil {
					return t, err
				}
			}
		}
	default:
		return t, errors.New("未知的自助落地模式")
	}
	return t, nil
}

func IXTemplate(t spec.Template) bool {
	return t.Driver == "native" && t.Meter && t.Policy == nil && t.ExitGroup == "" && t.WireGuard == "" && t.Transport == nil &&
		t.AccessGroup == "" && len(t.Allow) > 0 && len(t.Paths) > 0 && !slices.ContainsFunc(t.Paths, func(p spec.Path) bool { return len(p.Hops)+len(p.HopCandidates) > 0 || p.Mapping != "" })
}

// Each IX grant narrows a static operator ACL. Never inherit a broad
// template ACL when the customer has not bound a front yet.
func IXAllow(t spec.Template, fronts []string) ([]string, error) {
	if !IXTemplate(t) || len(fronts) == 0 || len(fronts) > 32 {
		return nil, errors.New("纯 IX 需要已计量的内置直连模板和前置 IP")
	}
	base, e := allowed(t.Allow)
	if e != nil {
		return nil, e
	}
	out := make([]string, 0, len(fronts))
	for _, s := range fronts {
		ip, e := netip.ParseAddr(s)
		if e != nil || ip.Zone() != "" || ip.Is4In6() || !ip.IsGlobalUnicast() || !slices.ContainsFunc(base, func(p string) bool { prefix, e := netip.ParsePrefix(p); return e == nil && prefix.Contains(ip) }) {
			return nil, errors.New("请填写模板授权范围内的单个前置 IP")
		}
		p := netip.PrefixFrom(ip, ip.BitLen()).String()
		if slices.Contains(out, p) {
			return nil, errors.New("前置 IP 不能重复")
		}
		out = append(out, p)
	}
	slices.Sort(out)
	return out, nil
}

func SelfTemplateSupport(t spec.Template, domains, multi bool) error {
	if t.Policy != nil && slices.ContainsFunc(t.Policy.Exits, func(id string) bool { return strings.HasPrefix(id, "@") }) {
		return errors.New("商家库存仅授权固定落地")
	}
	if t.Driver == "native" && t.Policy != nil && t.Policy.ProbeSeconds != 0 {
		return errors.New("自定义落地不能使用内置多出口的定时探测")
	}
	if t.Driver == "external" || t.ExternalProfile != "" {
		return errors.New("外部托管服务仅可引用运营方确认的固定落地")
	}
	if t.WireGuard != "" && t.Driver != "gost" && !spec.FXPDriver(t.Driver) {
		return errors.New("专用私网隧道仅支持已核准的固定落地")
	}
	for _, path := range t.Paths {
		if path.Mapping != "" {
			return errors.New("含商家映射的模板只能授权匹配的固定落地")
		}
		managed := t.Driver == "gost" && (len(path.Hops) > 0 || t.Policy != nil)
		if domains && t.Driver != "native" && !spec.ManagedNAT(t.Driver) && !managed {
			return errors.New("域名和落地访问规则组只适用于内置转发或受管 GOST 出口")
		}
		if multi && !(t.Driver == "native" && t.Policy == nil && len(path.Hops) == 0 && t.WireGuard == "" || managed && (t.Policy == nil || t.Policy.Strategy != "reverse")) {
			return errors.New("多目标需要内置直连或正向受管 GOST 出口")
		}
	}
	return nil
}

// Separate operator-controlled relay grants from customer grants. Services
// can share an exit only if both the source and the policies are identical.
func selfServiceScope(scope string, s spec.Service) string {
	if s.Self == nil || s.Self.Policy == nil {
		return scope
	}
	encoded, _ := json.Marshal(s.Self.Policy)
	return identity(scope, "customer", s.Self.Source, string(encoded))
}

// Assign constraints to every real egress including alternate relay branches.
// Do not constrain the operator's private transport endpoints as if they were
// business destinations. Distinct services may share one protected exit.
func applySelfDestinations(c spec.Catalog, plan *spec.Plan) error {
	revisions := map[string]string{}
	for _, g := range c.AccessGroups {
		revisions[g.ID] = access.Revision(g)
	}
	byID := map[string]*spec.SelfDialPolicy{}
	var protected []string
	for _, s := range c.Services {
		if s.Self == nil || s.Self.Policy == nil {
			continue
		}
		p := s.Self.Policy
		if p.AccessGroup != "" {
			if revisions[p.AccessGroup] == "" {
				return errors.New("自助落地仍在使用访问规则组，请先重新授权或回收相关规则")
			}
			policy := *p
			policy.AccessRevision = revisions[p.AccessGroup]
			p = &policy
		}
		if s.Disabled {
			continue
		}
		// An unrelated node or mapping can be added after initial approval.
		// Check literals immediately. DNS answers also need the latest hosts
		// on the egress. Keep the grant snapshot immutable and avoid an
		// unrelated deployment when all actual targets are literals.
		if protected == nil {
			protected = SelfProtectedHosts(c)
		}
		hasName := false
		check := func(target string) error {
			host, _, err := net.SplitHostPort(target)
			if err != nil {
				return spec.ErrSelfTarget
			}
			if _, found := slices.BinarySearch(protected, protectedSelfHost(host)); found {
				return spec.ErrSelfTarget
			}
			if _, err := netip.ParseAddr(host); err != nil {
				hasName = true
			}
			return nil
		}
		if err := check(s.Target); err != nil {
			return err
		}
		if s.Targets != nil {
			for _, target := range s.Targets.Addresses {
				if err := check(target); err != nil {
					return err
				}
			}
		}
		if hasName {
			merged := *p
			merged.Protected = append(slices.Clone(p.Protected), protected...)
			slices.Sort(merged.Protected)
			merged.Protected = slices.Compact(merged.Protected)
			if merged.Validate() != nil {
				return spec.ErrSelfTarget
			}
			p = &merged
		}
		byID[s.ID] = p
	}
	if len(byID) == 0 {
		return nil
	}
	listeners := map[string]*spec.Listener{}
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		listeners[l.ID] = l
	}
	for _, route := range plan.Routes {
		p := byID[route.ServiceID]
		if p == nil {
			continue
		}
		mark := func(ids []string, exits []spec.ExitBranch) error {
			if len(ids) == 0 {
				return spec.ErrSelfTarget
			}
			if len(exits) == 0 {
				exits = []spec.ExitBranch{{ListenerID: ids[len(ids)-1]}}
			}
			for _, exit := range exits {
				l := listeners[exit.ListenerID]
				if l == nil || l.RelayHop {
					return spec.ErrSelfTarget
				}
				l.SelfTargets = p
			}
			return nil
		}
		if err := mark(route.ListenerIDs, route.Exits); err != nil {
			return err
		}
		for _, b := range route.RelayPaths {
			if err := mark(b.ListenerIDs, b.Exits); err != nil {
				return err
			}
		}
	}
	return nil
}

// SelfCandidatePorts intersects all entry pools and advertised addresses.
// The full planner still owns admission, including automatic transit ports.
func SelfCandidatePorts(c spec.Catalog, plan spec.Plan, t spec.Template, protocol string, first, last int, skip, source string) ([]int, error) {
	return selfEntryPorts(c, plan, t, protocol, first, last, skip, source, 0)
}

// SelfManualPort checks a fixed local port. Unlike automatic allocation,
// a fixed port can be valid on a node with no automatic pool configured.
func SelfManualPort(c spec.Catalog, plan spec.Plan, t spec.Template, protocol string, first, last int, skip, source string, port int) bool {
	if port < first || port > last || port == 0 {
		return false
	}
	ports, err := selfEntryPorts(c, plan, t, protocol, first, last, skip, source, port)
	return err == nil && len(ports) == 1
}

func selfEntryPorts(c spec.Catalog, plan spec.Plan, t spec.Template, protocol string, first, last int, skip, source string, fixed int) ([]int, error) {
	if first < 1 || last > 65535 || first > last || !validProtocol(protocol) || t.Protocol != "" && t.Protocol != "both" && protocol != t.Protocol {
		return nil, errors.New("入口范围或协议无效")
	}
	nodes := map[string]*node{}
	all := map[string]spec.Node{}
	for _, n := range c.Nodes {
		all[n.ID] = n
	}
	for _, path := range t.Paths {
		info, ok := all[path.Entry]
		if !ok {
			return nil, errors.New("模板入口不存在")
		}
		n, err := newNode(info)
		if err != nil {
			return nil, err
		}
		nodes[n.ID] = n
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("模板没有有效入口")
	}
	byID := map[string]*node{}
	for _, node := range c.Nodes {
		n, err := newNode(node)
		if err != nil {
			return nil, err
		}
		byID[node.ID] = n
	}
	group := request{proto: protocol}
	for _, n := range nodes {
		group.nodes = append(group.nodes, byID[n.ID])
	}
	a := newAllocator(&inventory{vendors: map[string]spec.Mapping{}})
	for _, m := range c.Mappings {
		host, raw, err := net.SplitHostPort(m.Endpoint)
		if err != nil {
			return nil, errors.New("商家入口无效")
		}
		port, ok := parsePort(raw)
		if !ok {
			return nil, errors.New("商家入口端口无效")
		}
		k := socket{host, port}
		v := a.advertised[k]
		v.add(m.Protocol, m.ID)
		a.advertised[k] = v
	}
	reserve := func(id string, port int, proto string) {
		if n := byID[id]; n != nil && port != 0 {
			a.reserve(request{proto: proto, nodes: []*node{n}, description: "已预留"}, port)
		}
	}
	for _, l := range plan.Listeners {
		if skip != "" && l.Role == "entry" && l.ServiceID == skip {
			continue
		}
		reserve(l.NodeID, l.Port, l.Protocol)
	}
	for id, h := range plan.EntryHolds {
		if id == skip {
			continue
		}
		for node, ep := range h.Ports {
			reserve(node, ep.Port, "both")
		}
	}
	for id, h := range plan.SelfHolds {
		if id == source {
			continue
		}
		for node, ports := range h.Ports {
			for _, ep := range ports {
				reserve(node, ep.Port, "both")
			}
		}
	}
	fits := func(port int) bool {
		for _, n := range group.nodes {
			if ext := n.external(port); n.invalid(port) != "" || ext < first || ext > last {
				return false
			}
		}
		return a.fits(group, port) == nil
	}
	if fixed != 0 {
		if fits(fixed) {
			return []int{fixed}, nil
		}
		return nil, nil
	}
	var ports []int
	for port := group.common(first); port != 0 && port <= last; port = group.common(port + 1) {
		if fits(port) {
			ports = append(ports, port)
		}
	}
	return ports, nil
}

func protectedSelfHost(host string) string {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String()
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// Also check changes to nodes unrelated to this template: a newly added
// management endpoint may coincide with an otherwise valid customer target.
func SelfProtectedHosts(c spec.Catalog, extra ...string) []string {
	seen := map[string]bool{}
	add := func(raw string) {
		if host, _, err := net.SplitHostPort(raw); err == nil {
			raw = host
		}
		if v := protectedSelfHost(raw); v != "" {
			seen[v] = true
		}
	}
	for _, raw := range extra {
		add(raw)
	}
	for _, n := range c.Nodes {
		for _, raw := range []string{n.Address, n.EgressIP, n.PrimaryIPv4, n.PrimaryIPv6, n.Bind} {
			add(raw)
		}
		for _, raw := range n.ReachableFrom {
			add(raw)
		}
	}
	for _, m := range c.Mappings {
		add(m.Endpoint)
	}
	var hosts []string
	for v := range seen {
		hosts = append(hosts, v)
	}
	slices.Sort(hosts)
	return hosts
}
