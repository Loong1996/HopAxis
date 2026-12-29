package payments

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

type mockTransport func(*http.Request) (*http.Response, error)

func (m mockTransport) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }
func response(body any) *http.Response {
	data, _ := json.Marshal(body)
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data)))}
}
func keys(t *testing.T) (string, string) {
	t.Helper()
	k, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := x509.MarshalPKIXPublicKey(k.Public())
	if e != nil {
		t.Fatal(e)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})), string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw}))
}
func TestMoneyAndConfiguration(t *testing.T) {
	for raw, want := range map[string]int64{"0": 0, "0.01": 1, "0.1": 10, "0.10": 10, "1000.50": 100050, "-10": -1, "10.000": -1, "1e3": -1, "+": -1, "1.2.3": -1, "NaN": -1} {
		if got := amount(raw); got != want {
			t.Errorf("%s -> %d", raw, got)
		}
	}
	for _, origin := range []string{"http://example.com", "https://foo:bar@example.com", "https://example.com/path", "https://example.com?x=y"} {
		if secureOrigin(origin) {
			t.Error(origin)
		}
	}
	cfg := `{"origin":"https://payments.example.org","channels":{"stripe":{"merchant":"acct_foo","secret":"sk_test_mock","webhook":"whsec_notreal","live":false}}}`
	if _, e := Load(strings.NewReader(cfg)); e != nil {
		t.Fatal(e)
	}
	if _, e := Load(strings.NewReader(strings.Replace(cfg, "false", "true", 1))); e == nil {
		t.Fatal("accepted test credentials on live")
	}
	if _, e := Load(strings.NewReader(cfg + "{}")); e == nil {
		t.Fatal("trailing config")
	}
}

func TestStripeSignedWebhookReconcilesMerchantSession(t *testing.T) {
	ctx := context.Background()
	g := Gateway{Kind: "stripe", Origin: "https://panel.invalid", Channel: Channel{Merchant: "acct_test", Secret: "sk_test_mock", Webhook: "whsec_mock"}}
	o := Order{ID: NewID(), Cents: 150}
	var live bool
	s := stripeSession{ID: "cs_test_abc", URL: "https://checkout.stripe.com/mock", Live: &live, Client: o.ID, Total: 150, Currency: "cny", Mode: "payment", Status: "complete", Paid: "paid", Payment: "pi_mock", Metadata: map[string]string{"hopaxis_order": o.ID}}
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.stripe.com" || r.Header.Get("Authorization") != "Bearer sk_test_mock" {
			t.Fatal("unexpected host or credential")
		}
		switch r.URL.Path {
		case "/v1/account":
			return response(map[string]string{"id": "acct_test"}), nil
		case "/v1/checkout/sessions":
			raw, _ := io.ReadAll(r.Body)
			f, _ := url.ParseQuery(string(raw))
			if f.Get("client_reference_id") != o.ID || f.Get("line_items[0][price_data][unit_amount]") != "150" || r.Header.Get("Idempotency-Key") != o.ID {
				t.Fatal("checkout body")
			}
		case "/v1/checkout/sessions/" + s.ID:
		default:
			t.Fatal(r.URL.Path)
		}
		return response(s), nil
	})
	checkout, e := g.Create(ctx, o)
	if e != nil || checkout.Reference != s.ID {
		t.Fatal(checkout, e)
	}
	raw, _ := json.Marshal(map[string]any{"type": "checkout.session.completed", "livemode": false, "data": map[string]any{"object": s}})
	signEvent := func(at int64) http.Header {
		ts := strconv.FormatInt(at, 10)
		mac := hmac.New(sha256.New, []byte(g.Webhook))
		mac.Write([]byte(ts + "."))
		mac.Write(raw)
		h := make(http.Header)
		h.Set("Stripe-Signature", "t="+ts+",v1=bogus,v1="+hex.EncodeToString(mac.Sum(nil)))
		return h
	}
	h := signEvent(time.Now().Unix())
	receipt, e := g.Verify(ctx, h, raw)
	if e != nil || receipt.Cents != o.Cents || receipt.Transaction != s.Payment || receipt.ID != o.ID {
		t.Fatal(receipt, e)
	}
	if _, e = g.Verify(ctx, h, append(raw, ' ')); e == nil {
		t.Fatal("changed raw payload")
	}
	if _, e = g.Verify(ctx, signEvent(time.Now().Unix()-310), raw); e == nil {
		t.Fatal("stale")
	}
	s.Currency = "usd"
	if _, e = g.Verify(ctx, h, raw); e == nil {
		t.Fatal("unexpected currency")
	}
	s.Currency = "cny"
	s.Total = 120
	if _, e = g.Verify(ctx, h, raw); e == nil {
		t.Fatal("wrong provider amount")
	}
	s.Total = 150
	g.Merchant = "acct_2"
	if _, e = g.Verify(ctx, h, raw); e == nil {
		t.Fatal("wrong merchant")
	}
}

func TestRedirectProviders(t *testing.T) {
	priv, pub := keys(t)
	signer, platform := keys(t)
	ctx := context.Background()
	for _, kind := range []string{"alipay", "epay"} {
		g := Gateway{Kind: kind, Origin: "https://panel.invalid", Channel: Channel{Merchant: "1001", App: "981", Private: priv, Public: platform, Live: true, Endpoint: "https://epay.invalid", Method: "wxpay"}}
		if !g.valid() {
			t.Fatal(kind)
		}
		o := Order{ID: NewID(), Cents: 1050}
		c, e := g.Create(ctx, o)
		if e != nil {
			t.Fatal(e)
		}
		u, e := url.Parse(c.URL)
		if e != nil {
			t.Fatal(e)
		}
		q := u.Query()
		if !verify(pub, canonical(q, kind == "alipay"), q.Get("sign")) || q.Get("notify_url") != g.hook() {
			t.Fatal("redirect signature")
		}
		v := url.Values{"out_trade_no": {o.ID}, "trade_status": {"TRADE_SUCCESS"}, "trade_no": {"remote_42"}}
		if kind == "alipay" {
			v.Set("total_amount", "10.50")
			v.Set("sign_type", "RSA2")
			v.Set("app_id", g.App)
			v.Set("seller_id", g.Merchant)
			v.Set("notify_type", "trade_status_sync")
		} else {
			v.Set("money", "10.50")
			v.Set("pid", g.Merchant)
			v.Set("sign_type", "RSA")
			v.Set("type", g.Method)
			v.Set("timestamp", strconv.FormatInt(time.Now().Unix(), 10))
		}
		signature, _ := sign(signer, canonical(v, false))
		v.Set("sign", signature)
		raw := []byte(v.Encode())
		receipt, e := g.Verify(ctx, nil, raw)
		if e != nil || receipt.ID != o.ID || receipt.Cents != o.Cents || receipt.Reference != o.ID {
			t.Fatal(kind, receipt, e)
		}
		if _, e = g.Verify(ctx, nil, append(raw, []byte("&trade_status=TRADE_SUCCESS")...)); e == nil {
			t.Fatal("duplicate key accepted")
		}
		g.Merchant = "1010"
		if _, e = g.Verify(ctx, nil, raw); e == nil {
			t.Fatal("wrong payee")
		}
		g.Merchant = "1001"
		v.Set("trade_no", "wrong")
		if _, e = g.Verify(ctx, nil, []byte(v.Encode())); e == nil {
			t.Fatal("tampered reference")
		}
	}
}

func TestWeChatSignedNativeAndAuthenticatedResource(t *testing.T) {
	ctx := context.Background()
	priv, merchant := keys(t)
	signer, pub := keys(t)
	g := Gateway{Kind: "wechat", Origin: "https://pay.invalid", Channel: Channel{Merchant: "42", App: "wxApp", Secret: strings.Repeat("0", 32), Private: priv, Public: pub, Live: true, KeyID: "PUB_KEY_ID_test", Serial: "abcde"}}
	o := Order{ID: NewID(), Cents: 630}
	signed := func(raw []byte) http.Header {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		sig, e := sign(signer, ts+"\nnonce\n"+string(raw)+"\n")
		if e != nil {
			t.Fatal(e)
		}
		h := http.Header{}
		h.Set("Wechatpay-Timestamp", ts)
		h.Set("Wechatpay-Nonce", "nonce")
		h.Set("Wechatpay-Serial", g.KeyID)
		h.Set("Wechatpay-Signature", sig)
		return h
	}
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		reqBody, _ := io.ReadAll(r.Body)
		fields := map[string]string{}
		for _, p := range strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "WECHATPAY2-SHA256-RSA2048 "), ",") {
			k, v, _ := strings.Cut(p, "=")
			fields[k] = strings.Trim(v, "\"")
		}
		if !verify(merchant, "POST\n"+r.URL.Path+"\n"+fields["timestamp"]+"\n"+fields["nonce_str"]+"\n"+string(reqBody)+"\n", fields["signature"]) {
			t.Fatal("request not signed")
		}
		payload := `{"code_url":"weixin://wxpay/sample"}`
		return &http.Response{StatusCode: 200, Header: signed([]byte(payload)), Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	c, e := g.Create(ctx, o)
	if e != nil || c.QR != "weixin://wxpay/sample" {
		t.Fatal(c, e)
	}
	plain, _ := json.Marshal(map[string]any{"mchid": g.Merchant, "appid": g.App, "transaction_id": "wx_515", "out_trade_no": o.ID, "trade_state": "SUCCESS", "trade_type": "NATIVE", "amount": map[string]any{"currency": "CNY", "total": o.Cents}})
	block, _ := aes.NewCipher([]byte(g.Secret))
	ciphertext, _ := cipher.NewGCM(block)
	nonce := []byte("123456789012")
	body := ciphertext.Seal(nil, nonce, plain, []byte("transaction"))
	raw, _ := json.Marshal(map[string]any{"event_type": "TRANSACTION.SUCCESS", "resource": map[string]string{"algorithm": "AEAD_AES_256_GCM", "original_type": "transaction", "nonce": string(nonce), "associated_data": "transaction", "ciphertext": base64.StdEncoding.EncodeToString(body)}})
	h := signed(raw)
	receipt, e := g.Verify(ctx, h, raw)
	if e != nil || receipt.ID != o.ID || receipt.Cents != o.Cents {
		t.Fatal(receipt, e)
	}
	wrong := g
	wrong.Merchant = "other"
	if _, e = wrong.Verify(ctx, h, raw); e == nil {
		t.Fatal("wrong account")
	}
	wrong = g
	wrong.Secret = strings.Repeat("1", 32)
	if _, e = wrong.Verify(ctx, h, raw); e == nil {
		t.Fatal("wrong decryption key")
	}
	h.Set("Wechatpay-Serial", "untrusted")
	if _, e = g.Verify(ctx, h, raw); e == nil {
		t.Fatal("wrong public key ID")
	}
}

func TestPayPalApprovalAndFinalCapture(t *testing.T) {
	ctx := context.Background()
	g := Gateway{Kind: "paypal", Origin: "https://payments.invalid", Channel: Channel{Merchant: "A123ABC4", App: "testID", Secret: "testSecret", Webhook: "wh_123"}}
	o := Order{ID: NewID(), Reference: "PAYPAL123", Cents: 505}
	captures := 0
	accepted := true
	g.transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api-m.sandbox.paypal.com" {
			t.Fatal("unauthorized host")
		}
		switch r.URL.Path {
		case "/v1/oauth2/token":
			return response(map[string]string{"access_token": "abc"}), nil
		case "/v2/checkout/orders":
			return response(map[string]any{"id": o.Reference, "links": []any{map[string]string{"rel": "payer-action", "href": "https://www.sandbox.paypal.com/checkoutnow?token=" + o.Reference}}}), nil
		case "/v2/checkout/orders/" + o.Reference:
			status := "APPROVED"
			unit := map[string]any{"payee": map[string]string{"merchant_id": g.Merchant}, "amount": ppMoney{"CNY", "5.05"}, "reference_id": o.ID, "invoice_id": o.ID}
			if captures > 0 {
				status = "COMPLETED"
				unit["payments"] = map[string]any{"captures": []any{map[string]any{"status": "COMPLETED", "amount": ppMoney{"CNY", "5.05"}, "id": "cap1", "final_capture": true}}}
			}
			return response(map[string]any{"id": o.Reference, "intent": "CAPTURE", "status": status, "purchase_units": []any{unit}}), nil
		case "/v2/checkout/orders/" + o.Reference + "/capture":
			if r.Header.Get("PayPal-Request-Id") != "cap-"+o.ID {
				t.Fatal("unstable capture key")
			}
			captures++
			return response(map[string]string{"id": o.Reference}), nil
		case "/v1/notifications/verify-webhook-signature":
			status := "SUCCESS"
			if !accepted {
				status = "FAILED"
			}
			return response(map[string]string{"verification_status": status}), nil
		default:
			t.Fatal("unexpected PayPal request")
		}
		return nil, ErrRemote
	})
	c, e := g.Create(ctx, o)
	if e != nil || c.Reference != o.Reference {
		t.Fatal(c, e)
	}
	altered := o
	altered.Cents++
	if _, e = g.Capture(ctx, altered); e == nil || captures != 0 {
		t.Fatal("capture before order matched")
	}
	r, e := g.Capture(ctx, o)
	if e != nil || r.Transaction != "cap1" || r.Cents != 505 || captures != 1 {
		t.Fatal(r, e)
	}
	if _, e = g.Capture(ctx, o); e != nil || captures != 1 {
		t.Fatal("duplicate capture")
	}
	raw := []byte(`{"event_type":"PAYMENT.CAPTURE.COMPLETED","resource":{"id":"cap1","supplementary_data":{"related_ids":{"order_id":"PAYPAL123"}}}}`)
	h := http.Header{}
	for _, k := range []string{"Paypal-Auth-Algo", "Paypal-Transmission-Id", "Paypal-Transmission-Sig"} {
		h.Set(k, "sample")
	}
	h.Set("Paypal-Transmission-Time", time.Now().UTC().Format(time.RFC3339))
	h.Set("Paypal-Cert-Url", "https://api.sandbox.paypal.com/v1/notifications/certs/mock")
	if hook, e := g.Verify(ctx, h, raw); e != nil || hook != r {
		t.Fatal(hook, e)
	}
	accepted = false
	if _, e = g.Verify(ctx, h, raw); e == nil {
		t.Fatal("unsigned event accepted")
	}
}
