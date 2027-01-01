package control

import (
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type commerceCode struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Amount    int64  `json:"amount"`
	Remaining int64  `json:"remaining"`
	Expires   int64  `json:"expires"`
	Created   int64  `json:"created,omitempty"`
}

func commerceMakeCode(tx *sql.Tx, c commerceCode) (any, error) {
	if c.Expires <= time.Now().Unix() || c.Expires > time.Now().AddDate(10, 0, 0).Unix() || c.Remaining < 1 || c.Remaining > 10000 || c.Amount <= 0 || c.Amount > commerceMaxCents {
		return nil, problem(422, "请核对额度、有效期和发放数量")
	}
	if c.Kind != "credit" && c.Kind != "discount" || c.Kind == "discount" && c.Amount > 10000 {
		return nil, problem(422, "抵扣比例须为 1–10000 个基点")
	}
	if c.Kind == "discount" {
		if e := discountEnabled(tx); e != nil {
			return nil, e
		}
	}
	raw := identity.Random()
	id := identity.Random()
	_, e := tx.Exec("INSERT INTO commerce_codes VALUES(?,?,?,?,?,?,?)", id, identity.Hash(raw), c.Kind, c.Amount, c.Remaining, c.Expires, time.Now().Unix())
	if e != nil {
		return nil, e
	}
	return map[string]string{"id": id, "code": raw}, nil
}
func commerceUseCode(tx *sql.Tx, user, raw, kind, ref string) (int64, error) {
	if kind == "discount" {
		return 0, problem(422, "请在确认套餐和价格后使用抵扣码")
	}
	var id string
	var amount int64
	e := tx.QueryRow("SELECT id,amount FROM commerce_codes WHERE digest=? AND kind=? AND remaining>0 AND expires>?", identity.Hash(raw), kind, time.Now().Unix()).Scan(&id, &amount)
	if e != nil {
		return 0, problem(409, "券码无效、过期或已用完")
	}
	if e = activeVoucher(tx, id); e != nil {
		return 0, e
	}
	r, e := tx.Exec("INSERT OR IGNORE INTO commerce_code_uses(coupon,account,ref) VALUES(?,?,?)", id, user, ref)
	if e != nil {
		return 0, e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return 0, problem(409, "该账号已使用此券")
	}
	_, e = tx.Exec("UPDATE commerce_codes SET remaining=remaining-1 WHERE id=?", id)
	return amount, e
}
func commerceRedeem(tx *sql.Tx, user, raw string) error {
	if !commerceKey.MatchString(raw) {
		return problem(422, "请检查兑换码")
	}
	ref := "redeem/" + user + "/" + identity.Hash(raw)
	var n int
	if e := tx.QueryRow("SELECT count(*) FROM commerce_ledger WHERE ref=?", ref).Scan(&n); e != nil {
		return e
	}
	if n > 0 {
		return nil
	}
	amount, e := commerceUseCode(tx, user, raw, "credit", ref)
	if e != nil {
		return e
	}
	return commerceMove(tx, user, ref, "redeem", "余额兑换", amount)
}

func commerceWithdraw(tx *sql.Tx, user, key string, amount int64) error {
	c, e := commerceConfig(tx)
	if e != nil {
		return e
	}
	if !c.Withdrawal {
		return problem(409, "当前未开放返佣提现")
	}
	if !commerceKey.MatchString(key) || amount <= 0 || amount > commerceMaxCents {
		return problem(422, "请检查提现金额或请求标识")
	}
	id := identity.Hash(user + "/" + key)
	var existing int64
	e = tx.QueryRow("SELECT amount FROM commerce_withdrawals WHERE id=?", id).Scan(&existing)
	if e == nil {
		if existing != amount {
			return problem(409, "提现请求与原记录不一致")
		}
		return nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	var available int64
	e = tx.QueryRow("SELECT IFNULL(SUM(delta),0) FROM commerce_ledger WHERE account=? AND kind IN ('commission','withdraw','release')", user).Scan(&available)
	if e != nil {
		return e
	}
	if amount > available {
		return problem(409, "可提返佣不足")
	}
	if e = commerceMove(tx, user, "withdraw/"+id, "withdraw", "申请提现", -amount); e != nil {
		return e
	}
	now := time.Now().Unix()
	_, e = tx.Exec("INSERT INTO commerce_withdrawals VALUES(?,?,?,'pending',?,?)", id, user, amount, now, now)
	return e
}
func commerceSettleWithdrawal(tx *sql.Tx, id string, paid bool) error {
	var user, state string
	var amount int64
	if e := tx.QueryRow("SELECT account,amount,state FROM commerce_withdrawals WHERE id=?", id).Scan(&user, &amount, &state); e != nil {
		return e
	}
	next := "rejected"
	if paid {
		next = "paid"
	}
	if state == next {
		return nil
	}
	if state != "pending" {
		return problem(409, "该申请已处理")
	}
	if !paid {
		if e := commerceMove(tx, user, "release/"+id, "release", "提现退回", amount); e != nil {
			return e
		}
	}
	_, e := tx.Exec("UPDATE commerce_withdrawals SET state=?,updated=? WHERE id=?", next, time.Now().Unix(), id)
	return e
}

func (s *Server) commerceTickets(tx *sql.Tx, actor, id, subject, body, action string) (any, error) {
	c, e := commerceConfig(tx)
	if e != nil {
		return nil, e
	}
	if !c.Tickets {
		return nil, problem(409, "当前未开启工单支持")
	}
	now := time.Now().Unix()
	if action == "create" {
		if actor == "admin" || !commerceText(subject, 100) || !commerceText(body, 4000) {
			return nil, problem(422, "请填写工单主题和内容")
		}
		var recent int
		if e = tx.QueryRow("SELECT COUNT(*) FROM commerce_tickets WHERE account=? AND updated>?", actor, now-3600).Scan(&recent); e != nil {
			return nil, e
		}
		if recent >= 15 {
			return nil, problem(429, "工单过于频繁，请稍后重试")
		}
		id = identity.Random()
		if _, e = tx.Exec("INSERT INTO commerce_tickets VALUES(?, ?, ?, 'open', ?)", id, actor, subject, now); e != nil {
			return nil, e
		}
	}
	var owner, state string
	if e = tx.QueryRow("SELECT account,state FROM commerce_tickets WHERE id=?", id).Scan(&owner, &state); e != nil {
		return nil, e
	}
	if actor != "admin" && actor != owner {
		return nil, problem(404, "未找到工单")
	}
	if action == "close" {
		if state == "closed" {
			return nil, nil
		}
		before, count, e := ticketInfo(tx, id)
		if e != nil {
			return nil, e
		}
		if state != "resolved" && before.Rating != 0 {
			before.archiveRating()
			if e = persist.Save(tx, "ticket/v1/"+id, before); e != nil {
				return nil, e
			}
		}
		if _, e = tx.Exec("UPDATE commerce_tickets SET state='closed',updated=? WHERE id=?", now, id); e != nil {
			return nil, e
		}
		return nil, s.ticketPublicEvent(tx, actor, owner, id, action, before.Revision+"/"+strconv.Itoa(count))
	}
	if action != "reply" && action != "create" || ticketFinished(state) || !commerceText(body, 4000) {
		return nil, problem(422, "工单已结束或回复内容无效")
	}
	state = "open"
	if actor == "admin" {
		state = "answered"
	}
	var count int
	if e = tx.QueryRow("SELECT count(*) FROM commerce_replies WHERE ticket=?", id).Scan(&count); e != nil {
		return nil, e
	}
	if count >= 100 {
		return nil, problem(409, "该工单已满，请新建工单")
	}
	if _, e = tx.Exec("INSERT INTO commerce_replies(ticket,actor,body,at) VALUES(?,?,?,?)", id, actor, body, now); e != nil {
		return nil, e
	}
	if _, e = tx.Exec("UPDATE commerce_tickets SET state=?,updated=? WHERE id=?", state, now, id); e != nil {
		return nil, e
	}
	return map[string]string{"id": id}, s.ticketPublicEvent(tx, actor, owner, id, action, strconv.Itoa(count+1))
}

func commerceTickets(tx *sql.Tx, actor, id, subject, body, action string) (any, error) {
	return (*Server)(nil).commerceTickets(tx, actor, id, subject, body, action)
}
