package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Active seats are a projection of committed subscriptions and durable pending
// orders, including those created before inventory support. If a subscription
// expires during renewal, the pending order continues to hold the same seat.
const activeSeats = "SELECT plan,count(*) FROM commerce_subscriptions WHERE expires>? GROUP BY plan"
const heldSeats = `SELECT o.plan,count(*) FROM commerce_orders o WHERE o.state IN ('pending','awaiting') AND o.kind IN ('purchase','gift','renew','online','redeem','contract')
 AND NOT EXISTS (SELECT 1 FROM commerce_subscriptions s WHERE s.account=o.account AND s.plan=o.plan AND s.expires>?) GROUP BY o.plan`

type seatCount struct {
	Used, Reserved int
}

func countSeats(tx *sql.Tx, now int64) (map[string]seatCount, error) {
	counts := make(map[string]seatCount)
	for _, query := range []string{activeSeats, heldSeats} {
		rows, err := tx.Query(query, now)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var plan string
			var n int
			if err = rows.Scan(&plan, &n); err != nil {
				rows.Close()
				return nil, err
			}
			v := counts[plan]
			if query == activeSeats {
				v.Used = n
			} else {
				v.Reserved = n
			}
			counts[plan] = v
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return counts, nil
}

// Sold plans are opt-in at publication. A hold is keyed by the original
// order, survives delayed settlement and is consumed exactly once inside
// the same savepoint as the subscription or refund.
type soldInventory struct {
	Sold  int64
	Holds map[string]int
}

func soldKey(id string) string { return "commerce-sold/" + id }

func (s soldInventory) reserved() int64 {
	var n int64
	for _, qty := range s.Holds {
		n += int64(qty)
	}
	return n
}

func (p commercePlan) cumulative() bool {
	return p.StockMode == "sold" || p.StockMode == "subscription"
}

func (p commercePlan) maxStock() int {
	if p.cumulative() {
		return 1_000_000_000
	}
	return 5000
}

func (p commercePlan) reserve(tx *sql.Tx, order commerceOrder, oldUntil, now int64) error {
	if p.cumulative() {
		var s soldInventory
		if err := persist.Load(tx, soldKey(p.ID), &s); err != nil {
			return err
		}
		qty := order.Term.Quantity
		// A renewal (even after expiry) consumes no new inventory. Keep
		// a zero hold to distinguish it from a lost reservation at settlement.
		if p.StockMode == "subscription" {
			qty = 1
			if oldUntil > 0 {
				qty = 0
			}
		}
		if p.Stock > 0 && s.Sold+s.reserved()+int64(qty) > int64(p.Stock) {
			return problem(409, "套餐剩余库存不足，请刷新并核对购买期数")
		}
		if s.Holds == nil {
			s.Holds = map[string]int{}
		}
		s.Holds[order.ID] = qty
		return persist.Save(tx, soldKey(p.ID), s)
	}
	if p.Stock > 0 && oldUntil <= now {
		counts, err := countSeats(tx, now)
		if err != nil {
			return err
		}
		if n := counts[p.ID]; n.Used+n.Reserved >= p.Stock {
			return problem(409, "该套餐库存不足")
		}
	}
	return nil
}

func settleInventory(tx *sql.Tx, o commerceOrder) error {
	if o.Kind != "purchase" && o.Kind != "gift" && o.Kind != "renew" && o.Kind != "online" && o.Kind != "redeem" {
		return nil
	}
	p, err := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", o.Plan)
	if err != nil || !p.cumulative() {
		return err
	}
	var s soldInventory
	if err = persist.Load(tx, soldKey(o.Plan), &s); err != nil {
		return err
	}
	qty, found := s.Holds[o.ID]
	if !found || qty < 0 || p.StockMode == "sold" && qty == 0 || p.StockMode == "subscription" && qty > 1 {
		return errors.New("套餐订单缺少库存预占记录")
	}
	delete(s.Holds, o.ID)
	if o.State == "completed" {
		s.Sold += int64(qty)
	}
	return persist.Save(tx, soldKey(o.Plan), s)
}

func stockRemaining(stock int, used, reserved int64) int64 {
	if stock == 0 {
		return -1
	}
	return max(0, int64(stock)-used-reserved)
}

func (p commercePlan) inventory(tx *sql.Tx, n seatCount, admin bool) (map[string]any, error) {
	mode := "active"
	used, reserved := int64(n.Used), int64(n.Reserved)
	if p.cumulative() {
		var s soldInventory
		if err := persist.Load(tx, soldKey(p.ID), &s); err != nil {
			return nil, err
		}
		mode, used, reserved = p.StockMode, s.Sold, s.reserved()
	}
	view := map[string]any{"mode": mode, "remaining": stockRemaining(p.Stock, used, reserved)}
	if admin {
		view["used"], view["reserved"] = used, reserved
	}
	return view, nil
}

type planRestock struct {
	ID       string `json:"id"`
	Previous int    `json:"previous"`
	Stock    int    `json:"stock"`
}

// Only additive changes are allowed. ExpectedStock is a monotone version,
// independent of route edits, sales and listing changes. Replay the original
// receipt before checking it, even if another refill has since succeeded.
func restockPlan(tx *sql.Tx, cmd commerceCommand) (any, error) {
	if !commerceKey.MatchString(cmd.Key) || !commerceKey.MatchString(cmd.ID) || cmd.ExpectedStock == nil || cmd.Amount < 1 || cmd.Amount > 1_000_000_000 {
		return nil, problem(422, "请提交套餐、请求标识、原库存上限和正整数补货量")
	}
	key := "commerce-restock/" + cmd.Key
	var receipt planRestock
	if err := persist.Load(tx, key, &receipt); err == nil {
		if receipt.ID != cmd.ID || receipt.Previous != *cmd.ExpectedStock || receipt.Stock-receipt.Previous != int(cmd.Amount) {
			return nil, problem(409, "请求标识已用于其他补货")
		}
		return receipt, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	p, err := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", cmd.ID)
	if err != nil {
		return nil, err
	}
	if p.Stock != *cmd.ExpectedStock {
		return nil, problem(409, "套餐库存上限已更新，请刷新后重新确认")
	}
	if p.Stock == 0 || cmd.Amount > int64(p.maxStock()-p.Stock) {
		return nil, problem(422, "不限库存的套餐无需补货，补货后也不能超过库存上限")
	}
	receipt = planRestock{ID: p.ID, Previous: p.Stock, Stock: p.Stock + int(cmd.Amount)}
	p.Stock = receipt.Stock
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec("UPDATE commerce_plans SET body=? WHERE id=?", body, p.ID); err != nil {
		return nil, err
	}
	if err = persist.Save(tx, key, receipt); err != nil {
		return nil, err
	}
	return receipt, audit(tx, "admin", "commerce_restock", p.ID+"/+"+strconv.Itoa(int(cmd.Amount)))
}
