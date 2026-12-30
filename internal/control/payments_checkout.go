package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
)

type checkoutRequest struct {
	Account string `json:"account"`
	Kind    string `json:"provider"`
	Cents   int64  `json:"cents"`
	Request string `json:"request_id"`
	Scene   string `json:"scene,omitempty"`
	Quote   string `json:"quote,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Version string `json:"subscription_version,omitempty"`
	Coupon  string `json:"coupon,omitempty"`
	commerceSelection
}
type checkoutPreview struct {
	Minutes  int           `json:"payment_minutes"`
	Price    paymentPrice  `json:"price"`
	Name     string        `json:"name,omitempty"`
	Term     *commerceTerm `json:"term,omitempty"`
	Renewal  bool          `json:"renewal,omitempty"`
	Discount int64         `json:"discount_cents,omitempty"`
	Live     bool          `json:"live"`
	Quote    string        `json:"quote"`
}

func (in checkoutRequest) digest() string {
	in.Quote = ""
	return paymentFingerprint(in)
}
func (in checkoutRequest) validate(user string) error {
	if in.Account == "" {
		return problem(400, "请提交确认交易时的账户 ID")
	}
	if in.Account != user {
		return problem(401, "登录状态已变更")
	}
	if !commerceKey.MatchString(in.Request) {
		return problem(422, "无效请求编号")
	}
	if in.Plan == "" && (in.Coupon != "" || in.Version != "" || in.commerceSelection != (commerceSelection{})) || in.Plan != "" && in.Cents != 0 {
		return problem(422, "请使用充值或套餐直付中的一种，套餐金额由服务端计算")
	}
	return nil
}
func (p *paymentServer) prepareCheckout(tx *sql.Tx, g payments.Gateway, in checkoutRequest, cfg paymentSettings, now time.Time) (checkoutPreview, paymentDetail, error) {
	var out checkoutPreview
	detail := paymentDetail{Digest: in.digest(), Merchant: g.Identity()}
	if !cfg.available(g) {
		return out, detail, problem(409, "支付渠道未开启")
	}
	cents := in.Cents
	var err error
	if in.Plan != "" {
		if !cfg.Direct {
			return out, detail, problem(403, "在线直付尚未开放")
		}
		if !p.appEnabled("commerce") {
			return out, detail, problem(409, "商城未启用")
		}
		purchase := commercePurchase{Plan: in.Plan, Version: in.Version, Coupon: in.Coupon, commerceSelection: in.commerceSelection}
		detail.Business, cents, err = onlinePlan(tx, in.Account, purchase, now)
		if err != nil {
			return out, detail, err
		}
		biz := detail.Business
		out.Name, out.Term, out.Renewal, out.Discount = biz.Plan.Name, &biz.Term, biz.Renewal, biz.Term.Subtotal-cents
		detail.Delivery = "awaiting"
	}
	if cents < cfg.Min || cents > cfg.Max || g.USDTNetwork() != "" && cents < 2 {
		return out, detail, problem(422, "金额不在允许范围内，免费订单请使用余额确认")
	}
	rate := cfg.Terms[detail.Merchant]
	detail.Price, err = rate.quote(g.Kind, in.Scene, cents)
	if err != nil {
		return out, detail, err
	}
	detail.Recovery = rate.Recovery && paymentCanQuery(g)
	detail.Minutes, detail.Product = cfg.Rules.RechargeMinutes, cfg.Rules.Recharge
	if detail.Minutes == 0 {
		detail.Minutes = 30
	}
	if b := detail.Business; b != nil {
		detail.Minutes, detail.Product = 30, cfg.Rules.Subscription
		if b.Plan.PaymentMinutes != nil {
			detail.Minutes = *b.Plan.PaymentMinutes
		}
	}
	if detail.Minutes < 0 || detail.Minutes > 10080 {
		return out, detail, problem(409, "付款时限无效")
	}
	out.Minutes = detail.Minutes
	detail.CloseAt = new(int64)
	if detail.Minutes > 0 {
		*detail.CloseAt = now.Unix() + int64(detail.Minutes)*60
	}
	detail.Expires = *detail.CloseAt
	detail.Next = now.Unix() + 60
	out.Price, out.Live = detail.Price, g.Live
	out.Quote = paymentFingerprint([]any{detail.Merchant, detail.Digest, detail.Price, detail.Business, cfg.Revision})
	return out, detail, nil
}
func (p *paymentServer) previewCheckout(w http.ResponseWriter, r *http.Request) {
	var in checkoutRequest
	if e := portalJSON(w, r, &in); e != nil {
		write(w, nil, e)
		return
	}
	var out checkoutPreview
	e := p.db.Update(func(tx *sql.Tx) error {
		user, e := commercePrincipal(tx, r)
		if e != nil {
			return e
		}
		if e = in.validate(user); e != nil {
			return e
		}
		g, ok := p.providers()[in.Kind]
		if !ok {
			return problem(409, "支付渠道未配置")
		}
		cfg, e := paymentConfig(tx)
		if e != nil {
			return e
		}
		out, _, e = p.prepareCheckout(tx, g, in, cfg, time.Now().UTC())
		return e
	})
	write(w, out, e)
}

func (p *paymentServer) create(user string, r *http.Request) (any, error) {
	var in checkoutRequest
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	if e := in.validate(user); e != nil {
		return nil, e
	}
	var g payments.Gateway
	id := payments.NewID()
	created, inline := false, false
	var detail paymentDetail
	e := p.db.Update(func(tx *sql.Tx) error {
		current, e := commercePrincipal(tx, r)
		if e != nil {
			return e
		}
		if current != user {
			return problem(401, "登录状态已变更")
		}
		cfg, e := paymentConfig(tx)
		if e != nil {
			return e
		}
		var ok bool
		g, ok = p.providers()[in.Kind]
		if !ok || !cfg.available(g) {
			return problem(409, "支付渠道未开启")
		}
		var kind string
		var cents int64
		e = tx.QueryRow("SELECT id,provider,cents FROM pay_orders WHERE account=? AND request=?", user, in.Request).Scan(&id, &kind, &cents)
		if e == nil {
			existing, e := loadPaymentDetail(tx, id, cents)
			if e != nil {
				return e
			}
			if in.Kind != kind || existing.Digest != "" && !identity.Matches(existing.Digest, in.digest()) || existing.Digest == "" && (in.Cents != cents || in.Plan != "" || in.Scene != "") {
				return problem(409, "请求编号已用于不同的订单")
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		now := time.Now().UTC()
		var n int
		if e = tx.QueryRow("SELECT count(*) FROM pay_orders WHERE account=? AND created>?", user, now.Unix()-60).Scan(&n); e != nil {
			return e
		}
		if n >= 6 {
			return problem(429, "创建订单过于频繁，请稍后再试")
		}
		if cfg.Rules.Pending > 0 {
			if e = tx.QueryRow("SELECT count(*) FROM pay_orders WHERE account=? AND state IN ('creating','pending')", user).Scan(&n); e != nil {
				return e
			}
			if n >= cfg.Rules.Pending {
				return problem(409, "待付款订单已达上限，请先核对或取消未付款订单")
			}
		}
		var preview checkoutPreview
		preview, detail, e = p.prepareCheckout(tx, g, in, cfg, now)
		if e != nil {
			return e
		}
		if in.Quote != "" || in.Plan != "" || in.Scene != "" || detail.Price.FeeEnabled || detail.Price.Currency != "CNY" || detail.Price.Scene != channelScenes(g.Kind)[0] {
			if !identity.Matches(preview.Quote, in.Quote) {
				return problem(409, "报价或支付设置已变化，请重新核对金额")
			}
		}
		inline = cfg.Inline[in.Kind] == g.Identity()
		if detail.Business != nil {
			if e = reserveDirect(tx, id, user, &detail, now); e != nil {
				return e
			}
		}
		if _, e = tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created) VALUES(?,?,?,?,?,?,?,'creating',?)",
			id, user, in.Request, in.Kind, g.Identity(), g.Live, detail.Price.Cents, now.Unix()); e != nil {
			return e
		}
		if e = savePaymentDetail(tx, id, &detail); e != nil {
			return e
		}
		created = true
		return audit(tx, "portal:"+user, "payment_create", id)
	})
	if e != nil {
		return nil, e
	}
	if created {
		ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
		defer cancel()
		client, _, _ := net.SplitHostPort(r.RemoteAddr)
		result, e := g.Create(ctx, payments.Order{ID: id, Minutes: detail.Minutes, Product: detail.Product, Cents: detail.Price.Minor, Currency: detail.Price.Currency, Scene: detail.Price.Scene, ClientIP: client, Inline: inline, Subscription: detail.Business != nil})
		if e != nil {
			if closeErr := p.db.Update(func(tx *sql.Tx) error {
				row, d, err := readPayment(tx, id)
				if err != nil || row.State != "creating" {
					return err
				}
				return cancelLocal(tx, row, &d, "error", "system")
			}); closeErr != nil {
				return nil, closeErr
			}
			p.alert(g, "建单失败", id)
			return nil, problem(502, "支付渠道未返回有效收银台，请先核对付款记录，勿重复付款")
		}
		checkout := result.URL
		if g.USDTNetwork() != "" {
			quote := paymentQuote{Trade: result.QuoteTrade, URL: result.URL, Address: result.Address, USDT: result.USDT, Expires: result.Expires}
			if inline {
				quote.Version = g.CallbackVersion
			}
			raw, err := json.Marshal(quote)
			if err != nil {
				return nil, err
			}
			checkout = string(raw)
		}
		if e = p.db.Update(func(tx *sql.Tx) error {
			row, d, err := readPayment(tx, id)
			if err != nil || row.State != "creating" {
				return err
			}
			if result.Expires > 0 {
				d.Expires = earlierDeadline(d.Expires, result.Expires)
			}
			if inline {
				d.QuoteReference = result.Reference
			}
			d.USDT, d.PlatformTrade = result.USDT, result.PlatformTrade
			if err = savePaymentDetail(tx, id, &d); err != nil {
				return err
			}
			_, err = tx.Exec("UPDATE pay_orders SET state='pending',checkout=?,qr=?,reference=? WHERE id=? AND state='creating'", checkout, result.QR, result.Reference, id)
			return err
		}); e != nil {
			return nil, e
		}
	}
	return map[string]string{"id": id}, nil
}

func cancelLocal(tx *sql.Tx, row paymentRow, d *paymentDetail, state, actor string) error {
	if row.Settled != 0 || row.Transaction != "" || row.State != "pending" && row.State != "creating" {
		return problem(409, "订单已收款或状态已变化")
	}
	if e := releaseDirect(tx, d); e != nil {
		return e
	}
	change, e := tx.Exec("UPDATE pay_orders SET state=?,checkout='',qr='' WHERE id=? AND state=?", state, row.ID, row.State)
	if e != nil {
		return e
	}
	if n, _ := change.RowsAffected(); n != 1 {
		return problem(409, "订单状态已更新")
	}
	if d.Business != nil {
		d.Delivery = state
	}
	if e = savePaymentDetail(tx, row.ID, d); e != nil {
		return e
	}
	return audit(tx, actor, "payment_"+state, row.ID)
}

func (p *paymentServer) cancelCustomer(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Account  string `json:"account"`
		Revision int64  `json:"revision"`
		Confirm  bool   `json:"confirm"`
	}
	if e := portalJSON(w, r, &input); e != nil || !input.Confirm {
		write(w, nil, problem(400, "请确认本地取消不等于支付平台关单"))
		return
	}
	e := p.db.Update(func(tx *sql.Tx) error {
		user, err := commercePrincipal(tx, r)
		if err != nil {
			return err
		}
		if user != input.Account {
			return problem(401, "登录状态已变化")
		}
		row, d, err := readPayment(tx, r.PathValue("id"))
		if err != nil || row.Account != user {
			return problem(404, "未找到订单")
		}
		if row.State == "cancelled" {
			return nil
		}
		if row.State != "pending" || d.Revision != input.Revision || d.CheckingUntil > time.Now().Unix() {
			return problem(409, "订单正在核对或状态已变化，请刷新")
		}
		return cancelLocal(tx, row, &d, "cancelled", "portal:"+user)
	})
	write(w, nil, e)
}
