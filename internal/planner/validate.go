package planner

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var (
	idPattern     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	dnsLabel      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	interfaceName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,14}$`)
)

func validText(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= 128 && strings.TrimSpace(s) == s &&
		strings.IndexFunc(s, unicode.IsControl) < 0
}

func checkID(kind, id, name string, exists bool) error {
	switch {
	case !idPattern.MatchString(id):
		return fmt.Errorf("%s ID %q 需以字母或数字开头，最多 64 位，仅支持英文字母、数字、点、横线及下划线", kind, id)
	case exists:
		return fmt.Errorf("%s ID %s 重复", kind, id)
	case !validText(name):
		return fmt.Errorf("%s %s 名称无效，最多 128 字且不能包含控制字符或首尾空格", kind, id)
	}
	return nil
}

func ipAddress(s string, wildcard bool) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(s)
	if err != nil || ip.Is4In6() || ip.Zone() != "" || ip.IsMulticast() ||
		!wildcard && ip.IsUnspecified() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return netip.Addr{}, false
	}
	return ip, true
}

// No DNS during a preview. Normalize IP text and DNS case so that spelling
// differences cannot bypass endpoint reservations or mapping checks.
func host(s string) (string, error) {
	if ip, ok := ipAddress(s, false); ok {
		return ip.String(), nil
	}
	raw := s
	s = strings.TrimSuffix(s, ".")
	bad := func() (string, error) { return "", fmt.Errorf("请填写具体 IP 或域名，收到 %q", raw) }
	if len(s) == 0 || len(s) > 253 || strings.Trim(s, ".0123456789") == "" {
		return bad()
	}
	for part := range strings.SplitSeq(s, ".") {
		if !dnsLabel.MatchString(part) {
			return bad()
		}
	}
	return strings.ToLower(s), nil
}

func endpoint(s string) (string, error) {
	address, p, err := net.SplitHostPort(s)
	if err != nil {
		return "", fmt.Errorf("请填写主机:端口，IPv6 需加方括号，收到 %q", s)
	}
	h, err := host(address)
	if err != nil {
		return "", err
	}
	port, ok := parsePort(p)
	if !ok {
		return "", fmt.Errorf("端口 %q 无效，范围为 1–65535", p)
	}
	return net.JoinHostPort(h, strconv.Itoa(port)), nil
}

func allowed(sources []string) ([]string, error) {
	if len(sources) == 0 || len(sources) > 1024 {
		return nil, fmt.Errorf("请明确填写 1–1024 个允许访问的来源 IP 或 CIDR")
	}
	out := make([]string, 0, len(sources))
	for _, s := range sources {
		if ip, ok := ipAddress(s, false); ok {
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()).String())
			continue
		}
		prefix, err := netip.ParsePrefix(s)
		if err != nil || prefix.Addr().Is4In6() || prefix != prefix.Masked() || prefix.Addr().IsMulticast() ||
			prefix.IsSingleIP() && prefix.Addr().IsUnspecified() {
			return nil, fmt.Errorf("来源 %q 无效，请填写 IP 或网络地址对齐的 CIDR", s)
		}
		out = append(out, prefix.String())
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func validProtocol(p string) bool { return p == "tcp" || p == "udp" || p == "both" }

type inventory struct {
	domains         map[string]bool
	ix              map[string][]string
	live            map[string]bool
	accessGroups    map[string]spec.AccessGroup
	accessRevisions map[string]string
	nodes           map[string]*node
	pools           map[string][]spec.Mapping
	vendors         map[string]spec.Mapping
	templates       map[string]spec.Template
	services        []spec.Service
}

func inspect(c spec.Catalog, sources map[string][]string) (*inventory, error) {
	inv := &inventory{
		accessGroups: map[string]spec.AccessGroup{}, accessRevisions: map[string]string{},
		nodes: make(map[string]*node), vendors: make(map[string]spec.Mapping),
		templates: make(map[string]spec.Template), services: slices.Clone(c.Services),
	}
	for _, g := range c.AccessGroups {
		inv.accessGroups[g.ID] = g
		inv.accessRevisions[g.ID] = access.Revision(g)
	}
	for _, r := range c.Nodes {
		if err := checkID("节点", r.ID, r.Name, inv.nodes[r.ID] != nil); err != nil {
			return nil, err
		}
		n, err := newNode(r)
		if err != nil {
			return nil, fmt.Errorf("节点 %s · %w", r.ID, err)
		}
		inv.nodes[r.ID] = n
	}
	if err := inv.attachIX(c, sources); err != nil {
		return nil, err
	}
	if err := inv.mappings(c.Mappings); err != nil {
		return nil, err
	}
	for _, r := range c.Templates {
		_, ok := inv.templates[r.ID]
		if err := checkID("模板", r.ID, r.Name, ok); err != nil {
			return nil, err
		}
		t, err := inv.template(r)
		if err != nil {
			return nil, fmt.Errorf("模板 %s · %w", r.ID, err)
		}
		inv.templates[r.ID] = t
	}
	slices.SortFunc(inv.services, func(a, b spec.Service) int { return strings.Compare(a.ID, b.ID) })
	for i, s := range inv.services {
		if err := checkID("线路", s.ID, s.Name, i > 0 && inv.services[i-1].ID == s.ID); err != nil {
			return nil, err
		}
		if !validText(s.Owner) {
			return nil, fmt.Errorf("线路 %s 归属格式无效", s.ID)
		}
		t, ok := inv.templates[s.TemplateID]
		if !ok {
			return nil, fmt.Errorf("线路 %s 引用了不存在的模板 %s", s.ID, s.TemplateID)
		}
		if err := bandwidth(s.UpMbps, s.DownMbps); err != nil {
			return nil, fmt.Errorf("线路 %s · %w", s.ID, err)
		}
		if s.WarnBytes > 0 && !t.Meter {
			return nil, fmt.Errorf("线路 %s 设置流量预警前请先开启入口计量", s.ID)
		}
		if kernelNAT(t.Driver) && (s.UpMbps > 0 || s.DownMbps > 0) {
			return nil, fmt.Errorf("线路 %s 使用 %s，无法设置限速", s.ID, t.Driver)
		}
		if s.Port < 0 || s.Port > 65535 {
			return nil, fmt.Errorf("线路 %s 端口需为 1–65535，自动分配请填 0", s.ID)
		}
		target, err := endpoint(s.Target)
		if err != nil {
			return nil, fmt.Errorf("线路 %s 落地 · %w", s.ID, err)
		}
		if t.Policy != nil && t.Policy.PublishPrivate {
			ap, e := netip.ParseAddrPort(target)
			if e != nil || !(ap.Addr().IsPrivate() || ap.Addr().IsLoopback()) {
				return nil, fmt.Errorf("内网发布要求明确的私网或回环 IP 和端口")
			}
		}
		inv.services[i].Target = target
		if s.Targets != nil {
			pool, e := validateTargetPool(s, t, target)
			if e != nil {
				return nil, fmt.Errorf("线路 %s · %w", s.ID, e)
			}
			inv.services[i].Targets = pool
		}
		if e := inv.checkFamilies(t, &inv.services[i]); e != nil {
			return nil, fmt.Errorf("线路 %s · %w", s.ID, e)
		}
		if kernelNAT(t.Driver) && !fixedIPv4(target) {
			return nil, fmt.Errorf("线路 %s 采用 %s，落地需要固定 IPv4 地址", s.ID, t.Driver)
		}
	}
	return inv, nil
}

func fixedIPv4(target string) bool {
	address, _, _ := net.SplitHostPort(target)
	ip, ok := ipAddress(address, false)
	return ok && ip.Is4()
}

func (inv *inventory) mappings(rows []spec.Mapping) error {
	inv.pools = map[string][]spec.Mapping{}
	endpoints := map[string]occupied{}
	for _, m := range rows {
		_, ok := inv.vendors[m.ID]
		if err := checkID("商家映射", m.ID, m.Name, ok); err != nil {
			return err
		}
		var err error
		if m.Endpoint, err = endpoint(m.Endpoint); err != nil {
			return fmt.Errorf("商家映射 %s 连接地址 · %w", m.ID, err)
		}
		if m.Target, err = endpoint(m.Target); err != nil {
			return fmt.Errorf("商家映射 %s 落地 · %w", m.ID, err)
		}
		if m.Target == m.Endpoint {
			return fmt.Errorf("商家映射 %s 的落地与连接地址相同", m.ID)
		}
		if !validProtocol(m.Protocol) {
			return fmt.Errorf("商家映射 %s 协议必须为 tcp、udp 或 both", m.ID)
		}
		used := endpoints[m.Endpoint]
		if other := used.conflict(m.Protocol); other != "" {
			return fmt.Errorf("商家映射 %s 与 %s 重复使用 %s", m.ID, other, m.Endpoint)
		}
		used.add(m.Protocol, m.ID)
		endpoints[m.Endpoint] = used
		seen := map[string]bool{}
		for _, id := range m.Sources {
			if inv.nodes[id] == nil || seen[id] {
				return fmt.Errorf("商家映射 %s 的上游节点 %s 不存在或重复", m.ID, id)
			}
			seen[id] = true
		}
		if m.ExpiresAt < 0 || m.ExpiresAt > 253402300799 || m.Pool == "" && m.ExpiresAt != 0 || m.Pool != "" && !idPattern.MatchString(m.Pool) {
			return fmt.Errorf("商家映射 %s 需填写有效的库存池 ID 和到期时间", m.ID)
		}
		if m.Pool != "" {
			key := "@" + m.Pool
			inv.pools[key] = append(inv.pools[key], m)
		}
		inv.vendors[m.ID] = m
	}
	return nil
}

func (inv *inventory) template(t spec.Template) (spec.Template, error) {
	var err error
	if t.AccessGroup != "" {
		group, exists := inv.accessGroups[t.AccessGroup]
		if !exists {
			return t, fmt.Errorf("引用的访问规则组 %s 不存在，请先解除模板引用", t.AccessGroup)
		}
		if len(t.Allow) != 0 {
			return t, fmt.Errorf("请在访问规则组与独立来源列表之间二选一")
		}
		// Kernel NAT can represent a positive, static IPv4 list exactly.
		// Never drop unsupported conditions or replace them with a wildcard.
		if kernelNAT(t.Driver) {
			var sources []string
			for _, r := range group.Rules {
				if group.Default != "deny" || r.Action != "allow" || len(r.Regions)+len(r.ASNs)+len(r.Operators) != 0 {
					return t, fmt.Errorf("内核 NAT 仅支持默认拒绝的纯 IPv4 允许列表，请使用用户态入口执行组合规则")
				}
				sources = append(sources, r.Sources...)
			}
			if t.Allow, err = allowed(sources); err != nil {
				return t, fmt.Errorf("内核 NAT 仅支持最多 1024 个静态 IPv4 来源")
			}
			t.AccessGroup = ""
		}
	} else if t.Allow, err = allowed(t.Allow); err != nil {
		return t, err
	}
	if !validProtocol(t.Protocol) {
		return t, fmt.Errorf("协议必须为 tcp、udp 或 both")
	}
	if e := checkFamilyShape(t); e != nil {
		return t, e
	}
	if err = checkStream(t); err != nil {
		return t, err
	}
	if t.FXPV3Transport, err = spec.NormalizeFXPV3(t.Driver, t.Protocol, t.FXPV3Transport); err != nil {
		return t, err
	}
	if e := t.FXPV3Options.Validate(t.Driver, t.Protocol, t.FXPV3Transport); e != nil {
		return t, e
	}
	if t.Driver == "external" {
		if !spec.WireGuardName(t.ExternalProfile) || t.WireGuard != "" || t.Policy != nil || t.Transport != nil {
			return t, fmt.Errorf("请选择有效的本机传输配置，不能混用隧道策略")
		}
		for _, path := range t.Paths {
			if len(path.Hops) > 0 || path.Mapping != "" {
				return t, fmt.Errorf("外部传输只允许固定直达目标")
			}
		}
	} else if t.ExternalProfile != "" {
		return t, fmt.Errorf("其他驱动不能同时指定外部传输配置")
	}
	switch t.Driver {
	case "external", "native", "realm", "gost", "nginx", "socat", "fxp-v1", "fxp-v2udp", "fxp-v3":
	case "nftables-managed", "iptables-managed":
		if t.WireGuard != "" || t.Policy != nil || t.Carrier != "" || t.StreamProfile != "" {
			return t, fmt.Errorf("计费转发使用独立的本机 IPv4 入口，不能叠加隧道")
		}
		for _, p := range t.Paths {
			if len(p.Hops) != 0 || p.Mapping != "" {
				return t, fmt.Errorf("计费转发需要直连路径")
			}
		}
		fallthrough
	case "nftables", "iptables":
		for _, s := range t.Allow {
			if strings.Contains(s, ":") {
				return t, fmt.Errorf("%s 来源须为 IPv4", t.Driver)
			}
		}
	default:
		return t, fmt.Errorf("不支持转发驱动 %q", t.Driver)
	}
	if len(t.Paths) == 0 {
		return t, fmt.Errorf("请添加至少一个入口")
	}
	if err := inv.validatePolicy(t); err != nil {
		return t, err
	}
	if t.Carrier != "" {
		if t.Driver != "gost" || t.Policy != nil && t.Policy.Strategy == "reverse" {
			return t, fmt.Errorf("承载类型仅适用于正向 GOST 自管隧道")
		}
		for _, path := range t.Paths {
			if t.Policy == nil && len(path.Hops) == 0 {
				return t, fmt.Errorf("入口 %s 未经过自管 GOST 出口，不能配置承载类型", path.Entry)
			}
		}
		switch t.Carrier {
		case "tls":
			// Preserve the original listener IDs, ports and Node requirements.
			t.Carrier = ""
		case "wss", "mux-tls", "mux-wss":
		case "tcp", "mux-tcp":
			if !spec.WireGuardName(t.WireGuard) {
				return t, fmt.Errorf("GOST 承载类型 %s 必须指定受管 WireGuard 专网", t.Carrier)
			}
			// A WG peer authenticates its adjacent Node only. Never let an
			// intermediate act as the entry, including a future group member.
			direct := func(p spec.Path) bool {
				return p.Mapping == "" && len(p.HopCandidates) == 0 &&
					(t.Policy == nil && len(p.Hops) == 1 || t.Policy != nil && len(p.Hops) == 0)
			}
			if t.GroupPath != nil && !direct(*t.GroupPath) || slices.ContainsFunc(t.Paths, func(p spec.Path) bool { return !direct(p) }) {
				return t, fmt.Errorf("GOST 承载类型 %s 仅支持 WireGuard 入口直达自管出口，不能配置中间层、备选中转或商家映射", t.Carrier)
			}
		default:
			return t, fmt.Errorf("GOST 承载类型必须为 tls、wss、mux-tls、mux-wss 或 WireGuard 专用的 tcp、mux-tcp")
		}
	}
	t.Paths = slices.Clone(t.Paths)
	slices.SortFunc(t.Paths, func(a, b spec.Path) int { return strings.Compare(a.Entry, b.Entry) })
	for i, p := range t.Paths {
		if i > 0 && p.Entry == t.Paths[i-1].Entry {
			return t, fmt.Errorf("入口 %s 重复，每个入口只能关联一条固定路径", p.Entry)
		}
		if err := inv.path(t, p); err != nil {
			return t, fmt.Errorf("入口 %s · %w", p.Entry, err)
		}
		if err := inv.validateHopCandidates(t, p); err != nil {
			return t, fmt.Errorf("入口 %s · %w", p.Entry, err)
		}
	}
	return t, nil
}

func (inv *inventory) path(t spec.Template, p spec.Path) error {
	if len(p.Hops) > 8 {
		return fmt.Errorf("至多允许 8 层自管中转")
	}
	if spec.FXPDriver(t.Driver) {
		if p.Mapping != "" || t.Policy == nil && len(p.Hops) == 0 || t.Policy != nil && t.Policy.Strategy == "reverse" && t.Driver != "fxp-v2udp" || len(p.HopCandidates) > 0 {
			return fmt.Errorf("FXP 需要自管固定路径或显式出口策略，不允许商家映射或备选中继")
		}

	}
	chain := append([]string{p.Entry}, p.Hops...)
	var prev *node
	for i, id := range chain {
		n := inv.nodes[id]
		if n == nil {
			return fmt.Errorf("节点 %s 不存在", id)
		}
		if slices.Contains(chain[:i], id) {
			return fmt.Errorf("节点 %s 重复，线路形成循环", id)
		}
		if i == 0 {
			bind, e := entryBinding(n, t.ListenFamily)
			if e != nil {
				return e
			}
			if e = checkListenSources(t, bind); e != nil {
				return e
			}
		}
		if kernelNAT(t.Driver) && (n.UpMbps > 0 || n.DownMbps > 0) {
			return fmt.Errorf("节点 %s 已开启限速，无法使用 %s", id, t.Driver)
		}
		if (kernelNAT(t.Driver) || spec.ManagedNAT(t.Driver)) && (n.Bind == "0.0.0.0" || strings.Contains(n.Bind, ":")) {
			return fmt.Errorf("节点 %s 使用 %s 时须绑定具体的 IPv4 地址", id, t.Driver)
		}
		if prev != nil {
			dial := n.address
			if alias := n.ReachableFrom[prev.ID]; alias != "" {
				dial, _ = ipAddress(alias, false)
			}
			if kernelNAT(t.Driver) && !dial.Is4() {
				return fmt.Errorf("%s 中转 %s 须使用固定 IPv4 地址", t.Driver, id)
			}
			if err := inv.checkSource(t, prev, n, ""); err != nil {
				return err
			}
		}
		prev = n
	}
	if p.Mapping != "" {
		m, ok := inv.vendors[p.Mapping]
		switch {
		case !ok:
			return fmt.Errorf("商家映射 %s 不存在", p.Mapping)
		case m.Pool != "":
			return fmt.Errorf("商家映射 %s 属于独占端口池，不能用作固定路径", m.ID)
		case m.Protocol != "both" && m.Protocol != t.Protocol:
			return fmt.Errorf("商家映射 %s 不支持 %s", m.ID, t.Protocol)
		case len(m.Sources) > 0 && !slices.Contains(m.Sources, prev.ID):
			return fmt.Errorf("商家映射 %s 未允许上游节点 %s", m.ID, prev.ID)
		case kernelNAT(t.Driver) && !fixedIPv4(m.Endpoint):
			return fmt.Errorf("%s 商家映射 %s 须使用固定 IPv4 地址", t.Driver, m.ID)
		}
	}
	return nil
}

// CanonicalTarget validates an exact forwarding target without resolving DNS.
func CanonicalTarget(s string) (string, error) { return endpoint(s) }
