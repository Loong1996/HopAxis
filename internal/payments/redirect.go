package payments

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Alipay Page Pay and EPay v2 use different canonical forms on checkout.
// The callback for either service excludes sign and sign_type.
func (g Gateway) signedRedirect(o Order) (Checkout, error) {
	p := url.Values{"notify_url": {g.hook()}, "return_url": {g.Origin + "/pay?order=" + o.ID}}
	base := ""
	if g.Kind == "alipay" {
		base = g.alipayURL()
		method, product := "alipay.trade.page.pay", "FAST_INSTANT_TRADE_PAY"
		if o.Scene == "wap" {
			method, product = "alipay.trade.wap.pay", "QUICK_WAP_WAY"
		}
		for key, values := range g.alipayParams(method, map[string]string{"out_trade_no": o.ID, "total_amount": money(o.Cents), "subject": o.description(), "product_code": product, "seller_id": g.Merchant, "timeout_express": o.alipayTimeout()}) {
			p[key] = values
		}
	} else {
		base = g.Endpoint + "/api/pay/submit"
		p.Set("pid", g.Merchant)
		p.Set("type", g.Method)
		if g.CID != "" {
			p.Set("cid", g.CID)
		}
		p.Set("out_trade_no", o.ID)
		p.Set("money", money(o.Cents))
		p.Set("name", o.description())
		p.Set("timestamp", strconv.FormatInt(time.Now().Unix(), 10))
		p.Set("sign_type", "RSA")
	}
	sig, e := sign(g.Private, canonical(p, g.Kind == "alipay"))
	if e != nil {
		return Checkout{}, e
	}
	p.Set("sign", sig)
	ttl := o.minutes() * 60
	if g.Kind == "epay" {
		ttl = min(ttl, 300)
	}
	return Checkout{URL: base + "?" + p.Encode(), Reference: o.ID, Expires: time.Now().Unix() + int64(ttl)}, nil
}
func (g Gateway) signedVerify(data []byte) (Receipt, error) {
	v, err := url.ParseQuery(string(data))
	if err != nil || len(v) > 96 {
		return Receipt{}, ErrInvalid
	}
	for key, vals := range v {
		if !idPattern.MatchString(key) || len(vals) != 1 || strings.ContainsAny(vals[0], "\n\r\x00&") {
			return Receipt{}, ErrInvalid
		}
	}
	if !verify(g.Public, canonical(v, false), v.Get("sign")) {
		return Receipt{}, ErrInvalid
	}
	status := v.Get("trade_status")
	var cents int64
	if g.Kind == "alipay" {
		if v.Get("sign_type") != "RSA2" || v.Get("app_id") != g.App || v.Get("seller_id") != g.Merchant || v.Get("notify_type") != "trade_status_sync" {
			return Receipt{}, ErrInvalid
		}
		if v.Get("refund_fee") != "" || status != "TRADE_SUCCESS" && status != "TRADE_FINISHED" {
			return Receipt{}, ErrIgnore
		}
		cents = amount(v.Get("total_amount"))
	} else {
		if v.Get("sign_type") != "RSA" || !fresh(v.Get("timestamp")) || v.Get("pid") != g.Merchant || v.Get("type") != g.Method || !g.acceptCID(v) {
			return Receipt{}, ErrInvalid
		}
		if status != "TRADE_SUCCESS" {
			return Receipt{}, ErrIgnore
		}
		cents = amount(v.Get("money"))
	}
	if currency := v.Get("currency"); currency != "" && currency != "CNY" {
		return Receipt{}, ErrInvalid
	}
	id := v.Get("out_trade_no")
	return Receipt{ID: id, Cents: cents, Transaction: v.Get("trade_no"), Reference: id}, nil
}
