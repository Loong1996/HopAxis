package control

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	targetAutoActor = "target-policy:auto"
	targetRunKey    = "target-policy/run/v1"
)

// The immutable part of a successful stop. The catalog binding is tracked
// separately by commitTargetPolicy, even for non-policy catalog changes.
type targetPermit struct {
	Kind, Grant, Routes string
	Port                int
}
type targetStep struct {
	Action string
	Permit targetPermit
}
type targetRun struct {
	Job     string
	Version int64
	Steps   map[string]targetStep
	Skipped map[string]string
}

func loadTargetRun(db persist.DB) (targetRun, error) {
	var r targetRun
	err := persist.Load(db, targetRunKey, &r)
	if errors.Is(err, sql.ErrNoRows) {
		return targetRun{}, nil
	}
	return r, err
}

// A billing pause can be lifted by a top-up. A target-policy pause cannot.
// The billing worker may still settle late usage or close a terminated grant.
func targetMeteredHolds(db persist.DB) (map[string]bool, error) {
	stops, err := loadTargetStops(db)
	if err != nil {
		return nil, err
	}
	holds := map[string]bool{}
	for id, permit := range stops.Auto {
		if permit.Kind == "metered" {
			holds[id] = true
		}
	}
	return holds, nil
}

func (r targetRun) commitMetered(tx *sql.Tx) error {
	pending := map[string]bool{}
	for id, step := range r.Steps {
		if step.Permit.Kind == "metered" {
			pending[id] = step.Action == "stop"
		}
	}
	if len(pending) == 0 {
		return nil
	}
	grants, err := meteredLoad(tx)
	if err != nil {
		return err
	}
	for _, g := range grants {
		paused, ok := pending[g.Service]
		if !ok || g.State == "failed" || g.End != "" {
			continue
		}
		g.Paused, g.State = paused, "active"
		if paused {
			g.State = "paused"
		}
		delete(pending, g.Service)
	}
	if len(pending) != 0 {
		return errors.New("联动提交时缺少按量授权")
	}
	return persist.Save(tx, meteredKey, grants)
}

type targetSubscription struct {
	account, plan, version string
	expires                int64
}

type targetBusiness struct {
	subs    map[string]targetSubscription
	grants  map[string]*meteredGrant
	samples map[string]map[string]meteredOrder
	enabled bool
}

func loadTargetBusiness(tx *sql.Tx) (targetBusiness, error) {
	b := targetBusiness{subs: map[string]targetSubscription{}, grants: map[string]*meteredGrant{}}
	cfg := appDefaults("full")
	var app appConfig
	if err := persist.Load(tx, appKey, &app); err == nil {
		cfg = app
	} else if !errors.Is(err, sql.ErrNoRows) {
		return b, err
	}
	b.enabled = cfg.Status["commerce"] == "enabled"
	grants, err := meteredLoad(tx)
	if err != nil {
		return b, err
	}
	for _, g := range grants {
		if g.End == "" && g.State != "failed" {
			b.grants[g.Service] = g
		}
	}
	rows, err := tx.Query(`SELECT account,plan,service,expires,v FROM commerce_subscriptions LEFT JOIN kv ON k='commerce-stamp/' || service WHERE ?='' OR account=? ORDER BY expires DESC`, "", "")
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var stamp []byte
		var sub targetSubscription
		if err = rows.Scan(&sub.account, &sub.plan, &id, &sub.expires, &stamp); err != nil {
			return b, err
		}
		sub.version = subscriptionVersion(id, sub.expires, stamp)
		b.subs[id] = sub
	}
	return b, rows.Err()
}

func targetExpiry(v spec.Service) int64 {
	if v.Limits == nil || v.Limits.ExpiresAt == "" {
		return 0
	}
	expiry, err := time.Parse(time.RFC3339, v.Limits.ExpiresAt)
	if err != nil || expiry.Unix() <= 0 {
		return -1
	}
	return expiry.Unix()
}

func targetExpired(v spec.Service) bool {
	expiry := targetExpiry(v)
	return expiry != 0 && expiry <= time.Now().Unix()
}

// A prefix is not an entitlement. Match the exact business record on pause,
// compare its version on resume, then recheck the live right to use it.
func (b *targetBusiness) permit(tx *sql.Tx, c spec.Catalog, v spec.Service, restore bool) (targetPermit, string, error) {
	var p targetPermit
	var account string
	sub, subscribed := b.subs[v.ID]
	g := b.grants[v.ID]
	if subscribed && g != nil {
		return p, "订阅与按量归属冲突，请先核对授权", nil
	}
	if restore && !b.enabled {
		return p, "请先启用「用户与套餐」并核对授权", nil
	}
	switch {
	case subscribed:
		account = sub.account
		if v.Owner != "portal-"+account || sub.expires <= 0 || targetExpiry(v) != sub.expires {
			return p, "订阅已停用或期限不符，请在「订阅与订单」核对", nil
		}
		var pending int
		if err := tx.QueryRow("SELECT count(*) FROM commerce_orders WHERE state='pending' AND account=? AND plan=?", account, sub.plan).Scan(&pending); err != nil {
			return p, "", err
		}
		if pending != 0 {
			return p, "订阅仍有待结算订单，请等待结算再重试", nil
		}
		plan, err := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", sub.plan)
		if err != nil {
			return p, "", err
		}
		binding, err := commerceBinding(c, plan)
		if err != nil || binding != plan.Binding || plan.Template != v.TemplateID || plan.Destination != v.DestinationID {
			return p, "套餐资源已变化，请核对订阅与落地", nil
		}
		p.Kind, p.Grant = "subscription", memberHash([]any{account, sub.plan, sub.version, binding})
	case g != nil:
		account = g.Account
		if v.Owner != "metered-"+g.ID || g.Job != "" || g.Stop || g.Paused != restore ||
			g.State != "active" && g.State != "paused" || g.Binding != meteredBinding(c, v) || len(g.Ports) == 0 {
			return p, "按量授权已终止、变更或处理中，请核对计费状态", nil
		}
		p.Kind, p.Grant = "metered", memberHash([]any{account, g.ID, g.Rate, g.Binding, g.Entries, g.Ports})
	case strings.HasPrefix(v.Owner, "selfservice-"):
		account = strings.TrimPrefix(v.Owner, "selfservice-")
		rec, err := selfLoad(tx, account)
		if err != nil {
			return p, "", err
		}
		src := rec.source(selfSourceID(v))
		if !rec.owns(account, v) || restore && (!src.usable(c) || !selfRuleAllowed(c, src.Grant, v) || v.Self != nil && len(v.Self.Stops) > 0) {
			return p, "自助授权不可用或已超出范围，请在「自助转发」复核", nil
		}
		p.Kind, p.Grant = "selfservice", memberHash([]any{account, rec.Version, src.Binding, src.Grant})
	default:
		return p, targetProtection(v), nil
	}
	if restore {
		if g != nil || v.Self != nil && strings.HasPrefix(v.Self.Source, "sm-") {
			store, err := loadStorefront(tx)
			if err != nil {
				return p, "", err
			}
			if store.MeteredClosed {
				return p, "按量计费已关闭", nil
			}
		}
		wallet, err := meteredBalance(tx, account)
		if err != nil {
			return p, "", err
		}
		if !wallet.enabled {
			return p, "账户已停用，请核对账户状态", nil
		}
		if g != nil && (g.Due != 0 || wallet.available(g.ID) <= 0) {
			return p, "按量欠费或余额不足，请充值并等待结算后重试", nil
		}
		if g != nil {
			paid, err := b.settled(tx, g)
			if err != nil {
				return p, "", err
			}
			if !paid {
				return p, "存在未结算用量或计量缺口，请先核对按量账单", nil
			}
		}
	}
	return p, "", nil
}

// A late usage batch can arrive between billing scans, including on the
// ACK itself. Check settled amounts without moving money from a preview.
func (b *targetBusiness) settled(tx *sql.Tx, g *meteredGrant) (bool, error) {
	if b.samples == nil {
		var paused []*meteredGrant
		for _, grant := range b.grants {
			if grant.Paused {
				paused = append(paused, grant)
			}
		}
		var err error
		b.samples, err = meteredSamples(tx, paused, "", time.Now().UTC().Format(time.DateOnly))
		if err != nil {
			return false, err
		}
	}
	orders, err := meteredOrders(tx, g.ID)
	if err != nil {
		return false, err
	}
	for _, o := range orders {
		if o.Gap || o.Cost > o.Paid {
			return false, nil
		}
	}
	for day, sample := range b.samples[g.ID] {
		if g.Rate.PriceMilli > 0 {
			// Cross-day fractions can make a sub-fen late report billable.
			// Require a scanner pass before releasing this hold.
			o := orders[day]
			if sample.RX != o.RX || sample.TX != o.TX || sample.Reported != o.Reported || sample.Gap {
				return false, nil
			}
			continue
		}
		cost, ok := g.Rate.price(sample.RX, sample.TX)
		if !ok || sample.Gap || cost > orders[day].Paid {
			return false, nil
		}
	}
	return true, nil
}

func (b targetBusiness) checkPlan(tx *sql.Tx, v spec.Service, p targetPermit, plan spec.Plan) error {
	var account string
	switch p.Kind {
	case "ordinary":
		return nil
	case "subscription":
		account = b.subs[v.ID].account
	case "selfservice":
		account = strings.TrimPrefix(v.Owner, "selfservice-")
		rec, err := selfLoad(tx, account)
		if err != nil {
			return err
		}
		for _, r := range plan.Routes {
			if r.ServiceID == v.ID && !selfPortAllowed(rec.source(selfSourceID(v)).Grant, r) {
				return problem(409, "自助入口映射超出授权范围，请核对端口")
			}
		}
	case "metered":
		g := b.grants[v.ID]
		if g == nil || !reflect.DeepEqual(g.Ports, meteredEntryPorts(plan, g)) {
			return problem(409, "按量计费入口与原授权不符，请核对端口和映射")
		}
		account = g.Account
	default:
		return problem(409, "未知的托管授权，请先核对归属")
	}
	return checkAccountEntries(tx, account, v.ID, plan)
}

// Called under the writer lock before delivery and ACK, including the last
// one. A grant can be revoked, a wallet debited or a subscription expire
// without changing the catalog revision. Let the normal rollback compensate
// any nodes that may already have applied the proposed configuration.
func targetRestoreConflict(tx *sql.Tx, d deployment) (string, error) {
	if d.Job.Actor != targetAutoActor || d.Job.Status != "pending" {
		return "", nil
	}
	run, err := loadTargetRun(tx)
	if err != nil {
		return "", err
	}
	if run.Job != d.Job.ID || len(run.Steps) == 0 {
		return "联动作业记录不符，正在回退", nil
	}
	var b targetBusiness
	for _, v := range d.Next.Catalog.Services {
		step := run.Steps[v.ID]
		if step.Action != "restore" {
			continue
		}
		if targetExpired(v) {
			return "线路或订阅已到期，正在回退", nil
		}
		if step.Permit.Kind == "ordinary" {
			continue
		}
		if b.subs == nil {
			b, err = loadTargetBusiness(tx)
			if err != nil {
				return "", err
			}
		}
		permit, reason, err := b.permit(tx, d.Next.Catalog, v, true)
		if err != nil {
			return "", err
		}
		if reason != "" {
			return reason, nil
		}
		if permit.Kind != step.Permit.Kind || permit.Grant != step.Permit.Grant {
			return "托管授权版本已变化，正在回退", nil
		}
		if err := b.checkPlan(tx, v, permit, d.Next.Plan); err != nil {
			var conflict *fail
			if errors.As(err, &conflict) {
				return conflict.Error(), nil
			}
			return "", err
		}
	}
	return "", nil
}
