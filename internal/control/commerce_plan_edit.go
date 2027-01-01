package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type planEdit struct {
	Key      string       `json:"key"`
	Revision int64        `json:"revision"`
	Plan     commercePlan `json:"plan"`
	Mode     string       `json:"mode"`
	Preview  string       `json:"preview,omitempty"`
	Confirm  bool         `json:"confirm,omitempty"`
	Impact   bool         `json:"confirm_impact,omitempty"`
	Ports    bool         `json:"confirm_ports,omitempty"`
}
type editPreview struct {
	Proof    string       `json:"preview,omitempty"`
	Current  commercePlan `json:"current"`
	Next     commercePlan `json:"next"`
	Mode     string       `json:"mode"`
	Revision int64        `json:"revision"`
	Items    []editImpact `json:"items"`
	Codes    int          `json:"codes"`
	Mandates int          `json:"mandates"`
	Impact   bool         `json:"impact"`
	Ports    bool         `json:"ports"`
}
type planEndpoint struct {
	Rule     string `json:"rule"`
	Entry    string `json:"entry"`
	Port     int    `json:"port"`
	Endpoint string `json:"endpoint"`
}
type planContract struct {
	Version     int64              `json:"version"`
	Template    string             `json:"template,omitempty"`
	Destination string             `json:"destination,omitempty"`
	Self        *selfProduct       `json:"selfservice,omitempty"`
	Up          int                `json:"up"`
	Down        int                `json:"down"`
	Limits      spec.ServiceLimits `json:"limits"`
}

func (p commercePlan) contract() planContract {
	version := p.ResourceVersion
	if version == 0 {
		version = max(1, p.Revision)
	}
	return planContract{Version: version, Template: p.Template, Destination: p.Destination, Self: p.Self, Up: p.Up, Down: p.Down, Limits: p.Limits}
}
func (p commercePlan) contractHash() string {
	c := p.contract()
	c.Version = 0
	return paymentFingerprint([]any{c, p.Binding})
}

type editImpact struct {
	Account   string         `json:"account"`
	Service   string         `json:"service"`
	Version   string         `json:"subscription_version"`
	Expires   int64          `json:"expires"`
	Prior     planContract   `json:"prior"`
	Rules     []string       `json:"rules"`
	Paused    []string       `json:"paused"`
	Before    []planEndpoint `json:"before"`
	After     []planEndpoint `json:"after"`
	State     string         `json:"state"`
	Detail    string         `json:"detail,omitempty"`
	Signature string         `json:"signature"`
}
type preparedSync struct {
	old     commercePlan
	service spec.Service
	effect  editImpact
}

func planMembers(db persist.DB, plan string) ([]editImpact, error) {
	rows, e := db.Query("SELECT account,service,expires FROM commerce_subscriptions WHERE plan=? AND expires>0 ORDER BY account", plan)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var members []editImpact
	for rows.Next() {
		var v editImpact
		if e = rows.Scan(&v.Account, &v.Service, &v.Expires); e != nil {
			return nil, e
		}
		members = append(members, v)
	}
	return members, rows.Err()
}
func planPorts(p spec.Plan, rules []string) []planEndpoint {
	var ports []planEndpoint
	for _, r := range p.Routes {
		if slices.Contains(rules, r.ServiceID) {
			ports = append(ports, planEndpoint{Rule: r.ServiceID, Entry: r.Entry, Port: r.Port, Endpoint: r.Endpoint})
		}
	}
	return ports
}
func editRules(c spec.Catalog, sid string) ([]string, []string, string) {
	var ids, paused []string
	var values []spec.Service
	for _, s := range c.Services {
		if s.ID != sid && (s.Self == nil || s.Self.Source != sid) {
			continue
		}
		ids = append(ids, s.ID)
		if s.Disabled {
			paused = append(paused, s.ID)
		}
		values = append(values, s)
	}
	return ids, paused, paymentFingerprint(values)
}
func sameQuotaFormula(a, b spec.ServiceLimits) bool {
	canonical := func(c spec.ServiceLimits) spec.ServiceLimits {
		if c.Direction == "" {
			c.Direction = "total"
		}
		if c.Reset == "" {
			c.Reset = "never"
		}
		if c.Reset == "monthly" && c.ResetDay == 0 {
			c.ResetDay = 1
		}
		if c.MultiplierMilli == 0 {
			c.MultiplierMilli = 1000
		}
		c.ExpiresAt = ""
		c.ProductRate = spec.ProductRate{}
		c.QuotaBytes, c.MaxIPs, c.MaxConnections = 0, 0, 0
		return c
	}
	return canonical(a) == canonical(b)
}
func projectedService(svc spec.Service, old, next commercePlan, until int64) (spec.Service, error) {
	if svc.Limits == nil || svc.Disabled || svc.Limits.ExpiresAt != renewalExpiry(until) || svc.Limits.QuotaBytes < old.Limits.QuotaBytes || svc.UpMbps != old.Up/max(1, svc.Limits.RateShares) || svc.DownMbps != old.Down/max(1, svc.Limits.RateShares) {
		return svc, problem(409, "原订阅已暂停或与开通时配置不一致，请先核实")
	}
	current, expected := *svc.Limits, old.Limits
	current.Bonus = nil
	current.RateShares = 0
	extra := current.QuotaBytes - expected.QuotaBytes
	current.QuotaBytes, current.ExpiresAt = expected.QuotaBytes, ""
	if current != expected {
		return svc, problem(409, "该订阅有独立限制，未覆盖原配置")
	}
	if extra > 0 && (next.Limits.QuotaBytes == 0 || extra > maxPackQuota-next.Limits.QuotaBytes) {
		return svc, problem(409, "尚有本期加量，请在权益到期后重新核对")
	}
	if svc.DestinationID != next.Destination {
		svc.Target = ""
	}
	svc.TemplateID, svc.DestinationID = next.Template, next.Destination
	svc = applyFixedTerm(svc, next, until)
	svc.Limits.QuotaBytes += extra
	return svc, nil
}

// Inspect a single subscriber using the same planner and permissions as the
// worker. Include subscription and rule fingerprints in the signed preview,
// so a later customer edit cannot be overwritten by a stale background job.
func preparePlanChange(tx *sql.Tx, cur snapshot, before, next commercePlan, member editImpact, sync bool, now time.Time) (preparedSync, error) {
	var p preparedSync
	effect := &p.effect
	*effect = member
	sid, until, version, e := readSubscription(tx, member.Account, next.ID)
	if e != nil {
		return p, e
	}
	if sid == "" || until == 0 || sid != member.Service || until != member.Expires {
		return p, problem(409, "订阅已变化，请重新预览")
	}
	old, e := effectivePlan(tx, sid, before)
	if e != nil {
		return p, e
	}
	p.old = old
	effect.Version = version
	effect.Prior = old.contract()
	rules, paused, digest := editRules(cur.Catalog, sid)
	effect.Rules, effect.Paused = rules, paused
	effect.Before = planPorts(cur.Plan, rules)
	effect.After = effect.Before
	effect.Signature = paymentFingerprint([]any{version, digest, old.contractHash(), effect.Before})
	effect.State = "retained"
	if !sync {
		return p, nil
	}
	if until <= now.Unix() {
		effect.State = "expired"
		effect.Detail = "已过期，保留原权益快照，未延长期限"
		return p, nil
	}
	terms, e := loadIndividual(tx, sid)
	if e != nil {
		return p, e
	}
	if terms.Pinned {
		effect.State = "retained"
		effect.Detail = "本订阅已单独修改资源，保留独立合同。允许同步后可重新预览。"
		return p, nil
	}
	if old.contractHash() == next.contractHash() {
		effect.State = "unchanged"
		return p, nil
	}
	if ok, e := tgEnabled(tx, member.Account); e != nil {
		return p, e
	} else if !ok {
		return p, problem(409, "账户已禁用，保留原权益")
	}
	if old.Limits.QuotaBytes > 0 && next.Limits.QuotaBytes > 0 && !sameQuotaFormula(old.Limits, next.Limits) {
		return p, problem(409, "统计口径或重置周期已改变，请在原周期结束后迁移，不能重算已使用流量")
	}
	if e = availableSubscription(tx, member.Account, next.ID); e != nil {
		return p, e
	}
	o := commerceOrder{ID: identity.Hash("plan-preview/" + member.Account + "/" + sid), Kind: "sync", Plan: next.ID, Service: sid, Account: member.Account, Expires: until}
	svc, e := subscriptionService(tx, cur, old, member.Account, sid, until, "sync")
	if e != nil {
		return p, e
	}
	if svc.Limits != nil && svc.Limits.Bonus != nil && svc.Limits.Bonus.Next(now.Unix()) != 0 && next.Limits.QuotaBytes == 0 {
		return p, problem(409, "仍有未到期赠量，请先保留原有额度")
	}
	var c spec.Catalog
	var planned spec.Plan
	if old.Self != nil {
		if svc.Limits != nil && svc.Limits.QuotaBytes > old.Limits.QuotaBytes && next.Limits.QuotaBytes == 0 {
			return p, problem(409, "尚有本期加量，请在加量失效后调整")
		}
		c, e = selfProductSync(tx, old, next, member.Account, sid, cur)
		if e == nil {
			planned, _, e = selfProductPreflight(tx, next, o, cur, c)
		}
	} else {
		if svc, e = projectedService(svc, old, next, until); e == nil {
			c, planned, _, e = fixedSubscriptionPlan(tx, cur, o, svc)
		}
	}
	if e != nil {
		return p, e
	}
	if e = checkEntryGuards(tx, cur, snapshot{Catalog: c, Plan: planned}); e != nil {
		return p, e
	}
	if e = checkSharedPlan(tx, planned); e != nil {
		return p, e
	}
	ids, stops, target := editRules(c, sid)
	if !slices.Equal(rules, ids) {
		return p, problem(409, "规则归属冲突，请先核实原授权")
	}
	for _, id := range paused {
		if !slices.Contains(stops, id) {
			return p, problem(409, "同步会重新打开暂停规则，请先单独核对")
		}
	}
	effect.After = planPorts(planned, rules)
	if old.Self == nil && old.Limits.QuotaBytes > 0 && next.Limits.QuotaBytes > 0 {
		for _, ep := range effect.Before {
			if !slices.ContainsFunc(effect.After, func(t planEndpoint) bool { return t.Entry == ep.Entry }) {
				return p, problem(409, "迁移带额度的入口会改变计量归属，请先保留原入口并核对已用流量")
			}
		}
	}
	effect.Paused = stops
	p.service = svc
	effect.Signature = paymentFingerprint([]any{effect.Signature, target, effect.After, next.contractHash()})
	effect.State = "queued"
	return p, nil
}

func activePlanVouchers(tx *sql.Tx, p commercePlan, now int64) (int, error) {
	rows, e := tx.Query("SELECT id FROM commerce_codes WHERE remaining>0 AND expires>?", now)
	if e != nil {
		return 0, e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return 0, e
		}
		ids = append(ids, id)
	}
	if e = rows.Err(); e != nil {
		return 0, e
	}
	count := 0
	for _, id := range ids {
		policy, e := loadVoucher(tx, id)
		if e != nil {
			return 0, e
		}
		if policy.Plan == p.ID && policy.Version == p.Revision {
			count++
		}
	}
	return count, nil
}

func planEditPreview(tx *sql.Tx, id string, in planEdit, now time.Time) (editPreview, error) {
	var out editPreview
	if id != in.Plan.ID || !commerceKey.MatchString(in.Key) || !commerceKey.MatchString(id) || in.Mode != "future" && in.Mode != "sync" {
		return out, problem(422, "请提交有效的套餐、编辑范围和请求编号")
	}
	old, e := salePlan(tx, id)
	if e != nil {
		return out, e
	}
	cur, e := current(tx)
	if e != nil {
		return out, e
	}
	if e = tx.QueryRow("SELECT enabled FROM commerce_plans WHERE id=?", id).Scan(&old.Enabled); e != nil {
		return out, e
	}
	if old.Revision != in.Plan.Revision || cur.Revision != in.Revision {
		return out, problem(409, "套餐或资源目录已更新，请刷新预览")
	}
	next := in.Plan
	next.Periods = slices.Clone(in.Plan.Periods) // Keep the original request digest stable on replay.
	if (old.Self == nil) != (next.Self == nil) || old.Self != nil && (old.Self.Grant.IX == nil) != (next.Self.Grant.IX == nil) {
		return out, problem(422, "已发布套餐不能切换固定、自助或纯 IX 类型")
	}
	if old.Stock != next.Stock || (old.cumulative() || next.cumulative()) && old.StockMode != next.StockMode {
		return out, problem(409, "库存已更新或计数方式不一致，请单独补货")
	}
	if in.Plan.Binding != "" && in.Plan.Binding != old.Binding {
		return out, problem(422, "请按当前目录选择资源")
	}
	next.Enabled, next.StockMode, next.ResourceVersion = old.Enabled, old.StockMode, 0
	// v2.2.0 omitted revision on an untouched listing. Treat it as the
	// original version so the very first edit already requires a fresh
	// confirmation from older clients, including gifts and renewals.
	next.Revision = max(1, old.Revision) + 1
	if e = next.prepare(cur.Catalog); e != nil {
		return out, e
	}
	var outstanding int
	if e = tx.QueryRow("SELECT count(*) FROM commerce_orders WHERE plan=? AND state IN ('pending','awaiting')", id).Scan(&outstanding); e != nil {
		return out, e
	}
	if outstanding > 0 {
		return out, problem(409, "请先等待本套餐的待支付或下发订单处理完毕")
	}
	if enabled, e := commercePlanMetered(tx, id); e != nil {
		return out, e
	} else if enabled && old.contractHash() != next.contractHash() {
		return out, problem(409, "请先结清本套餐的按量服务并关闭按量计费，再调整资源")
	}
	queue, e := readPlanQueue(tx)
	if e != nil {
		return out, e
	}
	if queue.Active[id] != "" {
		return out, problem(409, "此套餐尚有存量同步，请先核对进度")
	}
	out = editPreview{Current: old, Next: next, Mode: in.Mode, Revision: cur.Revision, Items: []editImpact{}}
	members, e := planMembers(tx, id)
	if e != nil {
		return out, e
	}
	for _, item := range members {
		prepared, err := preparePlanChange(tx, cur, old, next, item, in.Mode == "sync", now)
		row := prepared.effect
		if err != nil {
			var issue *fail
			if !errors.As(err, &issue) || issue.code >= 500 {
				return out, err
			}
			row.State, row.Detail = "blocked", issue.msg
		}
		if row.State == "queued" || row.State == "blocked" {
			out.Impact = true
		}
		if !slices.Equal(row.Before, row.After) {
			out.Ports = true
		}
		out.Items = append(out.Items, row)
	}
	out.Codes, e = activePlanVouchers(tx, old, now.Unix())
	if e != nil {
		return out, e
	}
	if next.Price != old.Price || next.Days != old.Days {
		book, e := loadRenewalBook(tx)
		if e != nil {
			return out, e
		}
		for _, choice := range book.Choices {
			if choice.Plan == id {
				out.Mandates++
			}
		}
	}
	if out.Mandates > 0 || out.Codes > 0 {
		out.Impact = true
	}
	return out, nil
}
func commercePlanMetered(tx *sql.Tx, id string) (bool, error) {
	if commerceMeteredEnabled == nil {
		return false, nil
	}
	return commerceMeteredEnabled(tx, id)
}
func resetPlanMandates(tx *sql.Tx, id string) error {
	b, e := loadRenewalBook(tx)
	if e != nil {
		return e
	}
	for key, c := range b.Choices {
		if c.Plan == id {
			delete(b.Choices, key)
		}
	}
	return persist.Save(tx, renewalBookKey, b)
}

func (s *Server) editPlan(r *http.Request, apply bool) (any, error) {
	var in planEdit
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	id, session := r.PathValue("id"), sshSession(r)
	if session == "" {
		return nil, problem(401, "管理员会话已失效")
	}
	if apply && (!in.Confirm || !commerceKey.MatchString(in.Preview)) {
		return nil, problem(400, "请先预览并确认套餐变更")
	}
	if !apply && !s.portalAuth.allow("commerce/plan/"+session, 30, time.Minute) {
		return nil, problem(429, "预览过于频繁，请稍后再试")
	}
	var result any
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.db.Update(func(tx *sql.Tx) error {
		key := identity.Hash("edit/" + session + "/" + in.Key)
		if apply {
			var prior planBatch
			if e := persist.Load(tx, planBatchKey(key), &prior); e == nil {
				if prior.Plan != id || prior.Digest != paymentFingerprint(in) {
					return problem(409, "此请求已用于其他版本")
				}
				result = prior.Info
				return nil
			} else if !errors.Is(e, sql.ErrNoRows) {
				return e
			}
		}
		now := time.Now().UTC()
		out, e := planEditPreview(tx, id, in, now)
		if e != nil {
			return e
		}
		digest := paymentFingerprint([]any{in.Key, out})
		if !apply {
			out.Proof = identity.Random()
			result = out
			return s.portalAuth.issue("plan/"+out.Proof, portalProof{Purpose: "plan", Browser: session, Digest: digest, Expires: now.Add(5 * time.Minute).Unix()})
		}
		approval, ok := s.portalAuth.lookup("plan/"+in.Preview, false)
		if !ok || approval.Purpose != "plan" || approval.Browser != session || approval.Digest != digest {
			return problem(409, "预览已过期或影响范围有变化，请重新核对")
		}
		if out.Impact && !in.Impact || out.Ports && !in.Ports {
			return problem(400, "请明确确认受影响的权益和端口变化")
		}
		if out.Mandates > 0 {
			if e = resetPlanMandates(tx, id); e != nil {
				return e
			}
		}
		body, e := json.Marshal(out.Next)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("UPDATE commerce_plans SET body=? WHERE id=?", body, id); e != nil {
			return e
		}
		batch, e := startPlanBatch(tx, key, out, in, now)
		if e != nil {
			return e
		}
		result = batch
		return audit(tx, "admin", "plan_edit", fmt.Sprintf("%s/v%d/%s/%s", id, out.Next.Revision, in.Mode, key))
	})
	if e == nil && apply {
		s.portalAuth.lookup("plan/"+in.Preview, true)
	}
	return result, e
}
