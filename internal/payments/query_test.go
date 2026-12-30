package payments

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAliScenesAndSignedInquiry(t *testing.T) {
	private, merchant := keys(t)
	platform, public := keys(t)
	g := Gateway{Kind: "alipay", Origin: "https://panel.test", Channel: Channel{Merchant: "2088", App: "1001", Private: private, Public: public, Live: true}}
	order := Order{ID: NewID(), Cents: 1050, Subscription: true}
	order.Reference = order.ID
	for scene, code := range map[string]string{"page": "FAST_INSTANT_TRADE_PAY", "wap": "QUICK_WAP_WAY"} {
		order.Scene = scene
		out, err := g.Create(t.Context(), order)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(out.URL)
		params := u.Query()
		if params.Get("method") != "alipay.trade."+scene+".pay" || !strings.Contains(params.Get("biz_content"), code) || !verify(merchant, canonical(params, true), params.Get("sign")) {
			t.Fatal("wrong Alipay scene", scene)
		}
	}
	order.Scene = "qr"
	fault := ""
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != g.alipayURL() || r.ParseForm() != nil || !verify(merchant, canonical(r.PostForm, true), r.FormValue("sign")) || r.FormValue("app_id") != g.App || !strings.Contains(r.FormValue("biz_content"), order.ID) {
			t.Fatal("bad signed Alipay request")
		}
		payload := map[string]string{"code": "10000", "out_trade_no": order.ID, "seller_id": g.Merchant}
		method := r.FormValue("method")
		switch method {
		case "alipay.trade.precreate":
			payload["qr_code"] = "https://qr.alipay.com/local"
		case "alipay.trade.query":
			payload["trade_no"], payload["total_amount"], payload["trade_status"] = "platform-1", "10.50", "TRADE_SUCCESS"
		default:
			t.Fatal("unexpected method", method)
		}
		switch fault {
		case "amount":
			payload["total_amount"] = "10.51"
		case "merchant":
			payload["seller_id"] = "someone-else"
		case "order":
			payload["out_trade_no"] = NewID()
		case "pending":
			payload["trade_status"] = "WAIT_BUYER_PAY"
		case "currency":
			payload["trans_currency"] = "USD"
		}
		signed, _ := json.Marshal(payload)
		signature, _ := sign(platform, string(signed))
		if fault == "signature" {
			signature += "invalid"
		}
		return response(map[string]any{strings.ReplaceAll(method, ".", "_") + "_response": json.RawMessage(signed), "sign": signature}), nil
	})
	out, e := g.Create(t.Context(), order)
	if e != nil || out.QR != "https://qr.alipay.com/local" || out.Reference != order.ID {
		t.Fatal("bad signed QR")
	}
	for _, fault = range []string{"", "amount", "merchant", "order", "pending", "currency", "signature"} {
		r, err := g.Query(t.Context(), order)
		if (err == nil) != (fault == "") || err == nil && r.Transaction != "platform-1" || errors.Is(err, ErrPending) != (fault == "pending") {
			t.Fatal(fault, err)
		}
	}
}
func TestEPayAPICheckoutAndInquiry(t *testing.T) {
	private, merchant := keys(t)
	platform, public := keys(t)
	g := Gateway{Kind: "epay", Origin: "https://panel.test", Channel: Channel{Merchant: "1077", Method: "wxpay", Endpoint: "https://collector.test", Private: private, Public: public, Live: true}}
	o := Order{ID: NewID(), Cents: 412, Scene: "api", ClientIP: "192.0.2.7"}
	o.Reference = o.ID
	fault := ""
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Host != "collector.test" || r.ParseForm() != nil || !verify(merchant, canonical(r.PostForm, false), r.FormValue("sign")) || r.FormValue("pid") != g.Merchant || r.FormValue("out_trade_no") != o.ID {
			t.Fatal("bad EPay request")
		}
		values := url.Values{"code": {"0"}, "timestamp": {strconv.FormatInt(time.Now().Unix(), 10)}, "trade_no": {"trx-19"}, "sign_type": {"RSA"}}
		switch r.URL.Path {
		case "/api/pay/create":
			if r.FormValue("clientip") != o.ClientIP || r.FormValue("method") != "jump" || r.FormValue("money") != "4.12" {
				t.Fatal("wrong API checkout")
			}
			values.Set("pay_type", "jump")
			values.Set("pay_info", "https://collector.test/pay/order")
			if fault == "html" {
				values.Set("pay_type", "html")
			}
			if fault == "url" {
				values.Set("pay_info", "https://untrusted.test/order")
			}
		case "/api/pay/query":
			values.Set("pid", g.Merchant)
			values.Set("type", g.Method)
			values.Set("out_trade_no", o.ID)
			values.Set("money", "4.12")
			values.Set("status", "1")
			switch fault {
			case "refund":
				values.Set("refundmoney", "1")
			case "amount":
				values.Set("money", "4.15")
			case "merchant":
				values.Set("pid", "1099")
			case "status":
				values.Set("status", "0")
			case "timestamp":
				values.Set("timestamp", "1")
			}
		default:
			t.Fatal(r.URL.Path)
		}
		signature, err := sign(platform, canonical(values, false))
		if err != nil {
			t.Fatal(err)
		}
		if fault == "signature" {
			signature = "invalid"
		}
		data := map[string]any{"sign": signature}
		for k, v := range values {
			data[k] = v[0]
		}
		data["code"] = 0
		if values.Has("status") {
			data["status"], _ = strconv.Atoi(values.Get("status"))
		}
		return response(data), nil
	})
	for _, fault = range []string{"", "html", "url", "signature"} {
		c, e := g.Create(t.Context(), o)
		if (e == nil) != (fault == "") || e == nil && (c.PlatformTrade != "trx-19" || c.URL != "https://collector.test/pay/order" || c.Reference != o.ID) {
			t.Fatal(fault, e)
		}
	}
	for _, fault = range []string{"", "refund", "amount", "merchant", "status", "timestamp", "signature"} {
		r, err := g.Query(t.Context(), o)
		if (err == nil) != (fault == "") || err == nil && r.Transaction != "trx-19" {
			t.Fatal(fault, err)
		}
	}
}

func TestWechatH5AndInquiry(t *testing.T) {
	private, merchant := keys(t)
	platform, public := keys(t)
	g := Gateway{Kind: "wechat", Origin: "https://panel.test", Channel: Channel{Merchant: "wx-test", App: "app", KeyID: "platform-key", Serial: "ser", Private: private, Public: public, Live: true}}
	o := Order{ID: NewID(), Cents: 100, Scene: "h5", ClientIP: "192.0.2.42"}
	o.Reference = o.ID
	fault := ""
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		fields := map[string]string{}
		for _, v := range strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "WECHATPAY2-SHA256-RSA2048 "), ",") {
			k, v, _ := strings.Cut(v, "=")
			fields[k] = strings.Trim(v, "\"")
		}
		if !verify(merchant, r.Method+"\n"+r.URL.RequestURI()+"\n"+fields["timestamp"]+"\n"+fields["nonce_str"]+"\n"+string(b)+"\n", fields["signature"]) {
			t.Fatal("bad WeChat request signature")
		}
		data := map[string]any{}
		if r.Method == "POST" {
			if r.URL.Path != "/v3/pay/transactions/h5" || !strings.Contains(string(b), o.ClientIP) {
				t.Fatal("missing H5 scene")
			}
			data["h5_url"] = "https://wx.tenpay.com/cgi-bin/mweb?prepay_id=foo"
			if fault == "url" {
				data["h5_url"] = "http://untrusted.test"
			}
		} else {
			if r.URL.Path != "/v3/pay/transactions/out-trade-no/"+o.ID || r.URL.Query().Get("mchid") != g.Merchant {
				t.Fatal("wrong inquiry")
			}
			data = map[string]any{"trade_state": "SUCCESS", "trade_type": "MWEB", "mchid": g.Merchant, "appid": g.App, "out_trade_no": o.ID, "transaction_id": "wechat-receipt", "amount": map[string]any{"total": 100, "currency": "CNY"}}
			if fault == "scene" {
				data["trade_type"] = "NATIVE"
			}
			if fault == "merchant" {
				data["mchid"] = "other"
			}
			if fault == "pending" {
				data["trade_state"] = "NOTPAY"
			}
		}
		body, _ := json.Marshal(data)
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		signature, _ := sign(platform, ts+"\nnonce\n"+string(body)+"\n")
		if fault == "signature" {
			signature += "broken"
		}
		res := response(data)
		res.Header.Set("Wechatpay-Timestamp", ts)
		res.Header.Set("Wechatpay-Signature", signature)
		res.Header.Set("Wechatpay-Nonce", "nonce")
		res.Header.Set("Wechatpay-Serial", g.KeyID)
		return res, nil
	})
	for _, fault = range []string{"", "url", "signature"} {
		c, e := g.Create(t.Context(), o)
		if (e == nil) != (fault == "") || e == nil && (!strings.Contains(c.URL, "redirect_url=") || c.Expires <= time.Now().Unix()) {
			t.Fatal(fault, e)
		}
	}
	for _, fault = range []string{"", "merchant", "scene", "signature", "pending"} {
		_, e := g.Query(t.Context(), o)
		if (e == nil) != (fault == "") {
			t.Fatal(fault, e)
		}
	}
}
