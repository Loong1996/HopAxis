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
	nodes     map[string]*node
	vendors   map[string]spec.Mapping
	templates map[string]spec.Template
	services  []spec.Service
}

func inspect(c spec.Catalog) (*inventory, error) {
	inv := &inventory{
		nodes: make(map[string]*node), vendors: make(map[string]spec.Mapping),
		templates: make(map[string]spec.Template), services: slices.Clone(c.Services),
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
		if t.Driver == "nftables" && (s.UpMbps > 0 || s.DownMbps > 0) {
			return nil, fmt.Errorf("线路 %s 使用 nftables，无法设置限速", s.ID)
		}
		if s.Port < 0 || s.Port > 65535 {
			return nil, fmt.Errorf("线路 %s 端口需为 1–65535，自动分配请填 0", s.ID)
		}
		target, err := endpoint(s.Target)
		if err != nil {
			return nil, fmt.Errorf("线路 %s 落地 · %w", s.ID, err)
		}
		inv.services[i].Target = target
		if t.Driver == "nftables" && !fixedIPv4(target) {
			return nil, fmt.Errorf("线路 %s 采用 nftables，落地需要固定 IPv4 地址", s.ID)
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
		inv.vendors[m.ID] = m
	}
	return nil
}

func (inv *inventory) template(t spec.Template) (spec.Template, error) {
	var err error
	if t.Allow, err = allowed(t.Allow); err != nil {
		return t, err
	}
	if !validProtocol(t.Protocol) {
		return t, fmt.Errorf("协议必须为 tcp、udp 或 both")
	}
	switch t.Driver {
	case "native", "realm", "gost":
	case "nftables":
		if t.Meter || t.TransitMeter {
			return t, fmt.Errorf("nftables 暂不支持端口计量")
		}
		for _, s := range t.Allow {
			if strings.Contains(s, ":") {
				return t, fmt.Errorf("nftables 来源须为 IPv4")
			}
		}
	default:
		return t, fmt.Errorf("不支持转发驱动 %q", t.Driver)
	}
	if len(t.Paths) == 0 {
		return t, fmt.Errorf("请添加至少一个入口")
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
	}
	return t, nil
}

func (inv *inventory) path(t spec.Template, p spec.Path) error {
	if len(p.Hops) > 8 {
		return fmt.Errorf("至多允许 8 层自管中转")
	}
	if t.Driver == "gost" && len(p.Hops) > 1 {
		return fmt.Errorf("GOST 共享隧道仅支持一层自管 IX")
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
		if i == 0 && !slices.ContainsFunc(t.Allow, func(s string) bool { return strings.Contains(s, ":") == strings.Contains(n.Bind, ":") }) {
			return fmt.Errorf("允许来源中没有与监听地址 %s 匹配的地址族", n.Bind)
		}
		if t.Driver == "nftables" && (n.UpMbps > 0 || n.DownMbps > 0) {
			return fmt.Errorf("节点 %s 已开启限速，无法使用 nftables", id)
		}
		if t.Driver == "nftables" && (n.Bind == "0.0.0.0" || strings.Contains(n.Bind, ":")) {
			return fmt.Errorf("节点 %s 使用 nftables 时须绑定具体的 IPv4 地址", id)
		}
		if prev != nil {
			if t.Driver == "nftables" && !n.address.Is4() {
				return fmt.Errorf("nftables 中转 %s 须使用固定 IPv4 地址", id)
			}
			if !prev.source.IsValid() {
				return fmt.Errorf("节点 %s 连接 %s 的来源不明确，请填写实际出口 IP", prev.ID, id)
			}
			if prev.source.Is4() == strings.Contains(n.Bind, ":") {
				return fmt.Errorf("节点 %s 出口 IP 与 %s 监听地址的地址族不匹配", prev.ID, id)
			}
		}
		prev = n
	}
	if p.Mapping != "" {
		m, ok := inv.vendors[p.Mapping]
		switch {
		case !ok:
			return fmt.Errorf("商家映射 %s 不存在", p.Mapping)
		case m.Protocol != "both" && m.Protocol != t.Protocol:
			return fmt.Errorf("商家映射 %s 不支持 %s", m.ID, t.Protocol)
		case len(m.Sources) > 0 && !slices.Contains(m.Sources, prev.ID):
			return fmt.Errorf("商家映射 %s 未允许上游节点 %s", m.ID, prev.ID)
		case t.Driver == "nftables" && !fixedIPv4(m.Endpoint):
			return fmt.Errorf("nftables 商家映射 %s 须使用固定 IPv4 地址", m.ID)
		}
	}
	return nil
}
