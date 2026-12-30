package payments

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Query performs a read-only reconciliation. In particular, APPROVED is not
// a PayPal capture and no background check can initiate one.
func (g Gateway) Query(ctx context.Context, o Order) (Receipt, error) {
	if !orderPattern.MatchString(o.ID) || o.Cents <= 0 || !idPattern.MatchString(o.Reference) {
		return Receipt{}, ErrInvalid
	}
	var receipt Receipt
	var err error
	switch g.Kind {
	case "stripe":
		if !strings.HasPrefix(o.Reference, "cs_") {
			return Receipt{}, ErrInvalid
		}
		if e := g.stripeMerchant(ctx); e != nil {
			return Receipt{}, e
		}
		var s stripeSession
		if e := g.do(ctx, "GET", stripeAPI+"/checkout/sessions/"+o.Reference, g.Secret, nil, "", "", &s); e != nil {
			return Receipt{}, e
		}
		if s.ID != o.Reference || s.Live == nil || *s.Live != g.Live || s.Client != o.ID || s.Metadata["hopaxis_order"] != o.ID || s.Mode != "payment" || s.Currency != strings.ToLower(o.currency()) || s.Total != o.Cents {
			return Receipt{}, ErrInvalid
		}
		if s.Paid != "paid" || s.Status != "complete" {
			return Receipt{}, ErrPending
		}
		if !strings.HasPrefix(s.Payment, "pi_") {
			return Receipt{}, ErrInvalid
		}
		receipt = Receipt{ID: o.ID, Transaction: s.Payment, Reference: s.ID, Currency: o.currency(), Cents: s.Total}
	case "paypal":
		token, e := g.ppToken(ctx)
		if e != nil {
			return Receipt{}, e
		}
		data, e := g.ppRead(ctx, token, o.Reference)
		if e != nil {
			return Receipt{}, e
		}
		if data.Units[0].Ref != o.ID || data.Units[0].Amount.Currency != o.currency() || ppAmount(data.Units[0].Amount) != o.Cents {
			return Receipt{}, ErrInvalid
		}
		receipt, err = ppCompleted(data)
	case "alipay":
		receipt, err = g.queryAlipay(ctx, o)
	case "wechat":
		receipt, err = g.queryWechat(ctx, o)
	case "epay":
		receipt, err = g.queryEPay(ctx, o)
	default:
		if !g.Bridge || g.USDTNetwork() == "" {
			return Receipt{}, ErrInvalid
		}
		raw, e := g.bridgeRequest(ctx, "receipt", o.ID)
		if e != nil {
			return Receipt{}, e
		}
		receipt, err = g.Verify(ctx, nil, raw)
	}
	if err != nil {
		return Receipt{}, err
	}
	if !idPattern.MatchString(receipt.Transaction) || receipt.Reference != o.Reference || receipt.ID != o.ID ||
		receipt.CurrencyCode() != o.currency() || receipt.Cents != o.Cents || receipt.Scene != "" && o.Scene != "" && receipt.Scene != o.Scene {
		return Receipt{}, ErrInvalid
	}
	return receipt, nil
}

func (g Gateway) postForm(ctx context.Context, endpoint string, values url.Values) ([]byte, error) {
	signature, err := sign(g.Private, canonical(values, g.Kind == "alipay"))
	if err != nil {
		return nil, ErrInvalid
	}
	values.Set("sign", signature)
	req, err := http.NewRequest("POST", endpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, ErrInvalid
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	raw, _, err := g.send(ctx, req)
	return raw, err
}

// Preserve the exact representation covered by the signature. Ambiguous
// response members and trailing objects are rejected before any fields are used.
func responseFields(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if first, e := d.Token(); e != nil || first != json.Delim('{') {
		return nil, ErrInvalid
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		key, e := d.Token()
		name, ok := key.(string)
		if e != nil || !ok || !idPattern.MatchString(name) || fields[name] != nil || len(fields) >= 128 {
			return nil, ErrInvalid
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, ErrInvalid
		}
		fields[name] = value
	}
	if last, e := d.Token(); e != nil || last != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return nil, ErrInvalid
	}
	return fields, nil
}

func (g Gateway) alipayURL() string {
	if g.Live {
		return "https://openapi.alipay.com/gateway.do"
	}
	return "https://openapi-sandbox.dl.alipaydev.com/gateway.do"
}
func (g Gateway) alipayParams(method string, biz map[string]string) url.Values {
	b, _ := json.Marshal(biz)
	return url.Values{"app_id": {g.App}, "method": {method}, "charset": {"utf-8"}, "format": {"JSON"},
		"sign_type": {"RSA2"}, "version": {"1.0"}, "timestamp": {time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")},
		"biz_content": {string(b)}}
}

type aliResponse struct {
	Code     string `json:"code"`
	SubCode  string `json:"sub_code"`
	Order    string `json:"out_trade_no"`
	QR       string `json:"qr_code"`
	Status   string `json:"trade_status"`
	Trade    string `json:"trade_no"`
	Amount   string `json:"total_amount"`
	Currency string `json:"trans_currency"`
	Seller   string `json:"seller_id"`
	App      string `json:"app_id"`
}

func (g Gateway) alipayCall(ctx context.Context, o Order, create bool) (aliResponse, error) {
	var result aliResponse
	method := "alipay.trade.query"
	business := map[string]string{"out_trade_no": o.ID}
	if create {
		method = "alipay.trade.precreate"
		business["seller_id"], business["total_amount"], business["subject"], business["timeout_express"] = g.Merchant, money(o.Cents), o.description(), o.alipayTimeout()
	}
	form := g.alipayParams(method, business)
	if create {
		form.Set("notify_url", g.hook())
	}
	raw, err := g.postForm(ctx, g.alipayURL(), form)
	if err != nil {
		return result, err
	}
	fields, err := responseFields(raw)
	if err != nil {
		return result, err
	}
	signed := fields[strings.ReplaceAll(method, ".", "_")+"_response"]
	var signature string
	if len(signed) == 0 || json.Unmarshal(fields["sign"], &signature) != nil || !verify(g.Public, string(signed), signature) {
		return result, ErrInvalid
	}
	if _, e := responseFields(signed); e != nil || json.Unmarshal(signed, &result) != nil {
		return result, ErrInvalid
	}
	if result.Code != "10000" {
		if !create && result.SubCode == "ACQ.TRADE_NOT_EXIST" {
			return result, ErrPending
		}
		return result, ErrRemote
	}
	// Alipay's gateway authenticates the signed per-app request. Optional
	// seller/app extensions, when present, must also match this channel.
	if result.Order != o.ID || result.Seller != "" && result.Seller != g.Merchant || result.App != "" && result.App != g.App || result.Currency != "" && result.Currency != "CNY" {
		return result, ErrInvalid
	}
	return result, nil
}
func (g Gateway) alipayQR(ctx context.Context, o Order) (Checkout, error) {
	a, err := g.alipayCall(ctx, o, true)
	if err != nil {
		return Checkout{}, err
	}
	if a.Amount != "" && amount(a.Amount) != o.Cents || len(a.QR) > 1536 || !(checkoutURL(a.QR, "qr.alipay.com") || !g.Live && checkoutURL(a.QR, "qr.alipaydev.com")) {
		return Checkout{}, ErrInvalid
	}
	return Checkout{Reference: o.ID, QR: a.QR, Expires: time.Now().Unix() + int64(o.minutes()*60)}, nil
}
func (g Gateway) queryAlipay(ctx context.Context, o Order) (Receipt, error) {
	a, err := g.alipayCall(ctx, o, false)
	if err != nil {
		return Receipt{}, err
	}
	if a.Status != "TRADE_SUCCESS" && a.Status != "TRADE_FINISHED" {
		return Receipt{}, ErrPending
	}
	return Receipt{ID: a.Order, Cents: amount(a.Amount), Transaction: a.Trade, Reference: a.Order}, nil
}

func (g Gateway) acceptCID(v url.Values) bool {
	// Native v2 gateways may omit the routing hint. A bridge must echo it.
	return g.CID == "" || v.Get("cid") == g.CID || !g.Bridge && !v.Has("cid")
}

func (g Gateway) epayRequest(ctx context.Context, o Order, create bool) (url.Values, error) {
	params := url.Values{"pid": {g.Merchant}, "out_trade_no": {o.ID}, "sign_type": {"RSA"}, "timestamp": {strconv.FormatInt(time.Now().Unix(), 10)}}
	path := "/api/pay/query"
	if create {
		if net.ParseIP(o.ClientIP) == nil {
			return nil, ErrInvalid
		}
		path = "/api/pay/create"
		params.Set("method", "jump")
		params.Set("type", g.Method)
		if g.CID != "" {
			params.Set("cid", g.CID)
		}
		params.Set("clientip", o.ClientIP)
		params.Set("money", money(o.Cents))
		params.Set("name", o.description())
		params.Set("notify_url", g.hook())
		params.Set("return_url", g.Origin+"/pay?order="+o.ID)
		params.Set("fee_mode", "0")
	}
	raw, err := g.postForm(ctx, g.Endpoint+path, params)
	if err != nil {
		return nil, err
	}
	fields, err := responseFields(raw)
	if err != nil {
		return nil, err
	}
	v := url.Values{}
	for key, raw := range fields {
		var str string
		if len(raw) > 0 && raw[0] == '"' {
			if json.Unmarshal(raw, &str) != nil {
				return nil, ErrInvalid
			}
		} else {
			var number json.Number
			if string(raw) == "null" || json.Unmarshal(raw, &number) != nil {
				return nil, ErrInvalid
			}
			str = number.String()
		}
		if strings.ContainsAny(str, "\r\n\x00") || strings.Contains(str, "&") && key != "pay_info" {
			return nil, ErrInvalid
		}
		v.Set(key, str)
	}
	if v.Get("sign_type") != "RSA" || !fresh(v.Get("timestamp")) || !verify(g.Public, canonical(v, false), v.Get("sign")) {
		return nil, ErrInvalid
	}
	if v.Get("code") != "0" {
		if !create && v.Get("pid") == g.Merchant && v.Get("out_trade_no") == o.ID && g.acceptCID(v) {
			return v, ErrRemote
		}
		return nil, ErrRemote
	}
	if !g.acceptCID(v) || create && v.Has("money") && amount(v.Get("money")) != o.Cents || !idPattern.MatchString(v.Get("trade_no")) || v.Has("pid") && v.Get("pid") != g.Merchant || v.Has("type") && v.Get("type") != g.Method ||
		v.Has("out_trade_no") && v.Get("out_trade_no") != o.ID || v.Has("currency") && v.Get("currency") != "CNY" {
		return nil, ErrInvalid
	}
	return v, nil
}
func (g Gateway) epayCheckout(ctx context.Context, o Order) (Checkout, error) {
	v, e := g.epayRequest(ctx, o, true)
	if e != nil {
		return Checkout{}, e
	}
	out := Checkout{Reference: o.ID, PlatformTrade: v.Get("trade_no")}
	content := v.Get("pay_info")
	trusted, _ := url.Parse(g.Endpoint)
	valid := checkoutURL(content, trusted.Host) || checkoutURL(content, "openapi.alipay.com") || checkoutURL(content, "wx.tenpay.com") || checkoutURL(content, "qr.alipay.com")
	switch {
	case v.Get("pay_type") == "jump" && valid && len(content) <= 8192:
		out.URL = content
	case v.Get("pay_type") == "qrcode" && (valid || g.Method == "wxpay" && strings.HasPrefix(content, "weixin://wxpay/")) && len(content) <= 1536:
		out.QR = content
	default:
		return Checkout{}, ErrInvalid
	}
	return out, nil
}
func (g Gateway) queryEPay(ctx context.Context, o Order) (Receipt, error) {
	v, e := g.epayRequest(ctx, o, false)
	if e != nil {
		return Receipt{}, e
	}
	if v.Get("pid") != g.Merchant || v.Get("type") != g.Method || v.Get("out_trade_no") != o.ID {
		return Receipt{}, ErrInvalid
	}
	if v.Get("status") != "1" || v.Get("refundmoney") != "" && amount(v.Get("refundmoney")) != 0 {
		return Receipt{}, ErrPending
	}
	return Receipt{ID: o.ID, Reference: o.ID, Transaction: v.Get("trade_no"), Cents: amount(v.Get("money"))}, nil
}
