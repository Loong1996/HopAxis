package control

import (
	"cmp"
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// On a hard stop the wallet can be ahead of the last durable sample. The
// high-water mark is a spending bound, never evidence of a billable byte.
// Only a fully retired wallet can be released, including by an administrator.
func (m meterCredit) release(tx *sql.Tx, w *meteredWallet, p budgetLedger) error {
	id := meterPoolID(m.ID)
	pools, e := meterPools(tx)
	if e != nil {
		return e
	}
	if pools[m.ID].ID != id {
		return problem(409, "预留记录与当前授权不一致")
	}
	if !p.returned() {
		return problem(409, "入口尚未确认归还全部额度")
	}
	delete(pools, m.ID)
	if e = persist.Save(tx, meterPoolsKey, pools); e != nil {
		return e
	}
	if e = w.hold(tx, m.Account, m.ID, 0, true); e != nil {
		return e
	}
	used, _ := p.totals()
	p.CreditCap = used[0]
	if e = persist.Save(tx, sharedKey(id), p); e != nil {
		return e
	}
	return audit(tx, "system", "meter_hold_released", m.ID)
}

func (p budgetLedger) returned() bool {
	if !p.Policy.MeterCredit() || p.Members == nil {
		return false
	}
	for _, v := range p.Members {
		if !v.Closed || v.Used != v.Held || v.Used != v.Desired {
			return false
		}
	}
	return true
}

type meterReview struct {
	ID       string `json:"id"`
	Account  string `json:"account"`
	Name     string `json:"name"`
	Held     int64  `json:"held_cents"`
	Recorded uint64 `json:"recorded"`
	Metered  uint64 `json:"metered"`
	Proof    string `json:"proof"`
}

type meterClosing struct {
	meterCredit
	grant *meteredGrant
	seat  *selfSeat
	name  string
}

// Search the small set of still-encumbered grants, not all past orders.
// Revalidate the exact proof in the transaction consuming the second factor.
func meterClosings(tx *sql.Tx, grants []*meteredGrant, only string) ([]meterClosing, selfMeterBook, error) {
	pools, e := meterPools(tx)
	if e != nil || len(pools) == 0 {
		return nil, selfMeterBook{}, e
	}
	pending := func(id string) bool { return pools[id].ID != "" && (only == "" || only == id) }
	var out []meterClosing
	for _, g := range grants {
		if g.End != "" && g.Job == "" && g.Due == 0 && g.ReserveCents > 0 && g.WaivedAt == 0 && pending(g.ID) {
			out = append(out, meterClosing{meterCredit: g.credit(g.billingDirection()), grant: g, name: g.Name})
		}
	}
	book, e := selfBillingBook(tx)
	if e != nil {
		return nil, book, e
	}
	for _, s := range book.Seats {
		if s.ClosedAt != 0 && s.Due == 0 && s.ReserveCents > 0 && s.WaivedAt == 0 && pending(s.ID) {
			out = append(out, meterClosing{meterCredit: s.credit(), seat: s, name: s.Name})
		}
	}
	return out, book, nil
}

func (m meterClosing) proof(tx *sql.Tx) (meterReview, budgetLedger, error) {
	var item meterReview
	p, e := loadBudget(tx, meterPoolID(m.ID))
	if e != nil || !p.returned() {
		return item, p, e
	}
	holds, _, e := meterHolds(tx, m.Account)
	if e != nil {
		return item, p, e
	}
	amount, ok := holds[m.ID]
	if !ok {
		return item, p, nil
	}
	orders, e := meteredOrders(tx, m.ID)
	if e != nil {
		return item, p, e
	}
	for _, o := range orders {
		if o.Cost != o.Paid {
			return item, p, nil
		}
	}
	_, reported, gap, e := m.ceiling(orders, amount)
	if e != nil || !gap && p.creditClosed(reported) {
		return item, p, e
	}
	used, _ := p.totals()
	item = meterReview{ID: m.ID, Account: m.Account, Name: m.name, Held: amount, Recorded: used[0], Metered: reported}
	item.Proof = memberHash([]any{m.meterCredit, item, p, orders})
	return item, p, nil
}

func meterReviews(tx *sql.Tx, grants []*meteredGrant) ([]meterReview, error) {
	pending, _, e := meterClosings(tx, grants, "")
	if e != nil {
		return nil, e
	}
	var rows []meterReview
	for _, m := range pending {
		r, _, e := m.proof(tx)
		if e != nil {
			return nil, e
		}
		if r.ID != "" {
			rows = append(rows, r)
		}
	}
	slices.SortFunc(rows, func(a, b meterReview) int { return cmp.Compare(a.ID, b.ID) })
	return rows, nil
}

// Reject a stale review when real, unbilled data has arrived since the
// last scan. No administrator choice can turn estimated usage into a debit.
func (m meterClosing) caughtUp(tx *sql.Tx) error {
	var all map[string]map[string]meteredOrder
	var e error
	today := time.Now().UTC().Format(time.DateOnly)
	if m.grant != nil {
		all, e = meteredSamples(tx, []*meteredGrant{m.grant}, "", today)
	} else {
		all, e = selfMeterSamples(tx, selfMeterBook{Seats: map[string]*selfSeat{m.ID: m.seat}}, "0001-01-01", today)
	}
	if e != nil {
		return e
	}
	orders, e := meteredOrders(tx, m.ID)
	if e != nil {
		return e
	}
	for day, s := range all[m.ID] {
		v := orders[day]
		if !v.Gap && (s.Gap || v.RX != s.RX || v.TX != s.TX || v.Reported != s.Reported) {
			return problem(409, "有新用量到达，请先完成结算再复核")
		}
	}
	return nil
}

func (s *Server) releaseMeterCredit(r *http.Request) (any, error) {
	var q struct {
		lifecycleApproval
		ID    string `json:"id"`
		Proof string `json:"proof"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if q.ID == "" || len(q.ID) > 128 || !databaseSHA.MatchString(q.Proof) {
		return nil, problem(422, "请提交待核对的按量授权和完整复核凭据")
	}
	return nil, s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "请等待当前线路作业完成")
		}
		grants, e := meteredLoad(tx)
		if e != nil {
			return e
		}
		pending, book, e := meterClosings(tx, grants, q.ID)
		if e != nil {
			return e
		}
		conflict := problem(409, "用量或额度归还状态已改变，请重新核对")
		if len(pending) != 1 {
			return conflict
		}
		m := pending[0]
		item, p, e := m.proof(tx)
		if e != nil {
			return e
		}
		if item.ID != q.ID || !identity.Matches(q.Proof, item.Proof) {
			return conflict
		}
		var index map[string]allocationPolicy
		if e = tgLoad(tx, allocationIndexKey, &index); e != nil {
			return e
		}
		if len(index[meterPoolID(m.ID)].Nodes) > 0 {
			return conflict
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		for _, v := range cur.Catalog.Services {
			if v.MeterGrant() == q.ID && !v.Disabled {
				return conflict
			}
		}
		if e = m.caughtUp(tx); e != nil {
			return e
		}
		w, e := meteredBalance(tx, m.Account)
		if e != nil {
			return e
		}
		if e = m.release(tx, w, p); e != nil {
			return e
		}
		now := time.Now().Unix()
		if m.seat != nil {
			m.seat.WaivedAt = now
			e = persist.Save(tx, selfMeterKey, book)
		} else {
			m.grant.WaivedAt = now
			e = persist.Save(tx, meteredKey, grants)
		}
		if e != nil {
			return e
		}
		if e = persist.Save(tx, "meter-credit/v1/waiver/"+m.ID, item); e != nil {
			return e
		}
		return audit(tx, "admin", "meter_late_charge_waived", m.ID)
	})
}
