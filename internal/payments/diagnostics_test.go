package payments

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGMPaySevenInlineCheckouts(t *testing.T) {
	g := gmTestGateway()
	evm := "0x" + strings.Repeat("12", 20)
	addresses := map[string]string{"tron": "TBXSw8fM4jpQkGc6zZjsVABFpVN7UvXPdV", "ethereum": evm, "binance": evm, "polygon": evm, "plasma": evm, "aptos": "0x" + strings.Repeat("ac", 32), "solana": strings.Repeat("1", 31) + "2"}
	for net, addr := range addresses {
		g.Kind = "usdt_" + net
		actual := "1.000001"
		if net == "binance" {
			actual = "1.000000000000000001"
		}
		order := Order{ID: NewID(), Cents: 100, Inline: true}
		q := gmQuote{Version: json.RawMessage("2"), Trade: "gm1", Order: order.ID, Amount: "1", Actual: json.Number(actual), Currency: "CNY", Address: addr, Token: "USDT", Status: 1, Expires: time.Now().Unix() + 60, Network: net}
		g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
			row := q
			switch r.Method + " " + r.URL.Path {
			case "POST /payments/gmpay/v1/order/create-transaction":
			case "GET /pay/checkout-counter-resp/gm1":
				row.Expires *= 1000
				row.Type = "gmpay"
			default:
				t.Fatal(r.URL)
			}
			return response(map[string]any{"status_code": 200, "data": row}), nil
		})
		result, e := g.Create(t.Context(), order)
		if e != nil || result.Address != addr || result.URL != "" || result.USDT != actual || !g.MatchesQuote(result.Reference, result.QuoteTrade, addr, actual) || g.MatchesQuote(result.Reference, result.QuoteTrade, addr, "1") {
			t.Fatal(net, e)
		}
		for _, invalid := range []string{addr + "0", strings.Repeat("1", 32), "0x" + strings.Repeat("00", 32), "../bad"} {
			if g.ValidInlineQuote(invalid, "1") {
				t.Fatal("invalid address", net)
			}
		}
	}
}

func TestGMPayAuthenticatedBridge(t *testing.T) {
	g := gmTestGateway()
	g.Bridge = true
	o := Order{ID: NewID(), Cents: 150, Reference: gmReference("tron", "gm7", "destination", "0.56")}
	fault := ""
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		var req map[string]string
		if json.NewDecoder(r.Body).Decode(&req) != nil || r.Method != "POST" || req["operation"] == "" || req["signature"] != gmSign(req, g.Secret) || req["network"] != "tron" {
			t.Fatal("bridge authentication")
		}
		if req["operation"] == "version" {
			req["version"] = "v1.4.9"
			if fault == "nonce" {
				req["nonce"] = NewID()
			}
			req["signature"] = gmSign(req, g.Secret)
			return response(req), nil
		}
		if req["order_id"] != o.ID || r.URL.Path != "/hopaxis/v2/receipt" {
			t.Fatal("wrong bridge target")
		}
		if fault == "pending" {
			req["status"] = "pending"
			req["signature"] = gmSign(req, g.Secret)
			return response(req), nil
		}
		receipt := map[string]any{"trade_id": "gm7", "order_id": o.ID, "network": "tron", "actual_amount": json.Number("0.56"), "amount": json.Number("1.5"), "token": "USDT", "pid": g.Merchant, "status": 2, "receive_address": "destination", "block_transaction_id": strings.Repeat("aa", 32)}
		if fault == "address" {
			receipt["receive_address"] = "other"
		}
		receipt["signature"] = gmSign(receipt, g.Secret)
		if fault == "forged" {
			receipt["signature"] = strings.Repeat("0", 64)
		}
		return response(receipt), nil
	})
	if summary, e := g.SelfCheck(t.Context()); e != nil || !strings.Contains(summary, "v1.4.9") {
		t.Fatal(e)
	}
	fault = "nonce"
	if _, e := g.SelfCheck(t.Context()); e == nil {
		t.Fatal("accepted stale capability")
	}
	for _, fault = range []string{"", "forged", "pending", "address"} {
		_, e := g.Query(t.Context(), o)
		if (fault == "") != (e == nil) || (fault == "pending") != errors.Is(e, ErrPending) {
			t.Fatal(fault, e)
		}
	}
}
func TestEPayCIDBindings(t *testing.T) {
	private, merchant := keys(t)
	platform, pub := keys(t)
	g := Gateway{Kind: "epay", Origin: "https://panel.invalid", Channel: Channel{Merchant: "1001", CID: "198", Method: "alipay", Endpoint: "https://merchant.invalid", Live: true, Private: private, Public: pub, Bridge: true}}
	o := Order{Cents: 155, ClientIP: "192.0.2.1", ID: NewID(), Product: "服务充值"}
	o.Reference = o.ID
	redirect, e := g.Create(t.Context(), o)
	if e != nil {
		t.Fatal(e)
	}
	u, e := url.Parse(redirect.URL)
	if e != nil || u.Query().Get("cid") != "198" || u.Query().Get("name") != o.Product || !verify(merchant, canonical(u.Query(), false), u.Query().Get("sign")) {
		t.Fatal("redirect CID")
	}
	bad := g
	bad.CID = "0&bad"
	if bad.valid() || bad.Identity() == g.Identity() {
		t.Fatal("CID invalid or unbound")
	}
	fault := ""
	signed := func(v url.Values) url.Values {
		v.Set("sign_type", "RSA")
		v.Set("timestamp", strconv.FormatInt(time.Now().Unix(), 10))
		sig, e := sign(platform, canonical(v, false))
		if e != nil {
			t.Fatal(e)
		}
		v.Set("sign", sig)
		return v
	}
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.ParseForm() != nil || !verify(merchant, canonical(r.PostForm, false), r.FormValue("sign")) {
			t.Fatal("unsigned request")
		}
		v := url.Values{"code": {"0"}, "cid": {"198"}, "pid": {g.Merchant}, "out_trade_no": {r.FormValue("out_trade_no")}, "trade_no": {"trade"}, "money": {"1.55"}, "type": {g.Method}}
		if fault == "cid" {
			v.Set("cid", "200")
		}
		if r.URL.Path == "/api/pay/create" {
			if r.FormValue("cid") != "198" {
				t.Fatal("missing api CID")
			}
			v.Set("pay_type", "qrcode")
			v.Set("pay_info", "https://qr.alipay.com/test")
		} else {
			v.Set("status", "1")
		}
		m := map[string]string{}
		for k, vals := range signed(v) {
			m[k] = vals[0]
		}
		return response(m), nil
	})
	o.Scene = "api"
	if c, e := g.Create(t.Context(), o); e != nil || c.QR == "" {
		t.Fatal(e)
	}
	if _, e := g.SelfCheck(t.Context()); e != nil {
		t.Fatal(e)
	}
	if _, e := g.Query(t.Context(), o); e != nil {
		t.Fatal(e)
	}
	fault = "cid"
	if _, e := g.Query(t.Context(), o); e == nil {
		t.Fatal("different channel authorized")
	}
	if _, e := g.Create(t.Context(), o); e == nil {
		t.Fatal("wrong channel on create")
	}
	for _, cid := range []string{"", "201", "198"} {
		v := signed(url.Values{"pid": {g.Merchant}, "trade_status": {"TRADE_SUCCESS"}, "money": {"1.55"}, "type": {g.Method}, "out_trade_no": {o.ID}, "trade_no": {"trade"}, "cid": {cid}})
		if _, e := g.Verify(t.Context(), nil, []byte(v.Encode())); (e == nil) != (cid == "198") {
			t.Fatal(cid, e)
		}
	}
}
func TestStripeMerchantInquiry(t *testing.T) {
	g := Gateway{Kind: "stripe", Origin: "https://panel.invalid", Channel: Channel{Merchant: "acct_demo", Secret: "sk_test_demo", Webhook: "whsec_demo"}}
	o := Order{ID: NewID(), Reference: "cs_demo", Cents: 199, Currency: "USD"}
	paid := false
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+g.Secret {
			t.Fatal("unauthorized stripe request")
		}
		if r.URL.Path == "/v1/account" {
			return response(map[string]string{"id": g.Merchant}), nil
		}
		if r.URL.Path != "/v1/checkout/sessions/cs_demo" {
			t.Fatal(r.URL)
		}
		s := stripeSession{ID: o.Reference, Client: o.ID, Metadata: map[string]string{"hopaxis_order": o.ID}, Live: new(false), Currency: "usd", Total: 199, Mode: "payment"}
		if paid {
			s.Paid = "paid"
			s.Payment = "pi_123"
			s.Status = "complete"
		}
		return response(s), nil
	})
	if _, e := g.SelfCheck(t.Context()); e != nil {
		t.Fatal(e)
	}
	if _, e := g.Query(t.Context(), o); !errors.Is(e, ErrPending) {
		t.Fatal(e)
	}
	paid = true
	if _, e := g.Query(t.Context(), o); e != nil {
		t.Fatal(e)
	}
	o.Cents++
	if _, e := g.Query(t.Context(), o); !errors.Is(e, ErrInvalid) {
		t.Fatal("mismatched stripe total")
	}
}
