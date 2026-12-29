package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Never substitute the global allowlist for an empty or invalid local
// selection. These are the two policy modes defined in realmctl v0.12.0.
type policies struct {
	byID   map[string]legacyAllow
	global []string
}

func compile(rows []legacyAllow) (policies, error) {
	p := policies{byID: make(map[string]legacyAllow)}
	for _, a := range rows {
		if _, exists := p.byID[a.ID]; a.ID == "" || exists {
			return p, errors.New("白名单 ID 缺失或重复")
		}
		switch a.Kind {
		case "ip", "cidr", "domain":
		default:
			return p, errors.New("白名单包含无法识别的来源类型")
		}
		p.byID[a.ID] = a
		if !a.Scoped {
			p.global = append(p.global, a.ID)
		}
	}
	return p, nil
}

func (p policies) sources(r legacyRule, bind netip.Addr) ([]string, error) {
	ids := r.SourceIDs
	switch r.Policy {
	case "", "inherit":
		if len(ids) > 0 {
			return nil, errors.New("继承策略与独立来源冲突")
		}
		ids = p.global
	case "selected":
	default:
		return nil, errors.New("白名单策略无效")
	}
	seen := make(map[string]bool)
	var rows []string
	for _, id := range ids {
		a, ok := p.byID[id]
		if !ok || seen[id] {
			return nil, errors.New("指定的白名单来源缺失或重复")
		}
		seen[id] = true
		if !a.Enabled {
			continue
		}
		var prefix netip.Prefix
		switch a.Kind {
		case "ip":
			addr, err := netip.ParseAddr(a.Value)
			if err != nil || addr.Zone() != "" || addr.Is4In6() {
				return nil, errors.New("白名单 IP 无效")
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		case "cidr":
			var err error
			prefix, err = netip.ParsePrefix(a.Value)
			if err != nil || prefix != prefix.Masked() || prefix.Addr().Is4In6() {
				return nil, errors.New("白名单 CIDR 未对齐或无效")
			}
		case "domain":
			return nil, errors.New("动态域名白名单不能用旧解析结果代替，请人工核对访问策略")
		}
		if bind.Is6() && bind.IsUnspecified() && prefix.Addr().Is4() {
			return nil, errors.New("IPv6 通配监听还包含 IPv4 来源，请先拆分双栈监听")
		}
		if prefix.Addr().Is4() == bind.Is4() {
			rows = append(rows, prefix.String())
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("没有有效的允许来源，不能自动开放端口")
	}
	slices.Sort(rows)
	return slices.Compact(rows), nil
}

func legacyNode(st legacyState, id, address string) (spec.Node, error) {
	n := spec.Node{ID: id, Name: st.LocalName, Address: st.Settings.EntryHost, Excluded: []int{22, 8687}}
	if n.Name == "" {
		n.Name = id
	}
	if address != "" {
		n.Address = address
	}
	// A legacy per-target value is only a reliable default when it was
	// present, and identical, on every destination (including disabled ones).
	fallback := n.Address == ""
	for i, r := range st.Rules {
		legacy := st.Targets[r.RemoteHost].EntryHost
		if fallback && i == 0 {
			n.Address = legacy
		}
		if (legacy != "" || fallback) && legacy != n.Address {
			return n, errors.New("旧版各落地的对外地址不同，不能合并为一台 Node 的地址")
		}
	}
	if n.Address == "" {
		return n, errors.New("缺少对外地址，请用 --address 指定 IP 或域名")
	}
	for _, listen := range []string{st.Settings.APIListen, st.Settings.PeerListen} {
		if listen == "" {
			continue
		}
		_, port, err := net.SplitHostPort(listen)
		number, e := strconv.Atoi(port)
		if err != nil || e != nil || number < 1 || number > 65535 {
			return n, errors.New("旧面板或管理监听端口无效")
		}
		n.Excluded = append(n.Excluded, number)
	}
	slices.Sort(n.Excluded)
	n.Excluded = slices.Compact(n.Excluded)
	if t := st.Traffic; t != nil {
		if len(t.Quotas) > 0 {
			return n, errors.New("旧版配额需要逐项核对方向、账期和超额动作，禁止自动取消限制")
		}
		if t.ExcludeVirtual {
			return n, errors.New("排除虚拟网卡的策略需要人工指定实际接口")
		}
		n.Interfaces = slices.Clone(t.Interfaces)
	}
	return n, nil
}

func protocol(r legacyRule) string {
	switch {
	case r.TCP && r.UDP:
		return "both"
	case r.TCP:
		return "tcp"
	case r.UDP:
		return "udp"
	}
	return ""
}

func stableID(parts ...string) string {
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "v1-" + hex.EncodeToString(digest[:12])
}

func convert(st legacyState, id, address string, base spec.Catalog, nodesOnly bool) (spec.Catalog, error) {
	var zero spec.Catalog
	if st.Version != 1 || st.Rules == nil || st.Allows == nil {
		return zero, errors.New("需要完整的 v0.12.0 版本 1 state.json")
	}
	switch st.Settings.Firewall {
	case "auto", "nft", "iptables":
	case "off":
		return zero, errors.New("原防火墙已关闭，请先人工确定入口允许来源")
	default:
		return zero, errors.New("原防火墙模式无法确认")
	}
	n, err := legacyNode(st, id, address)
	if err != nil {
		return zero, err
	}
	if len(st.Rules) > 5000 || len(st.Allows) > 32768 {
		return zero, errors.New("旧规则或白名单数量过多，请分批核对")
	}
	policy, err := compile(st.Allows)
	if err != nil {
		return zero, err
	}
	seenIDs, seenPorts, templates := map[string]bool{}, map[int]bool{}, map[string]bool{}
	out := base
	var blockers []error
	for i, r := range st.Rules {
		if r.ID == "" || strings.ContainsRune(r.ID, 0) || seenIDs[r.ID] || seenPorts[r.ListenPort] {
			return zero, fmt.Errorf("第 %d 条旧规则缺少 ID，或 ID、端口重复", i+1)
		}
		seenIDs[r.ID], seenPorts[r.ListenPort] = true, true
		if min(r.ListenPort, r.RemotePort) < 1 || max(r.ListenPort, r.RemotePort) > 65535 || protocol(r) == "" || slices.Contains(n.Excluded, r.ListenPort) {
			return zero, fmt.Errorf("第 %d 条规则端口无效、与管理端口冲突或未选择协议", i+1)
		}
		bind, e := netip.ParseAddr(r.ListenAddr)
		if e != nil || bind.Zone() != "" || bind.Is4In6() {
			return zero, fmt.Errorf("端口 %d 的监听地址无效", r.ListenPort)
		}
		if n.Bind == "" {
			n.Bind = bind.String()
		}
		if n.Bind != bind.String() {
			return zero, errors.New("同机存在多个监听地址，需要逐条核验，不能扩大为通配地址")
		}
		allow, e := policy.sources(r, bind)
		if e != nil {
			if len(blockers) < 16 {
				blockers = append(blockers, fmt.Errorf("端口 %d · %w", r.ListenPort, e))
			}
			continue
		}
		proto := protocol(r)
		template := stableID("template", id, proto, strings.Join(allow, ","))
		if !templates[template] {
			out.Templates = append(out.Templates, spec.Template{
				ID: template, Name: fmt.Sprintf("迁移 %s %s %d", id, proto, len(templates)+1),
				Driver: "realm", Protocol: proto, Meter: st.Settings.Metering,
				Paths: []spec.Path{{Entry: id}}, Allow: allow,
			})
			templates[template] = true
		}
		out.Services = append(out.Services, spec.Service{
			ID: stableID("service", id, r.ID), Name: r.Name, Owner: "legacy-" + id,
			TemplateID: template, Target: net.JoinHostPort(r.RemoteHost, strconv.Itoa(r.RemotePort)),
			Port: r.ListenPort, Disabled: !r.Enabled,
		})
	}
	if err = errors.Join(blockers...); err != nil {
		return zero, err
	}
	out.Nodes = append(out.Nodes, n)
	if len(out.Nodes) > 1000 || len(out.Templates) > 2000 || len(out.Services) > spec.MaxServices || len(out.Mappings) > 5000 {
		return zero, errors.New("合并后超出 HopAxis 资源数量上限")
	}
	if _, err = planner.Build(out, spec.Plan{}); err != nil {
		return zero, fmt.Errorf("规划检查失败 · %w", err)
	}
	if nodesOnly {
		out.Services = base.Services
		out.Templates = base.Templates
	}
	return out, nil
}
