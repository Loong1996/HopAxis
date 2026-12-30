package control

import (
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"slices"
)

func pre24Rollback(db persist.DB) error {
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
	cur, e := current(db)
	if e != nil {
		return e
	}
	if len(cur.Catalog.AccessGroups) > 0 {
		return problem(409, accessRollbackWarning)
	}
	if slices.ContainsFunc(cur.Catalog.Services, func(s spec.Service) bool { return s.Targets.Timed() || s.ListenFamily != "" || s.TargetFamily != "" }) || slices.ContainsFunc(cur.Plan.Listeners, spec.Listener.Requires24) || slices.ContainsFunc(cur.Catalog.Templates, func(t spec.Template) bool {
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
