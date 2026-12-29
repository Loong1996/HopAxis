package payments

import (
	"encoding/json"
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
		base = "https://openapi.alipay.com/gateway.do"
		if !g.Live {
			base = "https://openapi-sandbox.dl.alipaydev.com/gateway.do"
		}
		biz, _ := json.Marshal(map[string]string{"out_trade_no": o.ID, "total_amount": money(o.Cents), "subject": "HopAxis account credit", "product_code": "FAST_INSTANT_TRADE_PAY", "seller_id": g.Merchant, "timeout_express": "30m"})
		p.Set("app_id", g.App)
		p.Set("method", "alipay.trade.page.pay")
		p.Set("charset", "utf-8")
		p.Set("format", "JSON")
		p.Set("sign_type", "RSA2")
		p.Set("version", "1.0")
		p.Set("timestamp", time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05"))
		p.Set("biz_content", string(biz))
	} else {
		base = g.Endpoint + "/api/pay/submit"
		p.Set("pid", g.Merchant)
		p.Set("type", g.Method)
		p.Set("out_trade_no", o.ID)
		p.Set("money", money(o.Cents))
		p.Set("name", "HopAxis account credit")
		p.Set("timestamp", strconv.FormatInt(time.Now().Unix(), 10))
		p.Set("sign_type", "RSA")
	}
	sig, e := sign(g.Private, canonical(p, g.Kind == "alipay"))
	if e != nil {
		return Checkout{}, e
	}
	p.Set("sign", sig)
	return Checkout{URL: base + "?" + p.Encode(), Reference: o.ID}, nil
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
		if v.Get("sign_type") != "RSA" || !fresh(v.Get("timestamp")) || v.Get("pid") != g.Merchant || v.Get("type") != g.Method {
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
