package control

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const (
	commissionRoot             = "commerce/commission/"
	commissionPolicyKey        = commissionRoot + "policy"
	commissionQueueKey         = commissionRoot + "index"
	commissionDuePrefix        = commissionRoot + "due/"
	maxCommissionBalance int64 = 1<<53 - 1
)

type commissionPolicy struct {
	InviteLimit *int   `json:"invite_limit,omitempty"`
	Revision    int64  `json:"revision"`
	Mode        string `json:"mode"`
	BPS         int64  `json:"bps"`
	Schedule    string `json:"schedule"`
	DelayDays   int    `json:"delay_days"`
	Minimum     int64  `json:"minimum"`
	Withdraw    bool   `json:"withdraw"`
	Transfer    bool   `json:"transfer"`
}
type commissionInvite struct {
	Code    string `json:"code"`
	Label   string `json:"label"`
	Active  bool   `json:"active"`
	Created int64  `json:"created"`
}
type commissionMember struct {
	InviteLimit *int               `json:"invite_limit,omitempty"`
	Revision    int64              `json:"revision"`
	BPS         *int64             `json:"bps"`
	Invites     []commissionInvite `json:"invites,omitempty"`
}
type commissionTerms struct {
	Buyer, Sponsor               string
	BPS, Revision, MemberVersion int64
	First                        bool
	DelayDays                    int
}
type commissionEarned struct {
	Terms    commissionTerms `json:"terms"`
	Order    string          `json:"order"`
	Payment  string          `json:"payment"`
	Basis    int64           `json:"basis"`
	Amount   int64           `json:"amount"`
	Created  int64           `json:"created"`
	Release  int64           `json:"release"`
	State    string          `json:"state"`
	Revision int64           `json:"revision"`
	Reason   string          `json:"reason,omitempty"`
}
type commissionWallet struct {
	Sequence  int64 `json:"sequence"`
	Available int64 `json:"available"`
	Reserved  int64 `json:"reserved"`
	Pending   int64 `json:"pending"`
}

func (w commissionWallet) active() bool { return w.Available != 0 || w.Reserved != 0 || w.Pending != 0 }

type commissionMove struct {
	ID        int64            `json:"id"`
	Account   string           `json:"account"`
	Action    string           `json:"action"`
	Order     string           `json:"order,omitempty"`
	Payout    string           `json:"payout,omitempty"`
	Reference string           `json:"reference"`
	Amount    int64            `json:"amount"`
	Available int64            `json:"available"`
	Reserved  int64            `json:"reserved"`
	Pending   int64            `json:"pending"`
	After     commissionWallet `json:"after"`
	Created   int64            `json:"created"`
}
type commissionIndex struct {
	Serial, Active, Deferred int64
	Requests                 []string
}

func commissionWalletKey(account string) string { return commissionRoot + "wallet/" + account }
func commissionProfile(account string) string   { return commissionRoot + "member/" + account }
func commissionEarnKey(order string) string     { return commissionRoot + "earned/" + order }
func commissionCaseKey(id string) string        { return commissionRoot + "payout/" + id }
func commissionEntryKey(id int64) string        { return fmt.Sprintf("%sledger/%020d", commissionRoot, id) }
func commissionLocalKey(account string, sequence int64) string {
	return fmt.Sprintf("%sentries/%s/%020d", commissionRoot, account, sequence)
}
func commissionReleaseKey(row commissionEarned) string {
	return fmt.Sprintf("%s%020d/%s", commissionDuePrefix, row.Release, row.Order)
}
func commissionTermsFor(db persist.DB) (commissionPolicy, error) {
	p := commissionPolicy{Revision: 1, Mode: "legacy", Schedule: "repeat", Minimum: 100}
	e := persist.Load(db, commissionPolicyKey, &p)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return p, e
}
func commissionMemberFor(db persist.DB, account string) (commissionMember, error) {
	p := commissionMember{Revision: 1}
	e := persist.Load(db, commissionProfile(account), &p)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return p, e
}
func commissionWalletFor(db persist.DB, account string) (commissionWallet, error) {
	var p commissionWallet
	e := persist.Load(db, commissionWalletKey(account), &p)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return p, e
}
func commissionIndexOf(db persist.DB) (commissionIndex, error) {
	var p commissionIndex
	e := persist.Load(db, commissionQueueKey, &p)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return p, e
}
func (c commissionPolicy) validate() error {
	if !validInviteLimit(c.InviteLimit) {
		return problem(422, "每户附加邀请码上限须为 0–64")
	}
	if c.Mode != "legacy" && c.Mode != "online_cny" || c.Schedule != "first" && c.Schedule != "repeat" || c.BPS < 0 || c.BPS > 10000 || c.DelayDays < 0 || c.DelayDays > 365 || c.Minimum < 1 || c.Minimum > commerceMaxCents {
		return problem(422, "请核对计佣方式、0–10000 基点、0–365 天确认期和最低提现额")
	}
	return nil
}
func lockedCommission(tx *sql.Tx, buyer string) (*commissionTerms, error) {
	policy, e := commissionTermsFor(tx)
	if e != nil || policy.Mode != "online_cny" {
		return nil, e
	}
	var sponsor sql.NullString
	var enabled bool
	if e = tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", buyer).Scan(&enabled, &sponsor); e != nil {
		return nil, e
	}
	if !enabled || !sponsor.Valid || sponsor.String == "" || sponsor.String == buyer {
		return nil, nil
	}
	allowed, e := tgEnabled(tx, sponsor.String)
	if e != nil || !allowed {
		return nil, e
	}
	member, e := commissionMemberFor(tx, sponsor.String)
	if e != nil {
		return nil, e
	}
	bps := policy.BPS
	if member.BPS != nil {
		bps = *member.BPS
	}
	return &commissionTerms{Buyer: buyer, Sponsor: sponsor.String, Revision: policy.Revision, MemberVersion: member.Revision, BPS: bps, First: policy.Schedule == "first", DelayDays: policy.DelayDays}, nil
}

// Every entry contains signed deltas and the resulting wallet. The account
// index contains immutable pointers to the global sequence. No referral
// movement changes the normal wallet except an explicit conversion.
func postCommission(tx *sql.Tx, m commissionMove) error {
	return postCommissionEntry(tx, m, false)
}

// Imported history rebuilds balances but never schedules a release or a payout.
func postCommissionEntry(tx *sql.Tx, m commissionMove, imported bool) error {
	if m.Account == "" || m.Reference == "" || m.Amount <= 0 || m.Amount > commerceMaxCents || m.Created <= 0 {
		return errors.New("佣金流水缺少金额、账号或来源")
	}
	for _, delta := range []int64{m.Available, m.Reserved, m.Pending} {
		if delta < -m.Amount || delta > m.Amount {
			return errors.New("佣金流水变动超限")
		}
	}
	key := commissionRoot + "posted/" + identity.Hash(m.Reference)
	var previous int64
	if e := persist.Load(tx, key, &previous); e == nil {
		var stored commissionMove
		if e = persist.Load(tx, commissionEntryKey(previous), &stored); e != nil {
			return e
		}
		m.ID, m.After, m.Created = stored.ID, stored.After, stored.Created
		if stored != m {
			return problem(409, "佣金流水与原始请求不一致")
		}
		return nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	w, e := commissionWalletFor(tx, m.Account)
	if e != nil {
		return e
	}
	idx, e := commissionIndexOf(tx)
	if e != nil {
		return e
	}
	if w.active() {
		idx.Active--
	}
	w.Available += m.Available
	w.Pending += m.Pending
	w.Reserved += m.Reserved
	if w.Available < -maxCommissionBalance || w.Available > maxCommissionBalance || w.Pending < 0 || w.Pending > maxCommissionBalance || w.Reserved < 0 || w.Reserved > maxCommissionBalance || w.Available+w.Pending+w.Reserved > maxCommissionBalance {
		return problem(409, "独立佣金账户变动超出可结算范围")
	}
	if w.active() {
		idx.Active++
	}
	if !imported && m.Pending > 0 {
		idx.Deferred++
	} else if !imported && m.Pending < 0 {
		idx.Deferred--
	}
	if idx.Active < 0 || idx.Deferred < 0 {
		return errors.New("佣金账户索引不一致")
	}
	if !imported && m.Action == "withdraw" {
		if len(idx.Requests) >= 1024 {
			return problem(429, "待审核提现较多，请稍后再试")
		}
		idx.Requests = append(idx.Requests, m.Payout)
	} else if !imported && (m.Action == "paid" || m.Action == "reject") {
		at := slices.Index(idx.Requests, m.Payout)
		if at < 0 {
			return errors.New("提现申请未预留")
		}
		idx.Requests = slices.Delete(idx.Requests, at, at+1)
	}
	idx.Serial++
	w.Sequence++
	m.ID, m.After = idx.Serial, w
	if e = persist.Save(tx, commissionEntryKey(m.ID), m); e != nil {
		return e
	}
	if e = persist.Save(tx, commissionLocalKey(m.Account, w.Sequence), m.ID); e != nil {
		return e
	}
	if e = persist.Save(tx, key, m.ID); e != nil {
		return e
	}
	if e = persist.Save(tx, commissionWalletKey(m.Account), w); e != nil {
		return e
	}
	return persist.Save(tx, commissionQueueKey, idx)
}
func qualifyingPayment(row paymentRow, d paymentDetail) bool {
	return row.Live && row.State == "paid" && row.Transaction != "" && d.Delivery == "completed" && d.Business != nil && d.USDT == "" && d.Price.Currency == "CNY" && d.Price.Precision == 2 && d.Price.Minor > 0
}
func firstCommissionOrder(tx *sql.Tx, buyer, order string) (bool, error) {
	key := commissionRoot + "first/" + buyer
	var first string
	if e := persist.Load(tx, key, &first); e == nil {
		return first == order, nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return false, e
	}
	rows, e := tx.Query("SELECT id FROM commerce_orders WHERE account=? AND kind='online' AND state='completed' ORDER BY rowid", buyer)
	if e != nil {
		return false, e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return false, e
		}
		ids = append(ids, id)
	}
	if e = rows.Err(); e != nil {
		return false, e
	}
	first = order
	for _, id := range ids {
		payment, e := paymentForOrder(tx, id)
		if e != nil {
			return false, e
		}
		row, d, e := readPayment(tx, payment)
		if e != nil {
			return false, e
		}
		if qualifyingPayment(row, d) {
			first = id
			break
		}
	}
	return first == order, persist.Save(tx, key, first)
}
func accrueCommission(tx *sql.Tx, o commerceOrder, row paymentRow, d paymentDetail, now int64) error {
	if d.Affiliate == nil || !qualifyingPayment(row, d) {
		return nil
	}
	terms := *d.Affiliate
	if terms.Buyer != o.Account || o.State != "completed" || terms.Sponsor == "" || terms.Sponsor == terms.Buyer || terms.BPS < 0 || terms.BPS > 10000 ||
		o.Kind != "online" || d.Business.Order != o.ID || row.Account != o.Account || d.Price.Minor != d.Price.Total {
		return errors.New("原始收款与计佣订单不一致")
	}
	first, e := firstCommissionOrder(tx, o.Account, o.ID)
	if e != nil {
		return e
	}
	if terms.First && !first {
		return nil
	}
	cents := d.Price.Minor * terms.BPS / 10000
	if cents == 0 {
		return nil
	}
	key := commissionEarnKey(o.ID)
	var old commissionEarned
	if e = persist.Load(tx, key, &old); e == nil {
		if old.Payment != row.ID || old.Terms != terms || old.Amount != cents {
			return errors.New("佣金来源与历史不一致")
		}
		return nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	entry := commissionEarned{Terms: terms, Order: o.ID, Payment: row.ID, Basis: d.Price.Minor, Amount: cents, Created: now, Release: now + int64(terms.DelayDays)*86400, State: "confirmed", Revision: 1}
	move := commissionMove{Account: terms.Sponsor, Action: "earn", Order: o.ID, Amount: cents, Available: cents, Reference: "earn/" + o.ID, Created: now}
	if terms.DelayDays > 0 {
		entry.State = "pending"
		move.Pending, move.Available = cents, 0
		if e = persist.Save(tx, commissionReleaseKey(entry), o.ID); e != nil {
			return e
		}
	}
	if e = postCommission(tx, move); e != nil {
		return e
	}
	if e = persist.Save(tx, key, entry); e != nil {
		return e
	}
	return audit(tx, "system", "commission_"+entry.State, o.ID)
}
func matureCommissions(tx *sql.Tx, now int64) error {
	idx, e := commissionIndexOf(tx)
	if e != nil || idx.Deferred == 0 {
		return e
	}
	before := fmt.Sprintf("%s%020d", commissionDuePrefix, now+1)
	rows, e := tx.Query("SELECT k FROM kv WHERE k LIKE 'commerce/commission/due/%' AND k<? ORDER BY k LIMIT 64", before)
	if e != nil {
		return e
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if e = rows.Scan(&key); e != nil {
			return e
		}
		keys = append(keys, key)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	for _, key := range keys {
		_, id, ok := strings.Cut(strings.TrimPrefix(key, commissionDuePrefix), "/")
		if !ok || !commerceKey.MatchString(id) {
			return errors.New("待确认佣金索引异常")
		}
		var record commissionEarned
		if e = persist.Load(tx, commissionEarnKey(id), &record); e != nil {
			return e
		}
		if record.State != "pending" || record.Release > now || commissionReleaseKey(record) != key {
			return errors.New("待确认佣金状态已变化")
		}
		move := commissionMove{Account: record.Terms.Sponsor, Action: "confirm", Order: id, Amount: record.Amount, Available: record.Amount, Pending: -record.Amount, Reference: "confirm/" + id, Created: now}
		if e = postCommission(tx, move); e != nil {
			return e
		}
		record.Revision++
		record.State = "confirmed"
		if e = persist.Save(tx, commissionEarnKey(id), record); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM kv WHERE k=?", key); e != nil {
			return e
		}
		if e = audit(tx, "system", "commission_confirm", id); e != nil {
			return e
		}
	}
	return nil
}

func reverseCommission(tx *sql.Tx, order string, revision int64, reason string, now int64) error {
	if !commerceKey.MatchString(order) || !commerceText(reason, 160) {
		return problem(422, "请核对原订单并填写人工冲正原因")
	}
	var record commissionEarned
	if e := persist.Load(tx, commissionEarnKey(order), &record); e != nil {
		return e
	}
	if record.Order != order || record.Revision != revision || record.State != "confirmed" && record.State != "pending" {
		return problem(409, "该佣金已更新或已冲正")
	}
	move := commissionMove{Account: record.Terms.Sponsor, Order: order, Action: "reverse", Amount: record.Amount, Reference: "reverse/" + order, Created: now}
	if record.State == "pending" {
		move.Pending = -record.Amount
		if _, e := tx.Exec("DELETE FROM kv WHERE k=?", commissionReleaseKey(record)); e != nil {
			return e
		}
	} else {
		move.Available = -record.Amount
	}
	if e := postCommission(tx, move); e != nil {
		return e
	}
	record.State, record.Reason = "reversed", reason
	record.Revision++
	if e := persist.Save(tx, commissionEarnKey(order), record); e != nil {
		return e
	}
	return audit(tx, "admin", "commission_reverse", order)
}
