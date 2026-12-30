package control

import (
	"encoding/json"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Older controllers ignore storefront policy and private renewal terms,
// and would interpret a milli-fen rate as a zero-price grant.
func inventoryPre24Rollback(db persist.DB) error {
	store, e := loadStorefront(db)
	if e != nil {
		return e
	}
	if store.Closed || store.MeteredClosed {
		return problem(409, "旧版无法执行商店与按量总开关，请先完成业务迁移")
	}
	b, e := selfBillingBook(db)
	if e != nil {
		return e
	}
	for _, o := range b.Offers {
		if o.Product.Enabled && (o.Product.StockMode == "rules" || o.Product.Rate.PriceMilli > 0) {
			return problem(409, "请先下架按规则占用或使用精确费率的按量商品")
		}
	}
	for _, s := range b.Seats {
		if (s.ClosedAt == 0 || s.Due > 0 || s.Gap) && (s.Rate.PriceMilli > 0 || b.Offers[s.Product].Product.StockMode == "rules") {
			return problem(409, "请先结清并回收按规则占用或使用精确费率的按量授权")
		}
	}
	grants, e := meteredLoad(db)
	if e != nil {
		return e
	}
	for _, g := range grants {
		if g.Rate.PriceMilli > 0 && (g.End == "" && g.State != "failed" || g.Due > 0) {
			return problem(409, "请先结清并终止使用精确费率的按量线路")
		}
	}
	rows, e := db.Query("SELECT id,enabled,body FROM commerce_plans ORDER BY id")
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var enabled bool
		var raw []byte
		if e = rows.Scan(&id, &enabled, &raw); e != nil {
			return e
		}
		var p commercePlan
		if e = json.Unmarshal(raw, &p); e != nil {
			return e
		}
		if enabled && p.StockMode == "subscription" {
			return problem(409, "请先下架按累计新订阅计数的套餐，旧版会错误返还库存")
		}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	subs, e := db.Query("SELECT account,plan,service,expires FROM commerce_subscriptions ORDER BY account,plan")
	if e != nil {
		return e
	}
	defer subs.Close()
	var ids []string
	for subs.Next() {
		var user, plan, sid string
		var end int64
		if e = subs.Scan(&user, &plan, &sid, &end); e != nil {
			return e
		}
		if end > 0 {
			ids = append(ids, sid)
		}
	}
	if e = subs.Err(); e != nil {
		return e
	}
	for _, sid := range ids {
		t, e := loadIndividual(db, sid)
		if e != nil {
			return e
		}
		if t != (individualTerms{}) {
			return problem(409, "旧版无法执行独立订阅合同，请先核对续费策略并解除独立设置")
		}
	}
	return nil
}
