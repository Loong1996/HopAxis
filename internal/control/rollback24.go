package control

import (
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func pre24Rollback(db persist.DB) error {
	if err := guardBatchRollback(db); err != nil {
		return err
	}
	staff, err := readStaff(db)
	if err != nil {
		return err
	}
	for _, a := range staff {
		if a.Profile.Customer != "" {
			return problem(409, "旧版不能校验关联客户，请先撤销相应管理身份")
		}
	}
	groups, err := readForwardBook(db)
	if err != nil {
		return err
	}
	if len(groups.Groups) > 0 {
		return problem(409, "请先迁移或移除转发组，旧控制器无法维护子规则")
	}
	if err := commercePre24Rollback(db); err != nil {
		return err
	}
	accounts, e := accountLimitRules(db)
	if e != nil {
		return e
	}
	for _, r := range accounts {
		if r.Enabled && (r.restricted() || r.AccountThresholds != (spec.AccountThresholds{}) || r.OverMbps != 0 || r.Cooldown != 0 || r.DisplayCycle != "" || r.AllowReset) {
			return problem(409, "旧版无法执行新的账户权限、速率或计量策略，请先核对并解除")
		}
	}
	cur, e := current(db)
	if e != nil {
		return e
	}
	if len(cur.Catalog.AccessGroups) > 0 {
		return problem(409, accessRollbackWarning)
	}
	if slices.ContainsFunc(cur.Catalog.Nodes, func(n spec.Node) bool { return n.Limits.ExtendedFilter() }) || slices.ContainsFunc(cur.Catalog.Services, func(s spec.Service) bool {
		return productRate24(s.Limits) || s.Targets.Timed() || s.ListenFamily != "" || s.TargetFamily != ""
	}) || slices.ContainsFunc(cur.Plan.Listeners, spec.Listener.Requires24) || slices.ContainsFunc(cur.Catalog.Templates, func(t spec.Template) bool {
		return t.Policy != nil && (t.Policy.PublishPrivate || t.Driver == "fxp-v2udp" && t.Policy.Strategy == "reverse") || t.WireGuard != "" && spec.FXPDriver(t.Driver) || t.FXPV3Options != nil || (t.Driver == "fxp-v3" || t.Driver == "fxp-v1") && (t.Policy != nil || slices.ContainsFunc(t.Paths, func(p spec.Path) bool { return len(p.Hops) > 1 })) || spec.ManagedNAT(t.Driver) || t.ListenFamily != "" || t.TargetFamily != "" || t.Driver == "socat" && t.Protocol != "tcp"
	}) {
		return problem(409, "请先迁移旧节点不支持的转发设置并核对回执")
	}
	policy, e := loadTargetPolicy(db)
	if e != nil {
		return e
	}
	if len(policy.DisabledMethods) > 0 {
		return problem(409, "存在全局停用的转发方式，旧版本无法执行该策略")
	}
	rules, e := list[dnsState](db, "SELECT body FROM ddns")
	if e != nil {
		return e
	}
	for _, x := range rules {
		r := x.Rule
		if r.Enabled && (r.AddressOnly || r.Line != "" || r.LineID != "" || r.TTL != 0) {
			return problem(409, "请先停用含独立地址、解析线路或自定义 TTL 的 DNS 任务，旧版本可能改写其他记录")
		}
	}
	return nil
}

func productRate24(l *spec.ServiceLimits) bool {
	return l != nil && l.ProductRate != (spec.ProductRate{})
}
func grantRequires24(g selfGrant) bool {
	return g.Limit == 0 || g.Random || g.TargetGroup != "" || productRate24(g.Limits)
}

// A replacement node can have fewer features than the one that originally
// passed deployment preflight. Do not send it a policy it would ignore.
// Returning an empty target still lets the peer finish feature negotiation.
func canReplay24(a spec.Assignment, caps []string) bool {
	have := func(feature string) bool { return feature == "" || slices.Contains(caps, feature) }
	for _, l := range a.Listeners {
		if l.Native.HasVendor() && !have(spec.VendorExitFeature) {
			return false
		}
		if l.Native != nil && (!have(spec.NativeExitFeature) || !have("dispatch-v1")) {
			return false
		}
		if l.UsesMeterCredit() && (!have(spec.ContinuityFeature) || !have(spec.SharedFeature)) {
			return false
		}
		if !l.Requires24() {
			continue
		}
		if (l.DrainService != "" || l.Targets.Timed()) && !have(spec.TargetProbeFeature) ||
			l.HasFamily() && !have(spec.AddressFamilyFeature) ||
			l.Driver == "socat" && l.Protocol != "tcp" && !have(spec.SocatUDPFeature) ||
			spec.ManagedNAT(l.Driver) && !have(l.Driver) ||
			l.NodeLimits.ExtendedFilter() && (!have(spec.ResponseFilterFeature) || !have(spec.FilterFeature)) ||
			l.ReverseFXP() && (!have(spec.FXPReverseFeature) || !have("fxp-v2udp")) ||
			l.PrivateFXP() && !have(spec.FXPWGFeature) || !have(l.FXPRouteCapability()) ||
			l.FXP != nil && l.FXP.V3Options != nil && !have(spec.FXPOptionsFeature) ||
			l.UsesProductRate() && !have(spec.AccountPolicyFeature) {
			return false
		}
	}
	return true
}
