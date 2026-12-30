package control

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func discountEnabled(tx *sql.Tx) error {
	cfg, e := commerceConfig(tx)
	if e != nil {
		return e
	}
	if cfg.DiscountsDisabled {
		return problem(409, "抵扣码已暂停使用")
	}
	return nil
}

// Existing codes have a unique (coupon,account) index. Repeat and unbounded
// discounts need one receipt per order to return exactly the reserved use on
// cancellation, including during late-payment recovery.
type flexibleUse struct {
	Coupon    string
	Account   string
	Unlimited bool
}

func (u flexibleUse) counter() string { return "commerce/discount-count/" + u.Coupon + "/" + u.Account }
func (u flexibleUse) count(tx *sql.Tx) (int64, error) {
	var count int64
	e := persist.Load(tx, u.counter(), &count)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return count, e
}

func applyDiscount(tx *sql.Tx, user, plan, digest string, subtotal int64, ref string) (int64, int64, error) {
	if e := discountEnabled(tx); e != nil {
		return 0, 0, e
	}
	var c commerceCode
	e := tx.QueryRow("SELECT id,kind,amount,remaining,expires,created FROM commerce_codes WHERE digest=?", digest).Scan(c.fields()...)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return 0, 0, e
	}
	if c.Kind != "discount" || subtotal <= 0 || subtotal > commerceMaxCents {
		return 0, 0, problem(409, "抵扣码或订单金额无效")
	}
	p, e := loadVoucher(tx, c.ID)
	if e != nil {
		return 0, 0, e
	}
	if c.status(p, time.Now().Unix()) != "active" || c.Amount < 1 || c.Amount > commerceMaxCents || !p.Fixed && c.Amount > 10000 {
		return 0, 0, problem(409, "抵扣码尚未生效、已过期或已用完")
	}
	if p.Plan != "" && p.Plan != plan {
		return 0, 0, problem(409, "抵扣码不适用于所选套餐")
	}
	rate, discount := int64(0), min(c.Amount, subtotal)
	if !p.Fixed {
		rate = c.Amount
		discount = subtotal * rate / 10000
	}
	if discount == 0 {
		return 0, 0, problem(409, "抵扣金额不足一分")
	}
	limit := 1
	if p.PerAccount != nil {
		limit = *p.PerAccount
	}
	if p.Unlimited || limit != 1 {
		u := flexibleUse{c.ID, user, p.Unlimited}
		count, e := u.count(tx)
		if e != nil {
			return 0, 0, e
		}
		if limit > 0 && count >= int64(limit) {
			return 0, 0, problem(409, "已达到每户抵扣次数上限")
		}
		if ref != "" {
			k := "commerce/discount-use/" + ref
			var old flexibleUse
			if e = persist.Load(tx, k, &old); e == nil {
				return 0, 0, problem(409, "此订单已预占抵扣码")
			} else if !errors.Is(e, sql.ErrNoRows) {
				return 0, 0, e
			}
			if e = persist.Save(tx, k, u); e != nil {
				return 0, 0, e
			}
			if e = persist.Save(tx, u.counter(), count+1); e != nil {
				return 0, 0, e
			}
		}
	} else {
		var used int
		if e = tx.QueryRow("SELECT count(*) FROM commerce_code_uses WHERE coupon=? AND account=?", c.ID, user).Scan(&used); e != nil {
			return 0, 0, e
		}
		if used != 0 {
			return 0, 0, problem(409, "该账号已使用此券")
		}
		if ref != "" {
			row, e := tx.Exec("INSERT OR IGNORE INTO commerce_code_uses(coupon,account,ref) VALUES(?,?,?)", c.ID, user, ref)
			if e != nil {
				return 0, 0, e
			}
			if n, _ := row.RowsAffected(); n != 1 {
				return 0, 0, problem(409, "该账号已使用此券")
			}
		}
	}
	if ref != "" && !p.Unlimited {
		if _, e = tx.Exec("UPDATE commerce_codes SET remaining=remaining-1 WHERE id=?", c.ID); e != nil {
			return 0, 0, e
		}
	}
	return subtotal - discount, rate, nil
}

func releaseFlexibleCode(tx *sql.Tx, ref string) (bool, error) {
	var u flexibleUse
	k := "commerce/discount-use/" + ref
	e := persist.Load(tx, k, &u)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return true, e
	}
	count, e := u.count(tx)
	if e != nil {
		return true, e
	}
	if count <= 0 {
		return true, errors.New("抵扣预占记录不一致")
	}
	if !u.Unlimited {
		if _, e = tx.Exec("UPDATE commerce_codes SET remaining=remaining+1 WHERE id=?", u.Coupon); e != nil {
			return true, e
		}
	}
	if e = persist.Save(tx, u.counter(), count-1); e != nil {
		return true, e
	}
	_, e = tx.Exec("DELETE FROM kv WHERE k=?", k)
	return true, e
}

func (s *Server) discountPreview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Account string `json:"account"`
		commercePurchase
	}
	if e := portalJSON(w, r, &in); e != nil {
		write(w, nil, e)
		return
	}
	var out map[string]int64
	err := s.db.Update(func(tx *sql.Tx) error {
		actor, e := commercePrincipal(tx, r)
		if e != nil {
			return e
		}
		if actor != in.Account || supportMode(r) != nil {
			return problem(403, "仅限本人核对优惠")
		}
		if !s.portalAuth.allow("discount/"+actor, 24, time.Minute) {
			return problem(429, "核对过于频繁，请稍后再试")
		}
		if in.Coupon == "" {
			return problem(422, "请输入抵扣码")
		}
		p, price, e := onlinePlan(tx, actor, in.commercePurchase, time.Now().UTC())
		if e != nil {
			return e
		}
		if in.PlanVersion != nil && *in.PlanVersion != p.Plan.Revision {
			return problem(409, "套餐已变更，请刷新")
		}
		out = map[string]int64{"subtotal": p.Term.Subtotal, "discount": p.Term.Subtotal - price, "due": price}
		return nil
	})
	write(w, out, err)
}
