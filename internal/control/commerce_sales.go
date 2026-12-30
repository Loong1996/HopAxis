package control

import (
	"database/sql"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Missing policy preserves the original listing and per-account grant rules.
// Existing subscribers can be offered a renewal without republishing the plan.
type planSales struct {
	Store     bool `json:"store"`
	New       bool `json:"new"`
	Renew     bool `json:"renew"`
	Expired   bool `json:"expired"`
	GiftRenew bool `json:"gift_renew"`
	CodeRenew bool `json:"code_renew"`
}
type planPermission struct {
	Show    bool   `json:"show"`
	Allowed bool   `json:"allowed"`
	Renew   bool   `json:"renew"`
	Reason  string `json:"reason,omitempty"`
}

// A legacy ledger label may outlive its product. Never authorize an order,
// discount or entitlement using a different product's embedded ID.
func salePlan(tx *sql.Tx, id string) (commercePlan, error) {
	p, err := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", id)
	if err == nil && (id == "" || p.ID != id) {
		return commercePlan{}, sql.ErrNoRows
	}
	return p, err
}

func (p commercePlan) salePolicy() planSales {
	if p.Sales == nil {
		return planSales{Store: true, New: true, Renew: true, Expired: true}
	}
	return *p.Sales
}
func (p commercePlan) permission(tx *sql.Tx, user, sid string, until int64, now int64) (planPermission, error) {
	return p.saleAccess(tx, user, sid, until, now, true)
}
func (p commercePlan) saleAccess(tx *sql.Tx, user, sid string, until, now int64, term bool) (planPermission, error) {
	var out planPermission
	var listed bool
	if err := tx.QueryRow("SELECT enabled FROM commerce_plans WHERE id=?", p.ID).Scan(&listed); err != nil {
		return out, err
	}
	out.Renew = sid != "" && until > 0
	store, e := loadStorefront(tx)
	if e != nil {
		return out, e
	}
	if store.Closed {
		out.Reason = "商店已关闭"
		return out, nil
	}
	if !listed {
		out.Reason = "套餐已停用"
		return out, nil
	}
	if term && out.Renew {
		terms, e := loadIndividual(tx, sid)
		if e != nil {
			return out, e
		}
		if terms.NoRenew || until == perpetualTerm {
			out.Reason = "该订阅已永久有效或不允许自行续费"
			return out, nil
		}
	}
	policy := p.salePolicy()
	allowed := p.Public
	if !allowed {
		var n int
		if err := tx.QueryRow("SELECT count(*) FROM commerce_grants WHERE account=? AND plan=?", user, p.ID).Scan(&n); err != nil {
			return out, err
		}
		allowed = n != 0
	}
	if out.Renew && p.Sales != nil {
		var origin string
		if e := persist.Load(tx, "commerce-origin/"+sid, &origin); e != nil {
			if !errors.Is(e, sql.ErrNoRows) {
				return out, e
			}
			e = tx.QueryRow("SELECT kind FROM commerce_orders WHERE service=? AND state='completed' AND kind IN ('gift','purchase','online','redeem') AND rowid>coalesce((SELECT max(rowid) FROM commerce_orders WHERE service=? AND kind='stop' AND state='completed'),0) ORDER BY rowid LIMIT 1", sid, sid).Scan(&origin)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return out, e
			}
		}
		switch origin {
		case "gift":
			allowed = policy.GiftRenew
		case "redeem":
			allowed = policy.CodeRenew
		}
	}
	switch {
	case !allowed:
		out.Reason = "未获得套餐购买或续费权限"
	case out.Renew && !policy.Renew:
		out.Reason = "该套餐不允许续费"
	case out.Renew && until <= now && !policy.Expired:
		out.Reason = "过期订阅不可续费"
	case !out.Renew && !policy.New:
		out.Reason = "已停止新购"
	default:
		out.Allowed = true
	}
	out.Show = out.Allowed && (policy.Store || out.Renew)
	return out, nil
}

func authorizedProduct(tx *sql.Tx, cur snapshot, user string, p commercePlan, sid string, until int64, kind string, now time.Time) (commercePlan, error) {
	var err error
	if kind == "renew" {
		terms, e := loadIndividual(tx, sid)
		if e != nil {
			return p, e
		}
		if terms.NoAuto {
			return p, problem(409, "该订阅不允许自动续费")
		}
	}
	if kind != "contract" && kind != "stop" && kind != "sync" && kind != "bonus_expire" {
		if kind == "gift" {
			var enabled bool
			if err = tx.QueryRow("SELECT enabled FROM commerce_plans WHERE id=?", p.ID).Scan(&enabled); err != nil {
				return p, err
			}
			if !enabled {
				return p, problem(409, "该套餐未上架")
			}
		} else {
			perm, e := p.saleAccess(tx, user, sid, until, now.Unix(), kind != "pack" && kind != "checkin")
			if e != nil {
				return p, e
			}
			if !perm.Allowed {
				if perm.Reason == "未获得套餐购买或续费权限" {
					return p, problem(404, "未找到套餐")
				}
				return p, problem(409, perm.Reason)
			}
		}
	}
	if until != 0 && kind != "sync" {
		p, err = renewalProduct(tx, sid, p)
		if err != nil {
			return p, err
		}
	}
	if kind != "stop" {
		if kind != "bonus_expire" {
			var g *selfGrant
			if p.Self != nil {
				g = &p.Self.Grant
			}
			if e := guardSaleMethods(tx, cur.Catalog, p.Template, g); e != nil {
				return p, e
			}
		}
		binding, e := commerceBinding(cur.Catalog, p)
		if e != nil || !identity.Matches(binding, p.Binding) {
			return p, problem(409, "套餐对应的线路配置已变更，请联系管理员复核")
		}
	}
	return p, nil
}

// Keep the exact old resource contract until explicit synchronization.
// Current sale terms govern the price, stock, and user-confirmed duration.
func renewalProduct(tx *sql.Tx, sid string, current commercePlan) (commercePlan, error) {
	old, err := effectivePlan(tx, sid, current)
	if err != nil {
		return current, err
	}
	if old.contractHash() != current.contractHash() {
		current.ResourceVersion = old.contract().Version
	}
	terms, e := loadIndividual(tx, sid)
	if e != nil {
		return current, e
	}
	if terms.Price != nil {
		current.Price = *terms.Price
		// A later listing edit can introduce a ratio too small or too
		// large for this price. Hide only the unrepresentable option,
		// keeping the original price and the stop path available.
		periods := make([]commercePeriod, 0, len(current.Periods))
		for _, v := range current.Periods {
			if price, e := current.periodPrice(v); e == nil {
				v.Price = &price
				periods = append(periods, v)
			}
		}
		current.Periods = periods
	}
	current.Template, current.Destination, current.Binding = old.Template, old.Destination, old.Binding
	current.Self, current.Limits, current.Up, current.Down = old.Self, old.Limits, old.Up, old.Down
	return current, nil
}

func settleOrigin(tx *sql.Tx, o commerceOrder) error {
	if o.State != "completed" {
		return nil
	}
	switch o.Kind {
	case "stop":
		return persist.Save(tx, "commerce-origin/"+o.Service, "")
	case "gift", "redeem", "purchase", "online":
		if _, until, _, err := readSubscription(tx, o.Account, o.Plan); err != nil {
			return err
		} else if until == 0 {
			return persist.Save(tx, "commerce-origin/"+o.Service, o.Kind)
		}
	}
	return nil
}
