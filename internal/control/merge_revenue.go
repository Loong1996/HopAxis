package control

import (
	"database/sql"
	"errors"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const mergePaymentsQuery = "SELECT id,account,provider,merchant,live,cents,state,created,coalesce(settled,0),coalesce(transaction_id,'') FROM pay_orders ORDER BY rowid"

// There can be multiple failed delivery attempts, but each real receipt
// must name exactly one current business order or one balance credit.
type mergePaymentLink struct {
	row                  paymentRow
	plan, last, delivery string
	matched              bool
}

func (p *mergePlan) readPayments() ([]paymentRow, error) {
	var payments []paymentRow
	e := p.readSource(mergePaymentsQuery, func(rows *sql.Rows) error {
		var v paymentRow
		if e := rows.Scan(&v.ID, &v.Account, &v.Provider, &v.Merchant, &v.Live, &v.Cents, &v.State, &v.Created, &v.Settled, &v.Transaction); e != nil {
			return e
		}
		if v.ID == "" || v.Account == "" || !filterToken.MatchString(v.Provider) || v.Cents <= 0 || v.Cents > commerceMaxCents || v.Created < 0 || v.Settled < 0 ||
			!slices.Contains([]string{"creating", "pending", "paid", "cancelled", "error", "expired", "sandbox", "historical"}, v.State) ||
			v.State == "paid" && (!v.Live || v.Transaction == "" || v.Settled == 0) || v.State == "sandbox" && v.Live {
			return problem(422, "收款记录缺少有效的金额、流水号或真实结算状态")
		}
		payments = append(payments, v)
		return nil
	})
	return payments, e
}

func (p *mergePlan) receiptCollision(v paymentRow) (paymentRow, error) {
	var existing paymentRow
	if v.Transaction == "" {
		return existing, nil
	}
	e := p.tx.QueryRow("SELECT id,account,cents,state,merchant,live FROM pay_orders WHERE provider=? AND transaction_id=?", v.Provider, v.Transaction).Scan(&existing.ID, &existing.Account, &existing.Cents, &existing.State, &existing.Merchant, &existing.Live)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return existing, e
}
func (p *mergePlan) payments() error {
	p.receipts = map[string]*mergePaymentLink{}
	rows, e := p.readPayments()
	if e != nil {
		return e
	}
	for _, v := range rows {
		account, e := p.owner(v.Account)
		if e != nil {
			return e
		}
		if account == "" {
			p.note("payment", "", "", "omit", "")
			continue
		}
		if v.Transaction != "" {
			if p.fixed["tx/"+v.Provider+"/"+v.Transaction] {
				return problem(409, "来源同一渠道流水重复，无法确认实收")
			}
			p.fixed["tx/"+v.Provider+"/"+v.Transaction] = true
		}
		d, e := loadPaymentDetail(p.src.db, v.ID, v.Cents)
		if e != nil {
			return e
		}
		if d.Merchant != "" && d.Merchant != v.Merchant {
			return problem(422, "来源商户快照与支付单不一致")
		}
		if d.Business != nil && d.Business.Order == "" {
			return problem(422, "直接收款缺少关联订单")
		}
		if p.receipts[v.ID] != nil || !currencyToken.MatchString(d.Price.Currency) || d.Price.Fee < 0 || d.Price.Fee > commerceMaxCents || d.Price.Total != v.Cents+d.Price.Fee {
			return problem(422, "来源支付编号重复或计价快照无效")
		}
		link := &mergePaymentLink{row: v, delivery: d.Delivery}
		if d.Business != nil {
			link.plan, link.last = d.Business.Plan.ID, d.Business.Order
		}
		p.receipts[v.ID] = link
		frozen := []any{v, d.Price, d.USDT, d.Business, d.Delivery}
		id := p.name("payment", v.ID)
		existing, found, e := p.find("payment", v.ID)
		if e != nil {
			return e
		}
		reuse := false
		if found {
			id = existing.Target
		} else {
			registered, e := p.receiptCollision(v)
			if e != nil {
				return e
			}
			if registered.ID != "" {
				other, e := loadPaymentDetail(p.tx, registered.ID, registered.Cents)
				if e != nil {
					return e
				}
				if registered.Account != account || registered.State != v.State || v.State != "paid" || registered.Cents != v.Cents || registered.Live != v.Live ||
					registered.Merchant != v.Merchant || d.Price.Currency != other.Price.Currency || d.Price.Minor != other.Price.Minor || d.USDT != other.USDT ||
					d.Business != nil || other.Business != nil {
					p.block("payment", v.ID, "目标已有相同渠道交易号，但身份、金额、商户或业务关系无法安全复用。请剔除重复的来源账号，不能重新入账")
					continue
				}
				choice := p.conflict("payment", v.ID, registered.ID, "同一客户已存在完全一致的正式充值。请独立核实后复用该收款和余额入账", "reuse")
				if choice.Action == "reuse" && choice.Target != registered.ID {
					return problem(409, "复用收款编号与预览不一致")
				}
				id = registered.ID
				reuse = true
			}
		}
		mapped, add, e := p.claim("payment", v.ID, id, frozen)
		if e != nil {
			return e
		}
		p.alias("payment", v.ID, mapped)
		if reuse || !add {
			p.note("payment", v.ID, mapped, "reuse", "不重复计入实收")
			if reuse {
				p.paySkip[v.ID] = true
			}
			continue
		}
		var n int
		if e = p.tx.QueryRow("SELECT count(*) FROM pay_orders WHERE id=?", mapped).Scan(&n); e != nil {
			return e
		}
		if n != 0 {
			return problem(409, "稳定支付编号已存在")
		}
		id = mapped
		if v.State == "paid" {
			currency, amount, scale, e := receiptAmount(d)
			if e != nil {
				return e
			}
			if p.amounts.receipts[currency] == nil {
				p.amounts.receipts[currency] = new(big.Rat)
			}
			p.amounts.receipts[currency].Add(p.amounts.receipts[currency], amount)
			p.amounts.scale[currency] = max(scale, p.amounts.scale[currency])
		}
		incoming := v.State
		if v.State != "paid" && v.State != "sandbox" {
			p.hold("payment", v.ID, map[string]any{"id": mapped, "account": account, "source_state": v.State, "amount": v.Cents})
			v.State = "historical"
			p.risk("未付或取消的来源支付只作历史对账，不会再发起查单、扣款或权益下发。")
		}
		v.Account = account
		v.Merchant = "archived-" + p.stable("merchant", v.Merchant)[:30]
		d.Merchant = v.Merchant
		d.Digest = p.stable("payment-entry", v.ID)
		d.Archived = false
		d.ManualApproval, d.PlatformTrade, d.Failure, d.ProbeState = "", "", "", "imported"
		d.Recovery, d.Next, d.CheckingUntil, d.LastProbe = false, 0, 0, 0
		d.Affiliate = nil
		if d.Business != nil {
			d.Business.Plan = p.product(d.Business.Plan)
			d.Business.Version, d.Business.CouponHash = "", ""
			d.Business.Order = p.name("order", d.Business.Order)
			if d.Delivery != "completed" {
				d.Delivery = "imported_review"
				p.risk("存在来源未发放的收款，仅保留已收款事实，请在原商户和目标授权中分别核对。")
			}
		}
		var transaction, settled any
		if v.Transaction != "" {
			transaction = v.Transaction
		}
		if v.Settled > 0 {
			settled = v.Settled
		}
		request := p.stable("request", v.ID)
		p.stage(func() error {
			_, e := p.tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created,settled,transaction_id) VALUES(?,?,?,?,?,?,?,?,?,?,?)", id, account, request, v.Provider, v.Merchant, v.Live, v.Cents, v.State, v.Created, settled, transaction)
			return e
		})
		p.save(payDetailKey(id), d)
		state := "new"
		if v.State == "historical" {
			state = "hold"
		}
		p.note("payment", v.ID, id, state, incoming)
	}
	return nil
}

func (p *mergePlan) orders() error {
	var source []commerceOrder
	if e := p.readSource("SELECT id,account,plan,service,kind,charged,expires,created,state,commission FROM commerce_orders ORDER BY rowid", func(rows *sql.Rows) error {
		var o commerceOrder
		if e := rows.Scan(o.scan()...); e != nil {
			return e
		}
		if o.ID == "" || o.Charged < 0 || o.Charged > commerceMaxCents || o.Commission < 0 || o.Commission > o.Charged || o.Created < 0 || o.Expires < 0 {
			return problem(422, "来源订单金额或期限无效")
		}
		source = append(source, o)
		return nil
	}); e != nil {
		return e
	}
	for _, raw := range source {
		account, e := p.owner(raw.Account)
		if e != nil {
			return e
		}
		if account == "" {
			p.note("order", "", "", "omit", "")
			continue
		}
		plan := p.plans[raw.Plan]
		if plan.ID == "" {
			return problem(422, "历史订单缺少套餐")
		}
		o := raw
		o.Account, o.Plan, o.Service = account, plan.ID, p.name("service", raw.Service)
		o.ID = p.name("order", raw.ID)
		if e = tgLoad(p.src.db, "commerce-term/"+raw.ID, &o.Term); e != nil {
			return e
		}
		// Include fields hidden from the ordinary order JSON projection.
		add, e := p.once("order", raw.ID, o.ID, []any{raw, raw.Service, raw.Commission, o.Term}, raw.State == "pending" || raw.State == "awaiting")
		if e != nil {
			return e
		}
		if raw.Kind == "online" {
			var original string
			if e = persist.Load(p.src.db, "payment/order/"+raw.ID, &original); e != nil {
				return problem(409, "在线业务单缺少对应支付单")
			}
			link := p.receipts[original]
			if link == nil || link.row.Account != raw.Account || link.row.Cents != raw.Charged || link.plan != raw.Plan ||
				raw.State == "completed" && (raw.ID != link.last || link.delivery != "completed" || link.row.State != "paid") {
				return problem(409, "来源直付订单与收款的客户、金额、套餐或交付状态不一致")
			}
			if raw.ID == link.last {
				if link.delivery == "completed" && raw.State != "completed" {
					return problem(409, "来源直付订单尚未交付")
				}
				link.matched = true
			}
			paid, ok, e := p.find("payment", original)
			if e != nil {
				return e
			}
			if !ok {
				if p.report.Status == "blocked" {
					continue
				}
				return problem(409, "在线业务单的支付归属不完整")
			}
			if add {
				p.save("payment/order/"+o.ID, paid.Target)
			}
		}
		if !add {
			continue
		}
		var exists int
		if e = p.tx.QueryRow("SELECT count(*) FROM commerce_orders WHERE id=?", o.ID).Scan(&exists); e != nil {
			return e
		}
		if exists != 0 {
			return problem(409, "目标订单编号已存在")
		}
		if raw.State == "awaiting" || raw.State == "pending" {
			o.State = "historical"
			p.hold("order", raw.ID, map[string]any{"order": o.ID, "account": o.Account, "source_state": raw.State, "charged": o.Charged})
			p.risk("未结算来源订单不会恢复下发、扣款或自动退款，原预扣金额需要人工核实。")
		}
		var snapshot commercePlan
		if err := persist.Load(p.src.db, "commerce-plan-snapshot/"+raw.ID, &snapshot); err == nil {
			if snapshot.ID != raw.Plan {
				return problem(422, "来源订单套餐快照不匹配")
			}
			plan = p.product(snapshot)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var grant renewalGrant
		if e = persist.Load(p.src.db, "commerce-grant/"+raw.ID, &grant); e == nil {
			p.save("commerce-grant/"+o.ID, grant)
		} else if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		p.stage(func() error { return writeCommerceOrder(p.tx, o, p.stable("order-request", raw.ID), plan) })
	}
	return nil
}
func (p *mergePlan) ledgerReference(ref string) (string, bool) {
	kind, rest, _ := strings.Cut(ref, "/")
	switch kind {
	case "order", "refund", "commission":
		return kind + "/" + p.name("order", rest), false
	case "withdraw", "release":
		return kind + "/" + p.name("legacy-withdraw", rest), false
	case "commission-transfer":
		return kind + "/" + p.name("transfer", rest), false
	case "payment":
		provider, id, ok := strings.Cut(rest, "/")
		if ok && p.names["payment"][id] != "" {
			return "payment/" + provider + "/" + p.name("payment", id), p.paySkip[id]
		}
	}
	return "merge/" + p.stable("ref", ref), false
}
func (p *mergePlan) balances() error {
	// Source reservations do not survive an incremental ledger import.
	// Do not turn protected cents with outstanding node obligations into
	// spendable funds on an independent installation.
	if e := p.readSource("SELECT k,v FROM kv WHERE k LIKE 'meter-credit/v1/holds/%'", func(rows *sql.Rows) error {
		var key string
		var value []byte
		if e := rows.Scan(&key, &value); e != nil {
			return e
		}
		id := strings.TrimPrefix(key, meterHoldsPrefix)
		if p.accounts[id] != nil && !p.skipped[id] {
			return problem(409, "来源账户仍有按量离线额度，请先归还额度并结清后再合并余额")
		}
		return nil
	}); e != nil {
		return e
	}
	sums := map[string]int64{}
	if e := p.readSource("SELECT seq,account,ref,kind,delta,balance,note,at FROM commerce_ledger ORDER BY seq", func(rows *sql.Rows) error {
		var seq, delta, balance, at int64
		var owner, ref, kind, note string
		if e := rows.Scan(&seq, &owner, &ref, &kind, &delta, &balance, &note, &at); e != nil {
			return e
		}
		if seq <= 0 || delta < -commerceMaxCents || delta > commerceMaxCents || balance < 0 || balance > commerceMaxCents || sums[owner]+delta != balance || at < 0 || ref == "" {
			return problem(409, "来源余额流水的顺序、变动或余额无法勾稽")
		}
		sums[owner] = balance
		target, e := p.owner(owner)
		if e != nil {
			return e
		}
		if target == "" {
			p.note("ledger", "", "", "omit", "")
			return nil
		}
		if strings.HasPrefix(ref, "payment/") {
			provider, id, ok := strings.Cut(strings.TrimPrefix(ref, "payment/"), "/")
			link := p.receipts[id]
			if ok && link != nil {
				if link.matched || link.last != "" || link.row.State != "paid" || link.row.Account != owner || link.row.Cents != delta || link.row.Provider != provider || kind != "payment" {
					return problem(409, "来源充值与余额流水的身份、金额或引用不符")
				}
				link.matched = true
			}
		}
		mapped, paid := p.ledgerReference(ref)
		seqID := strconv.FormatInt(seq, 10)
		_, fresh, e := p.claim("ledger", seqID, mapped, []any{owner, ref, kind, delta, balance, note, at})
		if e != nil {
			return e
		}
		if !fresh || paid {
			if paid {
				var original string
				var n int64
				e = p.tx.QueryRow("SELECT account,delta,kind,note FROM commerce_ledger WHERE ref=?", mapped).Scan(&original, &n, new(string), new(string))
				if e != nil || original != target || n != delta {
					return problem(409, "目标重复收款缺少完全一致的入账")
				}
			}
			p.note("ledger", "", "", "reuse", "")
			return nil
		}
		var n int
		if e = p.tx.QueryRow("SELECT count(*) FROM commerce_ledger WHERE ref=?", mapped).Scan(&n); e != nil {
			return e
		}
		if n != 0 {
			return problem(409, "目标余额流水引用已被占用，禁止重复入账")
		}
		u := p.accounts[owner]
		if u.Cents+delta < 0 || u.Cents > commerceMaxCents-delta {
			return problem(409, "合并后的余额为负或超过控制器上限，请先核实重复收款和预留")
		}
		u.Cents += delta
		result := u.Cents
		p.amounts.balances.Add(&p.amounts.balances, big.NewInt(delta))
		p.note("ledger", "", "", "new", "")
		p.stage(func() error {
			_, e := p.tx.Exec("INSERT INTO commerce_ledger(ref,account,kind,delta,balance,note,at) VALUES(?,?,?,?,?,?,?)", mapped, target, kind, delta, result, note, at)
			return e
		})
		return nil
	}); e != nil {
		return e
	}
	for _, r := range p.receipts {
		if !r.matched && (r.last != "" || r.row.State == "paid") {
			return problem(409, "来源收款缺少可核对的充值或在线业务流水")
		}
	}
	for _, old := range slices.Sorted(maps.Keys(p.accounts)) {
		u := p.accounts[old]
		if sums[old] != u.OriginalCents {
			return problem(409, "来源用户余额不等于其已确认流水总和")
		}
		if p.skipped[old] {
			continue
		}
		base := int64(0)
		if !u.New {
			if e := p.tx.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", u.To).Scan(&base); e != nil {
				return e
			}
		}
		delta := u.Cents - base
		if delta == 0 {
			continue
		}
		var reserved int64
		if e := p.tx.QueryRow("SELECT (SELECT COALESCE(SUM(charged),0) FROM commerce_orders WHERE account=? AND state='pending' AND kind<>'online') + (SELECT COALESCE(SUM(amount),0) FROM commerce_withdrawals WHERE account=? AND state='pending')", u.To, u.To).Scan(&reserved); e != nil {
			return e
		}
		if delta < 0 {
			if e := guardMeterHolds(p.tx, u.To, u.Cents); e != nil {
				return e
			}
		}
		if u.Cents > commerceMaxCents-reserved {
			return problem(409, "余额合并会挤占本地待退款额度")
		}
		p.stage(func() error {
			_, e := p.tx.Exec("UPDATE commerce_accounts SET cents=cents+? WHERE id=?", delta, u.To)
			return e
		})
	}
	return nil
}
