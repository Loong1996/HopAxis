package control

import (
	"database/sql"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const manualSelfSource = "manual"

// The grant and its policy are frozen together. Never combine one source's
// ports with a different source's destinations. Only source handles leave
// the administrative API.
type selfSource struct {
	Fronts                                []string `json:",omitempty"`
	FrontAt                               int64    `json:",omitempty"`
	ID, Kind, Label, Plan, Binding, Epoch string
	Grant                                 selfGrant
	ReservedFirst, ReservedLast           int
	ExtraBytes                            uint64
	Suspended                             bool
	Version                               int64
}

func selfSourceID(v spec.Service) string {
	if v.Self == nil || v.Self.Source == "" {
		return manualSelfSource
	}
	return v.Self.Source
}
func (rec selfRecord) source(id string) selfSource {
	if id == "" || id == manualSelfSource {
		return selfSource{ID: manualSelfSource, Kind: manualSelfSource, Label: "手动授权", Epoch: rec.ManualEpoch, Grant: rec.Grant, Binding: rec.Binding, Version: rec.Version}
	}
	return rec.Sources[id]
}
func (rec selfRecord) sourceHandle(account, handle string) selfSource {
	if handle == manualSelfSource || handle == "" {
		return rec.source(manualSelfSource)
	}
	for id, v := range rec.Sources {
		if selfHandle(account, "source", id) == handle {
			return v
		}
	}
	return selfSource{}
}
func (source selfSource) handle(account string) string {
	if source.ID == manualSelfSource {
		return source.ID
	}
	return selfHandle(account, "source", source.ID)
}
func (source selfSource) usable(c spec.Catalog) bool {
	return source.ID != "" && !source.Suspended && source.Grant.Enabled && !source.Grant.expired() &&
		source.Binding != "" && selfBinding(c, source.Grant) == source.Binding
}
func (g selfGrant) mode() string {
	if g.DestinationMode == "" {
		return "fixed"
	}
	return g.DestinationMode
}
func (g selfGrant) manual() bool { return g.Manual || g.DestinationMode == "" }
func (g selfGrant) extended() bool {
	return g.DestinationMode != "" || g.Auto || g.Random || len(g.Protocols)+len(g.Restrictions) > 0 || g.ExpiresAt != "" ||
		g.AllowProxy || g.AllowTest || g.AllowLookingGlass || g.Limits != nil || g.Up != 0 || g.Down != 0
}
func (g selfGrant) expired() bool {
	if g.ExpiresAt == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, g.ExpiresAt)
	return err != nil || !time.Now().Before(t)
}
func (g selfGrant) restriction(template string) selfRestriction {
	for _, r := range g.Restrictions {
		if r.Template == template {
			return r
		}
	}
	return selfRestriction{}
}
func (g selfGrant) protocols(t spec.Template) []string {
	restrict := g.restriction(t.ID)
	out := []string{}
	for _, p := range []string{"tcp", "udp", "both"} {
		if (p == t.Protocol || t.Protocol == "both" && len(g.Protocols) > 0) &&
			(len(g.Protocols) == 0 || slices.Contains(g.Protocols, p)) &&
			(len(restrict.Protocols) == 0 || slices.Contains(restrict.Protocols, p)) {
			out = append(out, p)
		}
	}
	return out
}
func selfProtocols(protocols []string) bool {
	for i, p := range protocols {
		if p != "tcp" && p != "udp" && p != "both" || slices.Contains(protocols[:i], p) {
			return false
		}
	}
	return true
}

func selfRanges(addresses []string) ([]netip.Prefix, error) {
	if len(addresses) > 128 {
		return nil, problem(422, "每份授权至多 128 个网段")
	}
	var out []netip.Prefix
	for _, addr := range addresses {
		prefix, err := netip.ParsePrefix(addr)
		if err != nil {
			ip, e := netip.ParseAddr(addr)
			if e != nil || ip.Zone() != "" {
				return nil, problem(422, "请填写有效 IP 或对齐的公网 CIDR")
			}
			ip = ip.Unmap()
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		}
		if !spec.ValidSelfPrefix(prefix) || slices.Contains(out, prefix) {
			return nil, problem(422, "目标网段重复、未对齐或包含平台保护地址")
		}
		out = append(out, prefix)
	}
	return out, nil
}
func selfPorts(raw string) ([]spec.SelfPortRange, error) {
	if len(raw) > 2048 || raw == "" {
		return nil, problem(422, "须独立填写允许的目标端口，例如 443,8443,9000-9010")
	}
	parse := func(s string) uint16 {
		v, e := strconv.ParseUint(s, 10, 16)
		if e != nil || strconv.FormatUint(v, 10) != s {
			return 0
		}
		return uint16(v)
	}
	var out []spec.SelfPortRange
	for part := range strings.SplitSeq(raw, ",") {
		a, b, ranged := strings.Cut(strings.TrimSpace(part), "-")
		if !ranged {
			b = a
		}
		lo, hi := parse(a), parse(b)
		if lo == 0 || hi < lo || len(out) >= 128 {
			return nil, problem(422, "目标端口须为 1–65535，最多 128 段")
		}
		out = append(out, spec.SelfPortRange{First: lo, Last: hi})
	}
	slices.SortFunc(out, func(a, b spec.SelfPortRange) int { return int(a.First) - int(b.First) })
	for i := 1; i < len(out); i++ {
		if out[i].First <= out[i-1].Last {
			return nil, problem(422, "目标端口范围重复或重叠")
		}
	}
	return out, nil
}

func (g selfGrant) policy(template string) (*spec.SelfDialPolicy, error) {
	if !slices.Contains([]string{"public", "allow", "group"}, g.AddressMode) ||
		(g.AddressMode == "allow") != (len(g.Addresses) > 0) || (g.AddressMode == "group") != (g.TargetGroup != "") {
		return nil, problem(422, "请明确选择安全公网、目标 IP 列表或一个访问规则组，不能混用")
	}
	r := g.restriction(template)
	p := &spec.SelfDialPolicy{Public: g.AddressMode == "public", AccessGroup: g.TargetGroup}
	var e error
	if p.Ranges, e = selfRanges(g.Addresses); e != nil {
		return nil, e
	}
	if p.Narrow, e = selfRanges(r.Addresses); e != nil {
		return nil, e
	}
	if p.Ports, e = selfPorts(g.TargetPorts); e != nil {
		return nil, e
	}
	if r.Ports != "" {
		if p.NarrowPorts, e = selfPorts(r.Ports); e != nil {
			return nil, e
		}
		match := false
		for _, x := range p.Ports {
			for _, y := range p.NarrowPorts {
				if x.First <= y.Last && y.First <= x.Last {
					match = true
				}
			}
		}
		if !match {
			return nil, problem(422, "模板和账户允许的目标端口没有交集")
		}
	}
	if len(p.Ranges) > 0 && len(p.Narrow) > 0 {
		match := false
		for _, x := range p.Ranges {
			if slices.ContainsFunc(p.Narrow, x.Overlaps) {
				match = true
			}
		}
		if !match {
			return nil, problem(422, "模板和账户允许的目标网段没有交集")
		}
	}
	for _, raw := range g.Domains {
		value, e := spec.SelfDomain(raw)
		if e != nil || slices.Contains(p.Domains, value) {
			return nil, problem(422, "域名授权需填写具体域名，自动包含其子域名，不接受通配符或重复项")
		}
		p.Domains = append(p.Domains, value)
	}
	if e = p.Validate(); e != nil {
		return nil, problem(422, "目标限制不完整或超出安全范围")
	}
	return p, nil
}

func (g selfGrant) validate(c spec.Catalog) error {
	if x := g.IX; x != nil && (x.MaxIPs < 1 || x.MaxIPs > 32 || x.ChangeSeconds < 0 || x.ChangeSeconds > 2592000 || g.mode() != "custom" || g.AllowProxy) {
		return problem(422, "纯 IX 需自定义落地、1–32 个前置 IP、0–2592000 秒换绑间隔，且不能覆盖 PROXY 协议")
	}
	if g.Limit < 0 || g.Limit > 5000 || g.First < 1 || g.First > g.Last || g.Last > 65535 || len(g.Templates) == 0 || len(g.Templates) > 128 ||
		len(g.Destinations) > 512 || !g.manual() && !g.Auto && !g.Random || g.Random && g.DestinationMode == "" {
		return problem(422, "请核对规则上限、可用模板、入口端口范围和选号方式")
	}
	if g.mode() != "fixed" && g.mode() != "custom" && g.mode() != "both" || g.mode() == "custom" && len(g.Destinations) > 0 ||
		g.mode() != "custom" && len(g.Destinations) == 0 {
		return problem(422, "固定和混合模式需要落地选项，仅自定义模式不接受固定落地")
	}
	if g.mode() == "fixed" && (g.AddressMode != "" || g.TargetGroup != "" || g.TargetPorts != "" || len(g.Addresses)+len(g.Domains) > 0 || g.MaxTargets > 1) {
		return problem(422, "固定模式不接受自定义目标策略")
	}
	if g.TargetGroup != "" && !slices.ContainsFunc(c.AccessGroups, func(v spec.AccessGroup) bool { return v.ID == g.TargetGroup }) {
		return problem(422, "请先选择已有的落地访问规则组")
	}
	if !selfProtocols(g.Protocols) || g.DestinationMode != "" && len(g.Protocols) == 0 || g.MaxTargets < 0 || g.MaxTargets > 11 || min(g.Up, g.Down) < 0 || max(g.Up, g.Down) > 1000000 {
		return problem(422, "请核对允许协议、目标数量和限速")
	}
	if g.expired() {
		return problem(422, "授权到期时间须为未来的带时区时间")
	}
	if g.Limits != nil && g.Limits.RateShares != 0 {
		return problem(422, "入口份数由规划自动计算")
	}
	if g.Limits != nil && g.Limits.Bonus != nil {
		return problem(422, "不得在手动授权中预置签到批次")
	}
	if err := g.Limits.Validate(); err != nil {
		return problem(422, err.Error())
	}
	if g.Limits != nil && g.Limits.ExpiresAt != "" {
		return problem(422, "有效期请在授权中单独填写")
	}
	seen := map[string]bool{}
	for _, r := range g.Restrictions {
		if seen[r.Template] || !slices.ContainsFunc(g.Templates, func(o selfOption) bool { return o.ID == r.Template }) || !selfProtocols(r.Protocols) ||
			g.mode() == "fixed" && (len(r.Addresses) > 0 || r.Ports != "") {
			return problem(422, "模板附加限制无效或重复")
		}
		seen[r.Template] = true
	}
	for _, o := range g.Templates {
		i := slices.IndexFunc(c.Templates, func(t spec.Template) bool { return t.ID == o.ID })
		if i < 0 {
			return problem(422, "模板已移除")
		}
		t := c.Templates[i]
		if g.IX != nil && !planner.IXTemplate(t) {
			return problem(422, "纯 IX 请选择开启计量、使用静态来源列表的内置直连模板")
		}
		if len(g.protocols(t)) == 0 {
			return problem(422, "模板与允许协议没有交集")
		}
		if g.mode() == "fixed" {
			for _, path := range t.Paths {
				if path.Mapping == "" {
					continue
				}
				idx := slices.IndexFunc(c.Mappings, func(m spec.Mapping) bool { return m.ID == path.Mapping && m.Confirmed })
				if idx < 0 {
					return problem(422, "请先核对并确认商家映射")
				}
				for _, item := range g.Destinations {
					if !slices.ContainsFunc(c.Destinations, func(d spec.Destination) bool { return d.ID == item.ID && d.Target == c.Mappings[idx].Target }) {
						return problem(422, "固定落地必须与商家映射完全一致")
					}
				}
			}
		}
		if g.Limits != nil && (g.Limits.QuotaBytes > 0 || g.Limits.TriggerMbps > 0) && !t.Meter {
			return problem(422, "授权共享流量要求模板启用入口计量")
		}
		if g.mode() != "fixed" {
			if _, e := g.policy(o.ID); e != nil {
				return e
			}
			if err := planner.SelfTemplateSupport(t, len(g.Domains) > 0 || g.TargetGroup != "", g.MaxTargets > 1); err != nil {
				return problem(422, err.Error())
			}
		}
		if (g.ExpiresAt != "" || g.Limits != nil || g.Up != 0 || g.Down != 0) && (t.Driver == "iptables" || t.Driver == "nftables") {
			return problem(422, "内核 NAT 无法承诺离线到期、速率和额度")
		}
		if g.AllowProxy && (t.Driver == "iptables" || t.Driver == "nftables" || t.Driver == "external" || !slices.Contains(g.protocols(t), "tcp")) {
			return problem(422, "PROXY 发送授权要求支持 TCP 的用户态转发资源")
		}
	}
	if selfBinding(c, g) == "" {
		return problem(422, "授权选项已失效或缺少公开别名")
	}
	return nil
}

func selfRuleAllowed(c spec.Catalog, g selfGrant, v spec.Service) bool {
	if !selfAllowed(g, v) {
		return false
	}
	t := slices.IndexFunc(c.Templates, func(t spec.Template) bool { return t.ID == v.TemplateID })
	if t < 0 {
		return false
	}
	proto := c.Templates[t].Protocol
	if v.Self != nil && v.Self.Protocol != "" {
		proto = v.Self.Protocol
	}
	if !slices.Contains(g.protocols(c.Templates[t]), proto) {
		return false
	}
	if v.DestinationID != "" {
		return v.Self == nil || v.Self.Mode == "fixed"
	}
	if v.Self == nil || v.Self.Mode != "custom" || v.Self.Policy == nil {
		return false
	}
	p, e := g.policy(v.TemplateID)
	if e != nil {
		return false
	}
	p.Protected = planner.SelfProtectedHosts(c)
	if p.CheckAddress(v.Target) != nil {
		return false
	}
	if v.Targets != nil {
		if len(v.Targets.Addresses) > g.MaxTargets {
			return false
		}
		for _, value := range v.Targets.Addresses {
			if p.CheckAddress(value) != nil {
				return false
			}
		}
	}
	return true
}

func selfTestAllowed(tx *sql.Tx, account string, service spec.Service, independent bool) bool {
	rec, e := selfLoad(tx, account)
	if e != nil || !rec.owns(account, service) || service.Disabled {
		return false
	}
	src := rec.source(selfSourceID(service))
	if independent && !src.Grant.AllowLookingGlass || !independent && !src.Grant.AllowTest {
		return false
	}
	cur, e := current(tx)
	if e != nil || !src.usable(cur.Catalog) {
		return false
	}
	return slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool {
		return v.ID == service.ID && v.Owner == service.Owner && v.Target == service.Target && v.Port == service.Port && !v.Disabled && !selfIndependentExpired(v) &&
			selfSourceID(v) == src.ID && selfRuleAllowed(cur.Catalog, src.Grant, v)
	})
}

func selfLiveAccess(db persist.DB, account, id string) (spec.Service, error) {
	rec, err := selfLoad(db, account)
	if err != nil {
		return spec.Service{}, err
	}
	cur, err := current(db)
	if err != nil {
		return spec.Service{}, err
	}
	for _, v := range cur.Catalog.Services {
		if v.ID == id && selfLiveAllowed(cur.Catalog, rec, account, v) {
			return v, nil
		}
	}
	return spec.Service{}, problem(404, "规则不存在或当前不可订阅")
}

func selfDisplayTarget(raw string) selfTarget {
	host, value, _ := net.SplitHostPort(raw)
	port, _ := strconv.Atoi(value)
	return selfTarget{Host: host, Port: port}
}

// Callers doing a batched portal read obtain v from the same catalog.
func selfLiveAllowed(cur spec.Catalog, rec selfRecord, account string, v spec.Service) bool {
	if !rec.owns(account, v) || selfIndependentExpired(v) {
		return false
	}
	source := rec.source(selfSourceID(v))
	return source.usable(cur) && selfRuleAllowed(cur, source.Grant, v)
}
