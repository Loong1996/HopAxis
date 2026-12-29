package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type commercePlan struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Template    string             `json:"template,omitempty"`
	Destination string             `json:"destination,omitempty"`
	Days        int                `json:"days"`
	Price       int64              `json:"price"`
	Periods     []commercePeriod   `json:"periods,omitempty"`
	MaxQuantity int                `json:"max_quantity,omitempty"`
	Up          int                `json:"up"`
	Down        int                `json:"down"`
	Stock       int                `json:"stock"`
	StockMode   string             `json:"stock_mode,omitempty"`
	Public      bool               `json:"public"`
	Limits      spec.ServiceLimits `json:"limits"`
	Binding     string             `json:"binding,omitempty"`
	Enabled     bool               `json:"enabled"`
}

// Days and Price remain the default period, including for existing clients,
// gifts and automatic renewal mandates. Extra periods are manual purchases.
type commercePeriod struct {
	Days  int    `json:"days"`
	Price *int64 `json:"price"` // An omitted price must not create a free period.
}

func (plan commercePlan) validatePeriods() error {
	if len(plan.Periods) > 12 || plan.MaxQuantity < 0 || plan.MaxQuantity > 3650 {
		return problem(422, "最多设置 12 个附加周期，每单最多购买 3650 期")
	}
	seen := map[int]bool{plan.Days: true}
	for _, period := range plan.Periods {
		if seen[period.Days] || period.Days < 1 || period.Days > 3650 || period.Price == nil || *period.Price < 0 || *period.Price > commerceMaxCents {
			return problem(422, "周期天数须为 1–3650 且不重复，请核对各期售价")
		}
		seen[period.Days] = true
	}
	return nil
}

// Only the complete absence of a selection means a legacy purchase.
type commerceSelection struct {
	PeriodDays *int   `json:"period_days,omitempty"`
	Quantity   *int   `json:"quantity,omitempty"`
	UnitPrice  *int64 `json:"unit_price,omitempty"`
}

type commerceTerm struct {
	PeriodDays int   `json:"period_days"`
	Quantity   int   `json:"quantity"`
	UnitPrice  int64 `json:"unit_price"`
	Days       int   `json:"days"`
	Subtotal   int64 `json:"subtotal"`
}

func (plan commercePlan) term(s commerceSelection) (*commerceTerm, error) {
	days, quantity, price := plan.Days, 1, plan.Price
	if s != (commerceSelection{}) {
		if s.PeriodDays == nil || s.Quantity == nil || s.UnitPrice == nil {
			return nil, problem(422, "请同时确认周期天数、购买数量和单价")
		}
		days, quantity = *s.PeriodDays, *s.Quantity
		if days != plan.Days {
			i := slices.IndexFunc(plan.Periods, func(v commercePeriod) bool { return v.Days == days })
			if i < 0 || plan.Periods[i].Price == nil {
				return nil, problem(422, "该套餐不提供此周期")
			}
			price = *plan.Periods[i].Price
		}
		if price != *s.UnitPrice {
			return nil, problem(409, "套餐单价已变更，请刷新后重新确认")
		}
	}
	if quantity < 1 || quantity > max(1, plan.MaxQuantity) || quantity > 3650 || days < 1 || days > 3650 {
		return nil, problem(422, "购买数量或周期超出套餐范围")
	}
	if price < 0 || price > commerceMaxCents/int64(quantity) {
		return nil, problem(422, "订单总价超出允许范围")
	}
	return &commerceTerm{PeriodDays: days, Quantity: quantity, UnitPrice: price, Days: days * quantity, Subtotal: price * int64(quantity)}, nil
}

// Freeze the operator-authorized routes. An edit to a destination, mapping,
// upstream ACL or drivers must never silently enlarge a product's scope.
func commerceBinding(c spec.Catalog, p commercePlan) (string, error) {
	var tpl spec.Template
	var target spec.Destination
	for _, v := range c.Templates {
		if v.ID == p.Template {
			tpl = v
			break
		}
	}
	for _, v := range c.Destinations {
		if v.ID == p.Destination {
			target = v
			break
		}
	}
	if target.ID == "" || tpl.ID == "" || tpl.Driver == "nftables" || tpl.Driver == "iptables" {
		return "", problem(422, "请选择支持期限控制的有效模板和固定落地资源")
	}
	nodes := map[string]spec.Node{}
	for _, n := range c.Nodes {
		nodes[n.ID] = n
	}
	mapping := map[string]spec.Mapping{}
	for _, m := range c.Mappings {
		mapping[m.ID] = m
	}
	parts := []any{tpl, target}
	for _, path := range tpl.Paths {
		if nodes[path.Entry].Pool == "" {
			return "", problem(422, "入口缺少可自动分配的端口池")
		}
		chain := append([]string{path.Entry}, path.Hops...)
		for _, candidates := range path.HopCandidates {
			chain = append(chain, candidates...)
		}
		if tpl.Policy != nil {
			chain = append(chain, tpl.Policy.Exits...)
		}
		for _, id := range chain {
			if n, ok := nodes[id]; ok {
				parts = append(parts, []any{n.ID, n.Address, n.Bind, n.EgressIP, n.ReachableFrom, n.NAT})
			} else {
				return "", problem(422, "模板引用了未登记的节点")
			}
		}
		if path.Mapping != "" {
			m := mapping[path.Mapping]
			if !m.Confirmed || m.Target != target.Target {
				return "", problem(422, "商家映射与指定落地不匹配")
			}
			parts = append(parts, m)
		}
	}
	b, e := json.Marshal(parts)
	return identity.Hash(string(b)), e
}
func commerceOffer(tx *sql.Tx, p commercePlan) (any, error) {
	if err := p.validatePeriods(); err != nil {
		return nil, err
	}
	if p.StockMode != "" && p.StockMode != "active" && p.StockMode != "sold" {
		return nil, problem(422, "请选择按在用订阅或累计售出限制库存")
	}
	if !commerceText(p.Name, 56) || p.Price < 0 || p.Price > commerceMaxCents || p.Days < 1 || p.Days > 3650 || p.Stock < 0 || p.Stock > p.maxStock() || min(p.Up, p.Down) < 0 || max(p.Up, p.Down) > 1000000 || p.Limits.ExpiresAt != "" {
		return nil, problem(422, "请检查套餐名称、价格、天数、库存和限速")
	}
	if err := p.Limits.Validate(); err != nil {
		return nil, problem(422, err.Error())
	}
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	if p.Binding, e = commerceBinding(cur.Catalog, p); e != nil {
		return nil, e
	}
	p.ID = identity.Random()
	p.Enabled = true
	if p.StockMode == "sold" {
		if e = persist.Save(tx, soldKey(p.ID), soldInventory{}); e != nil {
			return nil, e
		}
	}
	b, e := json.Marshal(p)
	if e != nil {
		return nil, e
	}
	_, e = tx.Exec("INSERT INTO commerce_plans VALUES(?,1,?)", p.ID, b)
	return p, e
}

// The last successfully settled order also changes for a pack, which leaves
// expiry unchanged. Older stores have no stamp until their first new order.
func subscriptionVersion(sid string, expires int64, stamp []byte) string {
	if sid == "" {
		return "0"
	}
	return identity.Hash(sid + "/" + strconv.FormatInt(expires, 10) + "/" + string(stamp))
}

func readSubscription(tx *sql.Tx, user, plan string) (sid string, until int64, version string, err error) {
	var stamp []byte
	err = tx.QueryRow(`SELECT service,expires,v FROM commerce_subscriptions LEFT JOIN kv ON k='commerce-stamp/' || service WHERE account=? AND plan=?`, user, plan).Scan(&sid, &until, &stamp)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return sid, until, subscriptionVersion(sid, until, stamp), err
}

type commercePurchase struct {
	commerceSelection
	Version string `json:"subscription_version"`
	Plan    string `json:"plan"`
	Coupon  string `json:"coupon"`
	Key     string `json:"key"`
}
type commerceOrder struct {
	Term       *commerceTerm `json:"term,omitempty"`
	ID         string        `json:"id"`
	Account    string        `json:"account"`
	Plan       string        `json:"plan"`
	Service    string        `json:"-"`
	Kind       string        `json:"kind"`
	Charged    int64         `json:"charged"`
	Expires    int64         `json:"expires"`
	Created    int64         `json:"created"`
	State      string        `json:"state"`
	Commission int64         `json:"-"`
}

const commerceOrderFields = "id,account,plan,service,kind,charged,expires,created,state,commission"

func (o *commerceOrder) scan() []any {
	return []any{&o.ID, &o.Account, &o.Plan, &o.Service, &o.Kind, &o.Charged, &o.Expires, &o.Created, &o.State, &o.Commission}
}

func commerceLookupOrder(tx *sql.Tx, id string) (commerceOrder, string, error) {
	var o commerceOrder
	var digest string
	err := tx.QueryRow("SELECT digest,"+commerceOrderFields+" FROM commerce_orders WHERE id=?", id).Scan(append([]any{&digest}, o.scan()...)...)
	return o, digest, err
}

// required only validates nodes that need a new assignment. A renewal can
// change just the entry's expiry while relying on shared IX and standby exits.
// Check those listeners too, without scheduling unnecessary redeployments.
func commerceCheckPath(tx *sql.Tx, plan spec.Plan, service string, changed []string) error {
	used := map[string]bool{}
	for _, r := range plan.Routes {
		if r.ServiceID != service {
			continue
		}
		for _, id := range r.ListenerIDs {
			used[id] = true
		}
		for _, branch := range r.RelayPaths {
			for _, l := range branch.ListenerIDs {
				used[l] = true
			}
			for _, exit := range branch.Exits {
				used[exit.ListenerID] = true
			}
		}
		for _, exit := range r.Exits {
			used[exit.ListenerID] = true
		}
	}
	var unchanged spec.Plan
	for _, l := range plan.Listeners {
		if used[l.ID] && !slices.Contains(changed, l.NodeID) {
			unchanged.Listeners = append(unchanged.Listeners, l)
		}
	}
	_, err := required(tx, spec.Plan{}, unchanged)
	return err
}

// Buyers choose a published term and an optional coupon. The planner
// determines all ports, targets, protocols and ACLs.
func commercePurchaseTx(tx *sql.Tx, user string, p commercePurchase, kind string) (any, error) {
	return commerceOrderTx(tx, user, p, kind, renewalQuote{}, time.Now().UTC())
}

func commerceOrderTx(tx *sql.Tx, user string, p commercePurchase, kind string, quote renewalQuote, now time.Time) (any, error) {
	switch kind {
	case "purchase", "gift", "stop", "renew", "pack", "checkin":
	default:
		return nil, problem(400, "未知的订单类型")
	}
	if !commerceKey.MatchString(p.Key) || !commerceKey.MatchString(p.Plan) {
		return nil, problem(422, "请求标识或套餐无效")
	}
	if kind != "purchase" && p.commerceSelection != (commerceSelection{}) {
		return nil, problem(422, "只有手动购买可选择周期和数量")
	}
	ref := identity.Hash(kind + "/" + user + "/" + p.Key)
	var digest string
	if kind == "pack" || kind == "renew" {
		digest = quote.digest(p.Plan)
	} else {
		if p.Version == "" {
			return nil, problem(400, "请提交确认时的订阅版本 subscription_version")
		}
		if kind == "checkin" {
			digest = identity.Hash(quote.digest(p.Plan) + "/" + p.Version)
		} else if p.commerceSelection != (commerceSelection{}) {
			// Separate the new format from legacy keys and bind the exact
			// confirmed selection before any mutable state is checked.
			b, err := json.Marshal(p)
			if err != nil {
				return nil, err
			}
			digest = identity.Hash("term/" + string(b))
		} else {
			digest = identity.Hash(p.Plan + "/" + p.Version + "/" + p.Coupon)
		}
	}
	order, previous, err := commerceLookupOrder(tx, ref)
	if err == nil {
		if !identity.Matches(previous, digest) {
			return nil, problem(409, "重试内容不一致")
		}
		if kind == "purchase" || kind == "gift" || kind == "renew" {
			if err := persist.Load(tx, "commerce-term/"+order.ID, &order.Term); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		return order, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if kind == "checkin" {
		offer, err := currentCheckin(tx, user, now)
		if err != nil {
			return nil, err
		}
		if offer.Key == "" || !identity.Matches(offer.Key, p.Key) {
			return nil, problem(409, "今日已签到或日期已变化，请刷新")
		}
	}
	running, err := active(tx)
	if err != nil {
		return nil, err
	}
	if running.Job.ID != "" {
		return nil, problem(409, "其他变更尚未结束，请稍后重试")
	}
	// A quarantined settlement must not let a second order overwrite the
	// subscription before its first grant, renewal or stop is accounted for.
	var unsettled int
	if err = tx.QueryRow("SELECT count(*) FROM commerce_orders WHERE state='pending' AND account=? AND plan=?", user, p.Plan).Scan(&unsettled); err != nil {
		return nil, err
	}
	if unsettled != 0 {
		return nil, problem(409, "该套餐还有订单等待结算，请稍后重试")
	}
	var enabled bool
	var sponsor sql.NullString
	if err = tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", user).Scan(&enabled, &sponsor); err != nil {
		return nil, err
	}
	if !enabled && kind != "stop" {
		return nil, problem(409, "该账号已禁用")
	}
	plan, err := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", p.Plan)
	if err != nil {
		return nil, err
	}
	cur, err := current(tx)
	if err != nil {
		return nil, err
	}
	sid, oldUntil, version, err := readSubscription(tx, user, p.Plan)
	if err != nil {
		return nil, err
	}
	if kind != "pack" && kind != "renew" && !identity.Matches(p.Version, version) {
		return nil, problem(409, "订阅已更新，请刷新后重新核对到期时间和额度")
	}
	if (kind == "pack" || kind == "renew" || kind == "checkin") && (sid == "" || oldUntil <= now.Unix() || quote.Expires != oldUntil) {
		return nil, problem(409, "订阅已到期、停用或期限已改变，请刷新")
	}
	if kind != "stop" {
		var available bool
		if err = tx.QueryRow("SELECT enabled FROM commerce_plans WHERE id=?", plan.ID).Scan(&available); err != nil {
			return nil, err
		}
		if !available {
			return nil, problem(409, "该套餐未上架")
		}
		if kind != "gift" && !plan.Public {
			var n int
			if err = tx.QueryRow("SELECT count(*) FROM commerce_grants WHERE account=? AND plan=?", user, p.Plan).Scan(&n); err != nil {
				return nil, err
			}
			if n == 0 {
				return nil, problem(404, "未找到套餐")
			}
		}
		binding, e := commerceBinding(cur.Catalog, plan)
		if e != nil || !identity.Matches(binding, plan.Binding) {
			return nil, problem(409, "套餐对应的线路配置已变更，请联系管理员复核")
		}
	} else if sid == "" || oldUntil == 0 {
		return nil, problem(409, "没有可停用的订阅")
	}
	owner := "portal-" + user
	index := slices.IndexFunc(cur.Catalog.Services, func(v spec.Service) bool { return v.ID == sid })
	next := cur.Catalog
	next.Services = slices.Clone(next.Services)
	// A fully settled stop releases the disabled catalog entry for cleanup.
	// Any still-active or merely expired subscription must keep its identity.
	if sid != "" && index < 0 && oldUntil != 0 {
		return nil, problem(409, "原订阅线路已移除，请联系管理员核对")
	}
	if index >= 0 {
		old := cur.Catalog.Services[index]
		if old.Owner != owner || old.DestinationID != plan.Destination || old.TemplateID != plan.Template || kind != "stop" && (old.Disabled && oldUntil != 0) {
			return nil, problem(409, "原订阅配置不一致或已暂停，请联系管理员")
		}
	} else {
		sid = "cs-" + identity.Random()
		index = len(next.Services)
		next.Services = append(next.Services, spec.Service{ID: sid, Owner: owner, Name: plan.Name + " · " + user[:min(7, len(user))], DestinationID: plan.Destination, TemplateID: plan.Template})
	}
	svc := &next.Services[index]
	order = commerceOrder{ID: ref, Account: user, Plan: p.Plan, Service: sid, Kind: kind, Created: now.Unix(), State: "pending"}
	if kind == "stop" {
		svc.Disabled = true
	} else if kind == "pack" || kind == "checkin" {
		if err = commerceApplyPack(tx, plan, svc, &order, quote, now); err != nil {
			return nil, err
		}
	} else {
		if kind == "renew" {
			if err = commerceVerifyRenewal(tx, plan, *svc, order, quote, now); err != nil {
				return nil, err
			}
		}
		order.Term, err = plan.term(p.commerceSelection)
		if err != nil {
			return nil, err
		}
		order.Expires = time.Unix(max(now.Unix(), oldUntil), 0).UTC().AddDate(0, 0, order.Term.Days).Unix()
		if order.Expires > now.AddDate(25, 0, 0).Unix() {
			return nil, problem(422, "累计期限过长")
		}
		if err = plan.reserve(tx, order, oldUntil, now.Unix()); err != nil {
			return nil, err
		}
		limits := plan.Limits
		limits.ExpiresAt = time.Unix(order.Expires, 0).UTC().Format(time.RFC3339)
		svc.Limits = &limits
		svc.Disabled = false
		svc.UpMbps, svc.DownMbps = plan.Up, plan.Down
		if kind == "purchase" || kind == "renew" {
			order.Charged = order.Term.Subtotal
			if kind == "purchase" && p.Coupon != "" {
				bps, e := commerceUseCode(tx, user, p.Coupon, "discount", ref)
				if e != nil {
					return nil, e
				}
				order.Charged -= order.Charged * bps / 10000
			}
			c, e := commerceConfig(tx)
			if e != nil {
				return nil, e
			}
			if sponsor.Valid {
				order.Commission = order.Charged * c.AffiliateBPS / 10000
			}
		}
	}
	next, err = planner.ResolveCatalog(next)
	if err != nil {
		return nil, problem(409, "套餐资源不可用")
	}
	if err = guardTargetPolicy(tx, cur.Catalog, next); err != nil {
		return nil, err
	}
	planned, err := planner.Build(next, cur.Plan)
	if err != nil || len(next.Services) > spec.MaxServices {
		return nil, problem(409, "未能分配套餐线路，请联系管理员检查端口池")
	}
	if kind != "stop" {
		if e := checkAccountEntries(tx, user, sid, planned); e != nil {
			return nil, e
		}
	}
	pending, err := required(tx, cur.Plan, planned)
	if err != nil || kind != "stop" && commerceCheckPath(tx, planned, sid, pending) != nil {
		return nil, problem(409, "节点暂不可用或未支持套餐策略，尚未扣费")
	}
	note := plan.Name
	if order.Term != nil {
		if err = persist.Save(tx, "commerce-term/"+ref, order.Term); err != nil {
			return nil, err
		}
		if kind == "purchase" && (len(plan.Periods) > 0 || plan.MaxQuantity > 1) {
			note += " · " + strconv.Itoa(order.Term.PeriodDays) + " 天 × " + strconv.Itoa(order.Term.Quantity) + " 期"
		}
	}
	if kind == "pack" {
		note += " · 一次性流量包"
	} else if kind == "renew" {
		note += " · 自动续费"
	}
	if kind == "checkin" {
		// The slot and order become visible in the same transaction. A free
		// grant does not create a debit, a commission or a refund ledger row.
		err = persist.Save(tx, checkinSlot(user, now), ref)
	} else {
		err = commerceMove(tx, user, "order/"+ref, "order", note, -order.Charged)
	}
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec("INSERT INTO commerce_orders("+commerceOrderFields+",digest) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
		order.ID, order.Account, order.Plan, order.Service, order.Kind, order.Charged, order.Expires, order.Created, order.State, order.Commission, digest); err != nil {
		return nil, err
	}
	row, err := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", ref, "{}")
	if err != nil {
		return nil, err
	}
	rev, err := row.LastInsertId()
	if err != nil {
		return nil, err
	}
	actor := "portal:" + user
	if kind == "gift" || kind == "stop" {
		actor = "admin"
	} else if kind == "renew" {
		actor = "system"
	}
	j := spec.Job{ID: ref, Status: "pending", Nodes: pending, Changes: planned.Changes, Actor: actor, CreatedAt: now, Revision: rev}
	d := deployment{Job: j, Previous: cur, Next: snapshot{Revision: rev, Catalog: next, Plan: planned}}
	if kind != "stop" {
		d.Deadline = now.Add(5 * time.Minute)
		if (kind == "pack" || kind == "checkin") && d.Deadline.Unix() >= oldUntil {
			d.Deadline = time.Unix(oldUntil, 0).UTC()
		}
	}
	if err = d.advance(tx); err != nil {
		return nil, err
	}
	return order, nil
}

func commerceFinalize(tx *sql.Tx, o commerceOrder) error {
	job, e := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", o.ID)
	if e != nil {
		return e
	}
	switch job.Status {
	case "failed":
		if o.Kind != "checkin" {
			if e = commerceMove(tx, o.Account, "refund/"+o.ID, "refund", "下发回退", o.Charged); e != nil {
				return e
			}
		}
		if _, e = tx.Exec("UPDATE commerce_codes SET remaining=remaining+1 WHERE id IN (SELECT coupon FROM commerce_code_uses WHERE ref=?)", o.ID); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM commerce_code_uses WHERE ref=?", o.ID); e != nil {
			return e
		}
		o.State = "failed"
	case "succeeded":
		if e = commerceRenewalSettled(tx, o); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO commerce_subscriptions VALUES(?,?,?,?) ON CONFLICT(account,plan)
    DO UPDATE SET service=excluded.service,expires=excluded.expires`, o.Account, o.Plan, o.Service, o.Expires); e != nil {
			return e
		}
		if e = persist.Save(tx, "commerce-stamp/"+o.Service, o.ID); e != nil {
			return e
		}
		if o.Commission > 0 {
			// Enqueue in the same transaction as the grant. The worker reads
			// the frozen amount from this order, never from current settings.
			if e = commerceQueueCommission(tx, o.ID); e != nil {
				return e
			}
		}
		o.State = "completed"
	case "pending", "rolling_back":
		return nil
	default:
		return errors.New("订单对应的作业状态异常")
	}
	if e = settleInventory(tx, o); e != nil {
		return e
	}
	row, e := tx.Exec("UPDATE commerce_orders SET state=? WHERE id=? AND state='pending'", o.State, o.ID)
	if e != nil {
		return e
	}
	if n, err := row.RowsAffected(); err != nil || n != 1 {
		return errors.New("订单结算状态冲突")
	}
	return audit(tx, "system", "order_"+o.State, o.ID)
}
