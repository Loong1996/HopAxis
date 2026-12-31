package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A hold encumbers existing cents. It is not deducted from the account
// or included in revenue until the normal, idempotent meter order settles.
const meterPoolsKey = "meter-credit/v1/bindings"
const meterHoldsPrefix = "meter-credit/v1/holds/"

func meterPoolID(grant string) string { return identity.Hash("hopaxis/meter-credit/v1/" + grant)[:24] }

func meterPools(db persist.DB) (map[string]spec.SharedBinding, error) {
	var pools map[string]spec.SharedBinding
	if e := tgLoad(db, meterPoolsKey, &pools); e != nil {
		return nil, e
	}
	for id, b := range pools {
		if id == "" || b.ID != meterPoolID(id) || !b.Policy.MeterCredit() || b.Policy.Validate(false) != nil {
			return nil, errors.New("按量离线额度索引损坏")
		}
	}
	return pools, nil
}

func checkMeterBindings(tx *sql.Tx, next snapshot) error {
	pools, e := meterPools(tx)
	if e != nil {
		return e
	}
	want := make(map[string]spec.SharedBinding, len(pools))
	for _, s := range next.Catalog.Services {
		if b, ok := pools[s.MeterGrant()]; ok {
			want[s.ID] = b
		}
	}
	for _, l := range next.Plan.Listeners {
		b, ok := want[l.ServiceID]
		required := ok && l.Role == "entry"
		found := false
		for _, v := range l.Shared {
			if !v.Policy.MeterCredit() {
				continue
			}
			if !required || found || v.ID != b.ID || !v.Policy.Equal(b.Policy) {
				return problem(409, "按量离线额度绑定与当前授权不一致")
			}
			found = true
		}
		if required && !found {
			return problem(409, "线路缺少按量离线额度，请重新预览")
		}
	}
	return nil
}

func meterHolds(db persist.DB, account string) (map[string]int64, int64, error) {
	var holds map[string]int64
	if e := tgLoad(db, meterHoldsPrefix+account, &holds); e != nil {
		return nil, 0, e
	}
	total, e := sumMeterHolds(holds)
	return holds, total, e
}
func sumMeterHolds(holds map[string]int64) (int64, error) {
	var total int64
	for id, v := range holds {
		if id == "" || v < 0 || v > commerceMaxCents-total {
			return 0, errors.New("按量预留记录无效")
		}
		total += v
	}
	return total, nil
}

func guardMeterHolds(db persist.DB, account string, after int64) error {
	_, held, e := meterHolds(db, account)
	if e != nil {
		return e
	}
	if after < held {
		return problem(409, "可用余额不足，按量离线预留不能用于其他支出")
	}
	return nil
}

func (w *meteredWallet) available(grant string) int64 {
	if w == nil {
		return 0
	}
	return w.balance - w.held + w.holds[grant]
}

func (w *meteredWallet) hold(tx *sql.Tx, account, id string, cents int64, release bool) error {
	if id == "" || cents < 0 || cents > w.available(id) || release && cents != 0 {
		return problem(409, "按量预留余额不足或额度无效")
	}
	if w.holds == nil {
		w.holds = map[string]int64{}
	}
	old, ok := w.holds[id]
	if !release && ok && old == cents {
		return nil
	}
	w.held += cents - old
	if release {
		delete(w.holds, id)
	} else {
		w.holds[id] = cents
	}
	if len(w.holds) == 0 {
		_, e := tx.Exec("DELETE FROM kv WHERE k=?", meterHoldsPrefix+account)
		return e
	}
	return persist.Save(tx, meterHoldsPrefix+account, w.holds)
}

type meterCredit struct {
	Account   string
	ID        string
	Rate      meteredRate
	Direction string
	Target    int64
}

func (g *meteredGrant) credit(direction string) meterCredit {
	return meterCredit{g.Account, g.ID, g.Rate, direction, g.ReserveCents}
}
func (s *selfSeat) credit() meterCredit {
	return meterCredit{s.Account, s.ID, s.Rate, s.Direction, s.ReserveCents}
}

// The node's ceiling is cumulative. Replaying an ACK or recomputing a
// settlement therefore cannot mint the same allowance twice. For max per
// day, reserve against both directions and give back only the overlap in
// already reported days. A per-lane max across days would over-authorize.
func (m meterCredit) ceiling(orders map[string]meteredOrder, held int64) (cap, reported uint64, gap bool, err error) {
	if !m.Rate.valid() || held < 0 || held > commerceMaxCents {
		return 0, 0, false, errors.New("按量离线计价参数无效")
	}
	cents := big.NewInt(held)
	var overlap uint64
	var fractions []int64
	numerator := (m.Rate.Price*1000 + m.Rate.PriceMilli) * m.Rate.Multiplier
	if m.Direction == "total2" {
		numerator *= 2
	}
	price, unit := big.NewInt(numerator), big.NewInt(m.Rate.denominator())
	for _, o := range orders {
		if o.Paid < 0 || o.Paid > o.Cost || o.Cost > commerceMaxCents {
			return 0, 0, false, errors.New("按量历史实付无效")
		}
		cents.Add(cents, big.NewInt(o.Paid))
		gap = gap || o.Gap
		a, b := o.RX, o.TX
		switch m.Direction {
		case "upload":
			b = 0
		case "download":
			a = 0
		case "total", "total2", "max":
		default:
			return 0, 0, false, errors.New("按量计费方向无效")
		}
		if a > spec.MaxMeterCredit-reported || b > spec.MaxMeterCredit-reported-a {
			return 0, 0, false, errors.New("按量累计字节超出额度范围")
		}
		reported += a + b
		billed := a + b
		if m.Direction == "max" {
			billed = max(a, b)
			overlap += min(a, b)
		}
		if m.Rate.PriceMilli == 0 && billed > 0 {
			x := new(big.Int).SetUint64(billed)
			x.Mul(x, price)
			if n := x.Mod(x, unit).Int64(); n != 0 {
				fractions = append(fractions, n)
			}
		}
	}
	n := cents.Mul(cents, unit)
	if m.Rate.PriceMilli == 0 {
		// Legacy bills round down each UTC day separately. Late usage can
		// first fill the largest daily remainders. At most 'held' such
		// remainders can contribute to the next 'held' whole cents.
		// Charging every old fraction forever could strand a tiny hold.
		n.Mul(big.NewInt(held), unit)
		slices.Sort(fractions)
		for i := int64(0); i < min(held, int64(len(fractions))); i++ {
			n.Sub(n, big.NewInt(fractions[len(fractions)-1-int(i)]))
		}
		overlap = reported
	}
	// Reach the first byte that completes a cent. Every supported tariff
	// charges less than a cent per byte, including double accounting.
	n.Add(n, big.NewInt(numerator-1))
	n.Quo(n, price)
	n.Add(n, new(big.Int).SetUint64(overlap))
	if !n.IsUint64() || n.Uint64() > spec.MaxMeterCredit {
		return spec.MaxMeterCredit, reported, gap, nil
	}
	return n.Uint64(), reported, gap, nil
}

func (m meterCredit) start(tx *sql.Tx, w *meteredWallet, plan *spec.Plan, preview bool) (int64, error) {
	if m.Target == 0 {
		return 0, nil
	}
	if m.Target < 0 || m.Target > commerceMaxCents || !w.enabled {
		return 0, problem(422, "请检查按量预留上限及账户状态")
	}
	if _, ok := w.holds[m.ID]; ok {
		return 0, problem(409, "上次离线额度尚未收回或结清")
	}
	amount := min(m.Target, w.available(""))
	if amount <= 0 {
		return 0, problem(409, "当前没有可预留的可用余额")
	}
	pools, e := meterPools(tx)
	if e != nil {
		return 0, e
	}
	if _, ok := pools[m.ID]; ok {
		return 0, problem(409, "离线额度尚未收回")
	}
	if pools == nil {
		pools = map[string]spec.SharedBinding{}
	}
	b := spec.SharedBinding{ID: meterPoolID(m.ID), Policy: spec.MeterCreditPolicy(m.Direction)}
	p, e := loadBudget(tx, b.ID)
	if e != nil {
		return 0, e
	}
	if e = resetBudget(&p, b.Policy, time.Now()); e != nil {
		return 0, e
	}
	orders, e := meteredOrders(tx, m.ID)
	if e != nil {
		return 0, e
	}
	cap, reported, gap, e := m.ceiling(orders, amount)
	if e != nil {
		return 0, e
	}
	if gap || !p.creditClosed(reported) || cap <= reported {
		return 0, problem(409, "上次按量额度仍在核对或已达累计上限")
	}
	if preview {
		return amount, nil
	}
	pools[m.ID] = b
	if e = persist.Save(tx, meterPoolsKey, pools); e != nil {
		return 0, e
	}
	plan.MeterPools = pools
	p.CreditCap = cap
	if e = persist.Save(tx, sharedKey(b.ID), p); e != nil {
		return 0, e
	}
	if e = w.hold(tx, m.Account, m.ID, amount, false); e != nil {
		return 0, e
	}
	if e = audit(tx, "system", "meter_hold", m.ID); e != nil {
		return 0, e
	}
	return amount, nil
}

func (p *budgetLedger) creditClosed(reported uint64) bool {
	used, held := p.totals()
	if used[0] != reported || used != held || used[1] != 0 {
		return false
	}
	for _, member := range p.Members {
		if !member.Closed || member.Gap {
			return false
		}
	}
	return true
}

func (m meterCredit) refresh(tx *sql.Tx, w *meteredWallet, orders map[string]meteredOrder, closed, refill bool) error {
	if m.Target == 0 {
		return nil
	}
	amount, active := w.holds[m.ID]
	if !active {
		if closed {
			return nil
		}
		return problem(409, "按量离线预留记录缺失")
	}
	id := meterPoolID(m.ID)
	p, e := loadBudget(tx, id)
	if e != nil {
		return e
	}
	if !p.Policy.MeterCredit() || p.Members == nil {
		return problem(409, "按量离线额度账本缺失")
	}
	cap, reported, gap, e := m.ceiling(orders, amount)
	if e != nil {
		return e
	}
	used, held := p.totals()
	if closed {
		if gap || !p.creditClosed(reported) {
			return nil
		}
		for _, o := range orders {
			if o.Paid != o.Cost {
				return nil
			}
		}
		return m.release(tx, w, p)
	}
	if gap || !refill || !w.enabled || reported > used[0] {
		return nil
	}
	for _, v := range p.Members {
		if v.Gap {
			return nil
		}
	}
	if next := min(m.Target, w.available(m.ID)); next > amount {
		if e = w.hold(tx, m.Account, m.ID, next, false); e != nil {
			return e
		}
		cap, _, _, e = m.ceiling(orders, next)
		if e != nil {
			return e
		}
	}
	if cap < held[0] || cap < p.CreditCap {
		return problem(409, "离线额度低于已分配份额")
	}
	if cap > p.CreditCap {
		p.CreditCap = cap
		if e = persist.Save(tx, sharedKey(id), p); e != nil {
			return e
		}
		for node, member := range p.Members {
			if !member.Closed {
				persist.Notify(tx, "task", node)
			}
		}
	}
	return nil
}

func (m meterCredit) view(db persist.DB, row map[string]any) error {
	if m.Target == 0 {
		return nil
	}
	holds, _, e := meterHolds(db, m.Account)
	if e != nil {
		return e
	}
	p, e := loadBudget(db, meterPoolID(m.ID))
	if e != nil {
		return e
	}
	used, held := p.totals()
	amount, active := holds[m.ID]
	gap := false
	for _, v := range p.Members {
		gap = gap || v.Gap
	}
	row["offline_reserve_cents"] = m.Target
	row["offline_credit"] = map[string]any{
		"held_cents": amount, "released": !active, "gap": gap,
		"remaining": p.CreditCap - min(p.CreditCap, used[0]), "unreported": held[0] - min(held[0], used[0]),
	}
	return nil
}

// Return customer-specific spendable funds without exposing other grants.
// A large admin list takes a single extra read, not one query per account.
func showMeterBalances(tx *sql.Tx, accounts []map[string]any) error {
	if len(accounts) == 0 {
		return nil
	}
	totals := map[string]int64{}
	if len(accounts) == 1 {
		uid := accounts[0]["id"].(string)
		_, n, e := meterHolds(tx, uid)
		if e != nil {
			return e
		}
		totals[uid] = n
	} else {
		rows, e := tx.Query("SELECT k,v FROM kv WHERE k LIKE 'meter-credit/v1/holds/%'")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var b []byte
			if e = rows.Scan(&id, &b); e != nil {
				return e
			}
			var holds map[string]int64
			if e = json.Unmarshal(b, &holds); e != nil {
				return e
			}
			v, e := sumMeterHolds(holds)
			if e != nil {
				return e
			}
			totals[strings.TrimPrefix(id, meterHoldsPrefix)] = v
		}
		if e = rows.Err(); e != nil {
			return e
		}
	}
	for _, row := range accounts {
		amount := totals[row["id"].(string)]
		if amount == 0 {
			continue
		}
		current, ok := row["cents"].(int64)
		if !ok || current < amount {
			return problem(409, "请核对账户余额和按量离线预留")
		}
		row["reserved_cents"] = amount
		row["available_cents"] = current - amount
	}
	return nil
}
