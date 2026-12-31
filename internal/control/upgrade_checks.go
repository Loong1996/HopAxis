package control

import (
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// These hooks are installed at program initialization. They are read-only,
// offline, and rerun on the writer snapshot immediately before switch-over.
type rollbackCheck func(persist.DB) ([]string, error)

var rollbackChecks = map[string]rollbackCheck{}

func registerRollbackCheck(name string, check rollbackCheck) {
	if name == "" || check == nil || rollbackChecks[name] != nil {
		panic("invalid rollback check registration")
	}
	rollbackChecks[name] = check
}
func RollbackWarnings(db persist.DB) ([]string, error) {
	result := []string{}
	for _, name := range slices.Sorted(maps.Keys(rollbackChecks)) {
		rows, err := rollbackChecks[name](db)
		if err != nil {
			return nil, err
		}
		result = append(result, rows...)
	}
	return result, nil
}

const ixRollbackWarning = "旧版无法维护域名中转白名单，请先在相应上游节点固定出站源 IP 或移除这些路径"

func ixDowngrade(cur snapshot, target string) string {
	for _, n := range cur.Catalog.Nodes {
		if n.IXProbePort != 0 {
			return "旧版无法预留中转核验端口，请先清除指定端口"
		}
	}
	for k, e := range planner.AutomaticIX(cur.Catalog) {
		ips := cur.Plan.IXSources[k]
		if ixNumber(e.Domain) {
			if len(ips) > 0 && (len(ips) != 1 || ips[0] != e.Domain) {
				return "旧版无法维护纯 IP 的 NAT 来源，请先固定出站源 IP"
			}
		} else if target != "v2.8.0" && !updatecenter.Newer(target, "v2.8.0") || len(ips) > 64+spec.IXSamples {
			return ixRollbackWarning
		}
	}
	return ""
}

func guardRollback(db persist.DB, target string) error {
	if target != "v2.9.0" && !updatecenter.Newer(target, "v2.9.0") {
		cur, err := current(db)
		if err != nil {
			return err
		}
		if warn := ixDowngrade(cur, target); warn != "" {
			return problem(409, warn)
		}
	}
	if target != pasteMin && !updatecenter.Newer(target, pasteMin) {
		if err := guardChannelRollback(db); err != nil {
			return err
		}
	}
	if target != spec.ContinuityVersion && !updatecenter.Newer(target, spec.ContinuityVersion) {
		pools, err := meterPools(db)
		if err != nil {
			return err
		}
		if len(pools) > 0 {
			return problem(409, "请先结清并收回所有按量离线额度")
		}
		// An older writer could sell a protected plan without its reserve,
		// or re-debit a grant after an administrator waived late usage.
		grants, e := meteredLoad(db)
		if e != nil {
			return e
		}
		book, e := selfBillingBook(db)
		if e != nil {
			return e
		}
		for _, offer := range book.Offers {
			if offer.Product.Enabled && offer.Product.ReserveCents > 0 {
				return problem(409, "旧版无法执行按量预留，请先下架使用预留的自助按量产品")
			}
		}
		for _, g := range grants {
			if g.WaivedAt != 0 {
				return problem(409, "旧版无法识别按量免补扣记录")
			}
		}
		for _, seat := range book.Seats {
			if seat.WaivedAt != 0 {
				return problem(409, "旧版无法识别按量免补扣记录")
			}
		}
		var c communicationConfig
		if err := tgLoad(db, communicationKey, &c); err != nil {
			return err
		}
		if len(c.Offline) > 0 {
			return problem(409, "请先恢复所有节点的默认失联策略和落盘周期，并等待节点确认")
		}
	}
	if target == "v2.4.0" || updatecenter.Newer(target, "v2.4.0") {
		return nil
	}
	if err := pre24Rollback(db); err != nil {
		return err
	}
	if updatecenter.Newer(target, "v2.2.0") {
		cur, e := current(db)
		if e != nil {
			return e
		}
		if len(cur.Catalog.AccessGroups) > 0 {
			return problem(409, accessRollbackWarning)
		}
		return nil
	}
	out, e := RollbackWarnings(db)
	if e != nil {
		return e
	}
	if len(out) > 0 {
		return problem(409, "旧版无法安全接管，请先处理以下项目。"+strings.Join(out, "。"))
	}
	return nil
}

const accessRollbackWarning = "旧版无法识别访问规则组，请迁移入口和自助落地授权，确认节点回执并移除规则组"

func routingRollbackWarnings(db persist.DB) ([]string, error) {
	var out []string
	cur, e := current(db)
	if e != nil {
		return nil, e
	}
	if len(cur.Catalog.AccessGroups) > 0 {
		out = append(out, accessRollbackWarning)
	}
	if warn := ixDowngrade(cur, ""); warn != "" {
		out = append(out, warn)
	}
	if slices.ContainsFunc(cur.Plan.Listeners, spec.Listener.UsesBonus) || slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool { return v.Limits != nil && v.Limits.Bonus != nil }) {
		out = append(out, "请先处理仍有独立赠量权益的线路")
	}
	if len(cur.Plan.ManagedWG) != 0 {
		out = append(out, "请先撤销托管专网并等待节点确认")
	}
	if slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool { return v.SharedQuota != nil || v.GrantQuota != nil }) {
		out = append(out, "请移除跨入口严格额度并等待下发")
	}
	for _, t := range cur.Catalog.Templates {
		if t.Policy != nil && (t.Policy.ReverseAddress != "" || t.Policy.ReversePort != 0 || t.Policy.Strategy == "reverse" && t.WireGuard != "" || spec.UsesSourceSelection(t.Policy.Strategy) || t.Driver != "gost") || t.Driver == "fxp-v2udp" && slices.ContainsFunc(t.Paths, func(p spec.Path) bool { return len(p.Hops) > 1 }) {
			out = append(out, "请先迁移多出口、反向或多跳新策略")
			break
		}
	}
	for _, n := range cur.Catalog.Nodes {
		if n.Limits.Filtering() {
			out = append(out, "请先撤销主机协议过滤")
			break
		}
	}
	groups, e := entryControl(db)
	if e != nil {
		return nil, e
	}
	for _, g := range groups {
		if g.Stop {
			out = append(out, "请先处理组停用中的线路，防止旧版误启")
			break
		}
	}
	rules, e := accountLimitRules(db)
	if e != nil {
		return nil, e
	}
	for _, r := range rules {
		if r.Enabled && r.admission() {
			out = append(out, "请先关闭账户入口 IP 或连接上限")
			break
		}
	}
	dispatch, e := loadDispatch(db)
	if e != nil {
		return nil, e
	}
	for _, r := range dispatch {
		if dispatchLegacyRisk(r, time.Now()) {
			out = append(out, "请先解除入口调度、按网卡计量或本期用量校正的调度策略")
			break
		}
	}
	return out, nil
}
func init() {
	registerRollbackCheck("routing", routingRollbackWarnings)
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /updates/compatibility", func(r *http.Request) (any, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			issues, e := RollbackWarnings(s.db)
			return map[string]any{"target": "v2.2.0", "blocking": issues}, e
		})
	}})
}
