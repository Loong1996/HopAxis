package control

import (
	"encoding/json"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Run against the exact snapshot to be handed to an older binary. No
// background reconciliation, network request or best-effort mutation may
// run here. Close scans before doing a second lookup on a transaction.
func commerceRollbackWarnings(db persist.DB) ([]string, error) {
	var out []string
	cfg, e := commerceConfig(db)
	if e != nil {
		return nil, e
	}
	access, e := accessPolicy(db)
	if e != nil {
		return nil, e
	}
	if cfg.Registration && (len(access.Domains) != 0 || access.RequireEmail || access.RegisterChallenge) {
		out = append(out, "请先关闭用户注册，旧版无法执行邮箱、域名或人机验证策略")
	}
	if access.SingleSession || access.LoginThreshold > 0 {
		out = append(out, "请先核对并关闭单设备登录和登录人机验证策略")
	}
	if access.Support {
		out = append(out, "请先关闭管理员支持会话并退出代操作")
	}
	settings, e := paymentConfig(db)
	if e != nil {
		return nil, e
	}
	for provider, pin := range settings.Active {
		r, ok := settings.Terms[pin]
		if !ok {
			r = settings.Terms[provider]
		}
		if settings.Direct || r.Fee || r.Currency != "" && r.Currency != "CNY" || r.Recovery || len(r.Scenes) > 1 || len(r.Scenes) == 1 && r.Scenes[0] != channelScenes(provider)[0] {
			out = append(out, "请先停用在线直付及采用手续费、外币、主动查单或新增场景的收款通道")
			break
		}
	}
	queue, e := readPlanQueue(db)
	if e != nil {
		return nil, e
	}
	if len(queue.Active) > 0 {
		out = append(out, "请先等待套餐同步队列全部完成")
	}
	book, e := loadRenewalBook(db)
	if e != nil {
		return nil, e
	}
	for _, rule := range book.Plans {
		if rule.checkinActive() && (rule.independent() || rule.CheckinStart != "") {
			out = append(out, "请先关闭有独立期限或活动起始日的签到策略")
			break
		}
	}
	commissions, e := commissionTermsFor(db)
	if e != nil {
		return nil, e
	}
	balances, e := commissionIndexOf(db)
	if e != nil {
		return nil, e
	}
	if commissions.Mode != "legacy" || balances.Active > 0 || len(balances.Requests) > 0 || balances.Deferred > 0 {
		out = append(out, "请先结清独立佣金与提现，并切回原有返佣模式")
	}
	var inFlight int
	if e = db.QueryRow("SELECT count(*) FROM commerce_orders WHERE state IN ('pending','awaiting')").Scan(&inFlight); e != nil {
		return nil, e
	}
	if inFlight > 0 {
		out = append(out, "请先取消待付业务订单，等待正在下发或回退的订阅结算完成")
	}
	if e = commercePaymentRollback(db, &out); e != nil {
		return nil, e
	}
	if e = commercePlanRollback(db, &out); e != nil {
		return nil, e
	}
	if e = commerceVoucherRollback(db, &out); e != nil {
		return nil, e
	}
	return out, nil
}

func commerceVoucherRollback(db persist.DB, out *[]string) error {
	now := time.Now().Unix()
	rows, e := db.Query("SELECT id FROM commerce_codes WHERE remaining>0 AND expires>?", now)
	if e != nil {
		return e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return e
		}
		ids = append(ids, id)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	for _, id := range ids {
		v, e := loadVoucher(db, id)
		if e != nil {
			return e
		}
		if v.Starts > now || v.Plan != "" {
			*out = append(*out, "请先撤销尚未生效的券码及未用完的套餐兑换码，或等待到期")
			break
		}
	}
	return nil
}
func commercePlanRollback(db persist.DB, out *[]string) error {
	rows, e := db.Query("SELECT id,enabled,body FROM commerce_plans ORDER BY id")
	if e != nil {
		return e
	}
	defer rows.Close()
	var self, sales, split bool
	plans := make(map[string]commercePlan)
	for rows.Next() {
		var raw []byte
		var id string
		var enabled bool
		if e = rows.Scan(&id, &enabled, &raw); e != nil {
			return e
		}
		var p commercePlan
		if e = json.Unmarshal(raw, &p); e != nil {
			return e
		}
		if enabled {
			self = self || p.Self != nil
			sales = sales || p.Sales != nil
		}
		plans[id] = p
	}
	if e = rows.Err(); e != nil {
		return e
	}
	subs, e := db.Query("SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", "", "")
	if e != nil {
		return e
	}
	defer subs.Close()
	type live struct{ plan, id string }
	var items []live
	for subs.Next() {
		var item live
		var account string
		var expires int64
		if e = subs.Scan(&account, &item.plan, &item.id, &expires); e != nil {
			return e
		}
		if expires > 0 {
			items = append(items, item)
		}
	}
	if e = subs.Err(); e != nil {
		return e
	}
	for _, s := range items {
		p := plans[s.plan]
		if p.Self != nil {
			self = true
			continue
		}
		old, e := effectivePlan(db, s.id, p)
		if e != nil {
			return e
		}
		split = split || old.Binding != p.Binding || old.Up != p.Up || old.Down != p.Down || paymentFingerprint(old.Limits) != paymentFingerprint(p.Limits)
	}
	if sales {
		*out = append(*out, "请先下架采用独立新购或续费权限的套餐，避免旧版错误开放购买")
	}
	if self {
		*out = append(*out, "请先下架自助权益套餐，迁移现有订阅并确认停用")
	}
	if split {
		*out = append(*out, "请先同步或迁移保留旧版资源的订阅，避免旧版续费覆盖其权益")
	}
	return nil
}

func commercePaymentRollback(db persist.DB, out *[]string) error {
	type item struct {
		id    string
		cents int64
		paid  bool
	}
	unpaid, e := db.Query("SELECT id,cents,state,created FROM pay_orders WHERE live=1 AND (state IN ('pending','creating') OR (state IN ('cancelled','expired','error') AND created>=?))", time.Now().Add(-paymentRecoveryWindow).Unix()+1)
	if e != nil {
		return e
	}
	defer unpaid.Close()
	var items []item
	for unpaid.Next() {
		var i item
		var state string
		var created int64
		if e = unpaid.Scan(&i.id, &i.cents, &state, &created); e != nil {
			return e
		}
		items = append(items, i)
	}
	if e = unpaid.Err(); e != nil {
		return e
	}
	paid, e := db.Query("SELECT id,cents FROM pay_orders WHERE live=1 AND state='paid' ORDER BY rowid")
	if e != nil {
		return e
	}
	defer paid.Close()
	for paid.Next() {
		i := item{paid: true}
		if e = paid.Scan(&i.id, &i.cents); e != nil {
			return e
		}
		items = append(items, i)
	}
	if e = paid.Err(); e != nil {
		return e
	}
	var manual, waiting bool
	for _, i := range items {
		d, e := loadPaymentDetail(db, i.id, i.cents)
		if e != nil {
			return e
		}
		if i.paid {
			manual = manual || d.Business != nil && d.Delivery != "completed"
		} else {
			waiting = waiting || d.Business != nil || d.Price.Currency != "CNY" || d.Price.Fee != 0 || d.Recovery || d.CheckingUntil > time.Now().Unix()
		}
	}
	if manual {
		*out = append(*out, "请先核实已收款但尚未完成的套餐订单，处理下发失败或人工复核项目")
	}
	if waiting {
		*out = append(*out, "请先核对新收款场景的未付订单，取消后还须等待 7 日恢复窗口结束")
	}
	return nil
}
func init() { registerRollbackCheck("commerce", commerceRollbackWarnings) }
