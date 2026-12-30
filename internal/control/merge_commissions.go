package control

import (
	"database/sql"
	"encoding/json"
	"maps"
	"math/big"
	"slices"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func (p *mergePlan) withdrawals() error {
	return p.readSource("SELECT id,account,amount,state,created,updated FROM commerce_withdrawals ORDER BY rowid", func(rows *sql.Rows) error {
		var id, owner, state string
		var amount, created, updated int64
		if e := rows.Scan(&id, &owner, &amount, &state, &created, &updated); e != nil {
			return e
		}
		account, e := p.owner(owner)
		if e != nil {
			return e
		}
		if account == "" {
			p.note("withdrawal", "", "", "omit", "")
			return nil
		}
		if id == "" || amount <= 0 || amount > commerceMaxCents || created <= 0 || updated < created {
			return problem(422, "来源提现流水异常")
		}
		name := p.name("legacy-withdraw", id)
		add, e := p.once("withdrawal", id, name, []any{owner, amount, state, created, updated}, state == "pending")
		if e != nil || !add {
			return e
		}
		var count int
		if e = p.tx.QueryRow("SELECT count(*) FROM commerce_withdrawals WHERE id=?", name).Scan(&count); e != nil {
			return e
		}
		if count != 0 {
			return problem(409, "目标提现编号已占用")
		}
		if state != "paid" && state != "rejected" {
			p.conflict("pending-withdrawal", id, name, "未完成的提现仅可隔离为历史待复核记录，不会重新打款或退回余额", "hold")
			state = "historical"
		}
		p.stage(func() error {
			_, e := p.tx.Exec("INSERT INTO commerce_withdrawals(id,account,amount,state,created,updated) VALUES(?,?,?,?,?,?)", name, account, amount, state, created, updated)
			return e
		})
		return nil
	})
}
func (p *mergePlan) mergeEarning(o string, source, account string) error {
	if o == "" || p.fixed["earn/"+o] {
		return nil
	}
	p.fixed["earn/"+o] = true
	var v commissionEarned
	if e := persist.Load(p.src.db, commissionEarnKey(o), &v); e != nil {
		return e
	}
	if v.Order != o || v.Terms.Sponsor != source || v.Amount <= 0 || v.Basis < 1 || v.Terms.BPS < 0 || v.Terms.BPS > 10000 || v.Amount != v.Basis*v.Terms.BPS/10000 {
		return problem(422, "来源计佣金额、比例或归属异常")
	}
	v.Order = p.name("order", o)
	v.Payment = p.name("payment", v.Payment)
	v.Terms.Sponsor = account
	v.Terms.Buyer = p.name("account", v.Terms.Buyer)
	if v.State == "pending" {
		p.conflict("pending-commission", o, v.Order, "来源尚未到确认日。将保留待确认金额并停止自动结转，须先人工核对来源结算", "hold")
		v.State = "historical"
	}
	p.save(commissionEarnKey(v.Order), v)
	return nil
}
func (p *mergePlan) mergeCase(id, source, account string) error {
	if id == "" || p.fixed["payout/"+id] {
		return nil
	}
	p.fixed["payout/"+id] = true
	var original commissionPayout
	if e := persist.Load(p.src.db, commissionCaseKey(id), &original); e != nil {
		return e
	}
	item := original.Item
	if item.ID != id || item.Account != source || item.Amount < 1 || item.Amount > commerceMaxCents {
		return problem(422, "来源独立佣金提现归属异常")
	}
	item.ID = p.name("payout", id)
	item.Account = account
	item.Evidence = false
	item.Recipient = "历史资料已隔离"
	if item.State != "paid" && item.State != "rejected" {
		p.conflict("pending-payout", id, item.ID, "来源独立提现尚在预留。需保留非操作性预留，付款须从原始凭据另行核查", "hold")
		item.State = "historical"
	}
	p.save(commissionCaseKey(item.ID), commissionPayout{Item: item})
	p.risk("已迁入提现历史与预留金额，不复制收款资料密钥、收款账号和可供下载的原打款凭证。")
	return nil
}
func (p *mergePlan) commissions() error {
	var moves []commissionMove
	if e := p.readSource(statementAffiliate, func(rows *sql.Rows) error {
		var raw []byte
		if e := rows.Scan(&raw); e != nil {
			return e
		}
		var row commissionMove
		if json.Unmarshal(raw, &row) != nil || row.ID != int64(len(moves)+1) || row.Amount < 1 || row.Amount > commerceMaxCents {
			return problem(422, "来源佣金序号或金额不完整")
		}
		moves = append(moves, row)
		return nil
	}); e != nil {
		return e
	}
	originalIndex, e := commissionIndexOf(p.src.db)
	if e != nil {
		return e
	}
	if originalIndex.Serial != int64(len(moves)) {
		return problem(409, "佣金总账与明细数量不符")
	}
	before, after := map[string]commissionWallet{}, map[string]commissionWallet{}
	for _, m := range moves {
		from := m.Account
		v := before[from]
		for _, value := range []int64{m.Pending, m.Available, m.Reserved} {
			if value < -m.Amount || value > m.Amount {
				return problem(422, "佣金变动超出原交易金额")
			}
		}
		v.Available += m.Available
		v.Reserved += m.Reserved
		v.Pending += m.Pending
		v.Sequence++
		if v != m.After || v.Reserved < 0 || v.Pending < 0 {
			return problem(409, "来源佣金变动与所附结余不符")
		}
		before[from] = v
		account, e := p.owner(from)
		if e != nil {
			return e
		}
		if account == "" {
			p.note("commission", "", "", "omit", "")
			continue
		}
		key := strconv.FormatInt(m.ID, 10)
		ref := "merge/" + p.stable("commission-move", key)
		add, e := p.once("commission", key, ref, m, false)
		if e != nil {
			return e
		}
		if !add {
			continue
		}
		out, ok := after[account]
		if !ok {
			out, e = commissionWalletFor(p.tx, account)
			if e != nil {
				return e
			}
			p.trace([]any{account, out})
		}
		out.Available += m.Available
		out.Reserved += m.Reserved
		out.Pending += m.Pending
		out.Sequence++
		if out.Reserved < 0 || out.Pending < 0 || out.Available < -maxCommissionBalance || out.Available > maxCommissionBalance || out.Pending > maxCommissionBalance || out.Reserved > maxCommissionBalance || out.Available+out.Pending+out.Reserved > maxCommissionBalance {
			return problem(409, "合并后的佣金权益无法完成对账")
		}
		after[account] = out
		if e = p.mergeEarning(m.Order, from, account); e != nil {
			return e
		}
		if e = p.mergeCase(m.Payout, from, account); e != nil {
			return e
		}
		m.Account = account
		m.Reference = ref
		m.Order = p.name("order", m.Order)
		m.Payout = p.name("payout", m.Payout)
		m.ID = 0
		m.After = commissionWallet{}
		p.amounts.commission.Add(&p.amounts.commission, big.NewInt(m.Pending+m.Available+m.Reserved))
		p.stage(func() error { return postCommissionEntry(p.tx, m, true) })
	}
	for _, id := range slices.Sorted(maps.Keys(p.accounts)) {
		w, e := commissionWalletFor(p.src.db, id)
		if e != nil {
			return e
		}
		if before[id] != w {
			return problem(409, "来源佣金账户与逐笔流水无法对账")
		}
	}
	return nil
}
func (p *mergePlan) finances() error {
	if p.src.db == nil {
		return nil
	}
	for _, step := range []func() error{p.payments, p.orders, p.withdrawals, p.balances, p.commissions} {
		if e := step(); e != nil {
			return e
		}
	}
	return nil
}
