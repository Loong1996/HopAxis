package control

import (
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const paymentRecoveryWindow = 7 * 24 * time.Hour
const paymentQueueKey = "commerce/paid-queue"

func paymentQueue(tx *sql.Tx) ([]string, error) {
	var queue []string
	e := persist.Load(tx, paymentQueueKey, &queue)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return queue, e
}
func enqueuePaid(tx *sql.Tx, id string) error {
	pending, e := paymentQueue(tx)
	if e != nil {
		return e
	}
	if slices.Contains(pending, id) {
		return nil
	}
	return persist.Save(tx, paymentQueueKey, append(pending, id))
}
func paymentForOrder(tx *sql.Tx, orderID string) (string, error) {
	var id string
	err := persist.Load(tx, "payment/order/"+orderID, &id)
	return id, err
}
func discountedPrice(tx *sql.Tx, user string, p *onlinePurchase, reserve string) (int64, error) {
	amount := p.Term.Subtotal
	if p.CouponHash == "" {
		return amount, nil
	}
	var coupon string
	var bps int64
	e := tx.QueryRow("SELECT id,amount FROM commerce_codes WHERE digest=? AND kind=? AND remaining>0 AND expires>?", p.CouponHash, "discount", time.Now().Unix()).Scan(&coupon, &bps)
	if e != nil || bps < 1 || bps > 10000 {
		return 0, problem(409, "抵扣码无效、过期或已用完")
	}
	if e = activeVoucher(tx, coupon); e != nil {
		return 0, e
	}
	var used int
	if e = tx.QueryRow("SELECT count(*) FROM commerce_code_uses WHERE coupon=? AND account=?", coupon, user).Scan(&used); e != nil {
		return 0, e
	}
	if used != 0 {
		return 0, problem(409, "该账号已使用此券")
	}
	if reserve != "" {
		if bps != p.DiscountBPS {
			return 0, problem(409, "抵扣条件已变更，请重新确认")
		}
		row, err := tx.Exec("INSERT OR IGNORE INTO commerce_code_uses(coupon,account,ref) VALUES(?,?,?)", coupon, user, reserve)
		if err != nil {
			return 0, err
		}
		if n, _ := row.RowsAffected(); n != 1 {
			return 0, problem(409, "该账号已使用此券")
		}
		if _, err = tx.Exec("UPDATE commerce_codes SET remaining=remaining-1 WHERE id=?", coupon); err != nil {
			return 0, err
		}
	}
	p.DiscountBPS = bps
	return amount - amount*bps/10000, nil
}
func releaseOrderCode(tx *sql.Tx, ref string) error {
	if _, e := tx.Exec("UPDATE commerce_codes SET remaining=remaining+1 WHERE id IN (SELECT coupon FROM commerce_code_uses WHERE ref=?)", ref); e != nil {
		return e
	}
	_, e := tx.Exec("DELETE FROM commerce_code_uses WHERE ref=?", ref)
	return e
}

func onlinePlan(tx *sql.Tx, user string, in commercePurchase, now time.Time) (*onlinePurchase, int64, error) {
	if !commerceKey.MatchString(in.Plan) || in.Version == "" || in.Coupon != "" && !commerceKey.MatchString(in.Coupon) {
		return nil, 0, problem(422, "套餐、抵扣码或版本无效")
	}
	if err := availableSubscription(tx, user, in.Plan); err != nil {
		return nil, 0, err
	}
	plan, e := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", in.Plan)
	if e != nil {
		return nil, 0, e
	}
	cur, e := current(tx)
	if e != nil {
		return nil, 0, e
	}
	sid, until, version, e := readSubscription(tx, user, in.Plan)
	if e != nil {
		return nil, 0, e
	}
	if version != in.Version {
		return nil, 0, problem(409, "订阅已变更，请刷新后核对")
	}
	plan, e = authorizedProduct(tx, cur, user, plan, sid, until, "online", now)
	if e != nil {
		return nil, 0, e
	}
	term, e := plan.term(in.commerceSelection)
	if e != nil {
		return nil, 0, e
	}
	p := &onlinePurchase{Plan: plan, Version: version, Term: *term, Renewal: until > 0}
	if in.Coupon != "" {
		p.CouponHash = identity.Hash(in.Coupon)
	}
	cents, e := discountedPrice(tx, user, p, "")
	return p, cents, e
}
func availableSubscription(tx *sql.Tx, user, plan string) error {
	var unsettled int
	if e := tx.QueryRow("SELECT count(*) FROM commerce_orders WHERE state IN ('pending','awaiting') AND account=? AND plan=?", user, plan).Scan(&unsettled); e != nil {
		return e
	}
	if unsettled != 0 {
		return problem(409, "该套餐还有订单等待付款或发放，请先核对订单")
	}
	return nil
}

// Reserve the shared inventory, discount and, when needed, the entire fixed
// entry tuple in one write transaction. No ledger credit/debit is invented.
func reserveDirect(tx *sql.Tx, payID, user string, detail *paymentDetail, now time.Time) error {
	p := detail.Business
	if p == nil {
		return nil
	}
	if err := availableSubscription(tx, user, p.Plan.ID); err != nil {
		return err
	}
	activeJob, e := active(tx)
	if e != nil {
		return e
	}
	if activeJob.Job.ID != "" {
		return problem(409, "有配置正在下发，请稍后重新确认")
	}
	sid, until, version, e := readSubscription(tx, user, p.Plan.ID)
	if e != nil {
		return e
	}
	if version != p.Version {
		return problem(409, "原订阅已变化，无法按旧订单发放")
	}
	cur, e := current(tx)
	if e != nil {
		return e
	}
	// Reacquisition after a late receipt must still obey the current policy.
	listed, e := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", p.Plan.ID)
	if e != nil {
		return e
	}
	live, e := authorizedProduct(tx, cur, user, listed, sid, until, "online", now)
	if e != nil || live.Binding != p.Plan.Binding || live.Revision != p.Plan.Revision {
		return problem(409, "套餐资源或销售授权已变化")
	}
	svc, e := subscriptionService(tx, cur, p.Plan, user, sid, until, "online")
	if e != nil {
		return e
	}
	if p.Attempt == 0 {
		detail.Affiliate, e = lockedCommission(tx, user)
		if e != nil {
			return e
		}
	}
	p.Attempt++
	p.Order = identity.Hash("online/" + payID + "/" + strconv.Itoa(p.Attempt))
	order := commerceOrder{ID: p.Order, Account: user, Plan: p.Plan.ID, Service: svc.ID, Kind: "online", State: "awaiting", Created: now.Unix(), Term: &p.Term}
	order.Expires = time.Unix(max(now.Unix(), until), 0).UTC().AddDate(0, 0, p.Term.Days).Unix()
	if order.Expires > now.AddDate(25, 0, 0).Unix() {
		return problem(422, "累计期限过长")
	}
	order.Charged, e = discountedPrice(tx, user, p, order.ID)
	if e != nil {
		return e
	}
	if order.Charged != detail.Price.Cents {
		return problem(409, "实收与原套餐报价不匹配")
	}
	if e = live.reserve(tx, order, until, now.Unix()); e != nil {
		return e
	}
	if p.Plan.Self != nil {
		if e = selfProductReserve(tx, p.Plan, order, until); e != nil {
			return e
		}
	} else {
		// A live renewal already owns its entry and preserves the old port.
		if until == 0 {
			holds, e := directHolds(tx)
			if e != nil {
				return e
			}
			if len(holds) >= 5000 {
				return problem(409, "待付款预占较多，请稍后重试")
			}
			key := "direct-" + order.ID
			hold, e := planner.SelfPortReservation(cur.Catalog, cur.Plan, []string{p.Plan.Template}, svc.Owner, key, 1, 65535, 1, 0)
			if e != nil {
				return problem(409, "没有所有入口共同可用的预留端口")
			}
			holds[key] = hold
			svc.Port = hold.First
			if e = persist.Save(tx, directHoldsKey, holds); e != nil {
				return e
			}
		}
		svc = applyFixedTerm(svc, p.Plan, order.Expires)
		if _, _, _, e = fixedSubscriptionPlan(tx, cur, order, svc); e != nil {
			return e
		}
	}
	if e = writeCommerceOrder(tx, order, detail.Digest, p.Plan); e != nil {
		return e
	}
	return persist.Save(tx, "payment/order/"+order.ID, payID)
}
func applyFixedTerm(svc spec.Service, p commercePlan, until int64) spec.Service {
	limits := p.Limits
	if !svc.Disabled && svc.Limits != nil && limits.QuotaBytes > 0 {
		limits.Bonus = svc.Limits.Bonus.Clone()
	}
	limits.ExpiresAt = renewalExpiry(until)
	svc.Limits = &limits
	svc.Disabled = false
	svc.UpMbps, svc.DownMbps = p.Up, p.Down
	return svc
}

func releaseDirectPort(tx *sql.Tx, order commerceOrder) (int, error) {
	holds, e := directHolds(tx)
	if e != nil {
		return 0, e
	}
	key := "direct-" + order.ID
	h, ok := holds[key]
	if !ok {
		return 0, nil
	}
	if h.Owner != "portal-"+order.Account || h.First < 1 || h.First != h.Last {
		return 0, problem(409, "待付款端口归属变更")
	}
	delete(holds, key)
	return h.First, persist.Save(tx, directHoldsKey, holds)
}
func releaseDirect(tx *sql.Tx, detail *paymentDetail) error {
	p := detail.Business
	if p == nil {
		return nil
	}
	o, _, e := commerceLookupOrder(tx, p.Order)
	if e != nil {
		return e
	}
	if o.State == "cancelled" || o.State == "failed" {
		return nil
	}
	if o.State != "awaiting" {
		return problem(409, "订单已进入发放流程，请核对作业状态")
	}
	if _, e = releaseDirectPort(tx, o); e != nil {
		return e
	}
	if e = releaseOrderCode(tx, o.ID); e != nil {
		return e
	}
	o.State = "cancelled"
	if e = selfProductSettle(tx, p.Plan, o); e != nil {
		return e
	}
	if e = settleInventory(tx, o); e != nil {
		return e
	}
	return updateAwaitingOrder(tx, o.ID, o.State)
}

type paymentRow struct {
	ID, Provider, Account, Merchant string
	Live                            bool
	Cents                           int64
	State                           string
	Created, Settled                int64
	Reference, Transaction          string
}

func readPayment(tx *sql.Tx, id string) (paymentRow, paymentDetail, error) {
	var row paymentRow
	err := tx.QueryRow("SELECT id,provider,account,merchant,live,cents,state,created,coalesce(settled,0),reference,coalesce(transaction_id,'') FROM pay_orders WHERE id=?", id).Scan(
		&row.ID, &row.Provider, &row.Account, &row.Merchant, &row.Live, &row.Cents, &row.State, &row.Created, &row.Settled, &row.Reference, &row.Transaction)
	if err != nil {
		return row, paymentDetail{}, err
	}
	detail, err := loadPaymentDetail(tx, id, row.Cents)
	return row, detail, err
}

func (d *paymentDetail) publish(tx *sql.Tx, row paymentRow, now time.Time) error {
	p := d.Business
	if p == nil || row.State != "paid" || !row.Live || row.Transaction == "" || d.Delivery != "paid" {
		return problem(409, "收款状态不允许发放")
	}
	ok, e := tgEnabled(tx, row.Account)
	if e != nil {
		return e
	}
	if !ok || row.Merchant != d.Merchant {
		return problem(409, "账户或收款身份已发生变化")
	}
	if !inRecoveryWindow(row.Created, row.Settled) && d.ManualApproval == "" {
		return problem(409, "付款超过自动恢复窗口")
	}
	order, digest, e := commerceLookupOrder(tx, p.Order)
	if e != nil {
		return e
	}
	if order.Account != row.Account || order.Plan != p.Plan.ID || order.Charged != row.Cents || order.Kind != "online" || digest != d.Digest {
		return problem(409, "业务单校验失败")
	}
	if order.State == "cancelled" || order.State == "failed" {
		if e = reserveDirect(tx, row.ID, row.Account, d, now); e != nil {
			return e
		}
		order, _, e = commerceLookupOrder(tx, p.Order)
		if e != nil {
			return e
		}
	}
	if order.State != "awaiting" || order.Expires <= now.Unix() {
		return problem(409, "原订单已处理或过期")
	}
	sid, until, version, e := readSubscription(tx, row.Account, p.Plan.ID)
	if e != nil {
		return e
	}
	if version != p.Version || until > 0 && sid != order.Service {
		return problem(409, "订阅在付款后发生了变化")
	}
	port, e := releaseDirectPort(tx, order)
	if e != nil {
		return e
	}
	cur, e := current(tx)
	if e != nil {
		return e
	}
	listed, e := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", p.Plan.ID)
	if e != nil {
		return e
	}
	permitted, e := authorizedProduct(tx, cur, row.Account, listed, sid, until, "online", now)
	if e != nil || permitted.Binding != p.Plan.Binding || permitted.Revision != p.Plan.Revision {
		return problem(409, "套餐授权或资源在付款后变化")
	}
	svc, e := subscriptionService(tx, cur, p.Plan, row.Account, sid, until, "online")
	if e != nil {
		return e
	}
	svc.ID = order.Service
	if p.Plan.Self == nil {
		if until == 0 {
			if port == 0 {
				return problem(409, "未能恢复原预留入口")
			}
			svc.Port = port
		}
		svc = applyFixedTerm(svc, p.Plan, order.Expires)
	}
	order.Term = &p.Term
	d.Delivery, d.Failure = "deploying", ""
	if e = savePaymentDetail(tx, row.ID, d); e != nil {
		return e
	}
	_, e = provisionSubscription(tx, cur, p.Plan, order, svc, renewalQuote{}, until, now, digest, true)
	return e
}

// A verified external receipt is committed before delivery. Failure to issue
// the entitlement must never masquerade as a balance or provider refund.
func finalizeOnline(tx *sql.Tx, o commerceOrder) error {
	if o.Kind != "online" {
		return nil
	}
	id, err := paymentForOrder(tx, o.ID)
	if err != nil {
		return err
	}
	row, d, err := readPayment(tx, id)
	if err != nil {
		return err
	}
	if d.Business == nil || d.Business.Order != o.ID || row.Account != o.Account || row.State != "paid" || d.Delivery != "deploying" {
		return errors.New("业务单与支付单关联状态异常")
	}
	if o.State == "completed" {
		d.Delivery = "completed"
		if e := accrueCommission(tx, o, row, d, time.Now().Unix()); e != nil {
			return e
		}
	} else {
		d.Delivery, d.Failure = "manual", "节点未能完成部署，已保留收款记录，请联系管理员核对"
	}
	return savePaymentDetail(tx, id, &d)
}

func (s *Server) deliverPaidBatch() error {
	if !s.appEnabled("commerce") {
		return nil
	}
	var queued []string
	if e := persist.Load(s.db, paymentQueueKey, &queued); errors.Is(e, sql.ErrNoRows) || e == nil && len(queued) == 0 {
		return nil
	} else if e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		activeJob, e := active(tx)
		if e != nil || activeJob.Job.ID != "" {
			return e
		}
		queue, e := paymentQueue(tx)
		if e != nil || len(queue) == 0 {
			return e
		}
		id := queue[0]
		row, d, e := readPayment(tx, id)
		if e != nil {
			return e
		}
		if d.Delivery == "paid" {
			if _, e = tx.Exec("SAVEPOINT commerce_item"); e != nil {
				return e
			}
			issueErr := d.publish(tx, row, time.Now().UTC())
			if issueErr != nil {
				if _, e = tx.Exec("ROLLBACK TO SAVEPOINT commerce_item"); e != nil {
					return e
				}
			}
			if _, e = tx.Exec("RELEASE SAVEPOINT commerce_item"); e != nil {
				return e
			}
			if issueErr != nil {
				var blocked *fail
				if !errors.As(issueErr, &blocked) {
					return issueErr
				}
				// Reload the frozen pointer after rolling back a retry that
				// may have tentatively acquired a different order and port.
				d, e = loadPaymentDetail(tx, row.ID, row.Cents)
				if e != nil {
					return e
				}
				if e = releaseDirect(tx, &d); e != nil {
					return e
				}
				d.Delivery, d.Failure = "manual", "资源、授权或订阅状态已变化，实收待人工核对"
				if e = savePaymentDetail(tx, id, &d); e != nil {
					return e
				}
				if e = audit(tx, "system", "payment_delivery_review", id); e != nil {
					return e
				}
			}
		}
		return persist.Save(tx, paymentQueueKey, queue[1:])
	})
}
