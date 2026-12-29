package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/payments"
)

// Never delegate to a network transport. The controller still receives real
// HTTPS requests on loopback via testConsole's separate, explicit transport.
type paypalFixture struct {
	order    atomic.Value
	calls    atomic.Int32
	captures atomic.Int32
}

func (p *paypalFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	p.calls.Add(1)
	if r.URL.Scheme != "https" || r.URL.Host != "api-m.sandbox.paypal.com" {
		return nil, fmt.Errorf("unexpected merchant host")
	}
	var body string
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/oauth2/token":
		body = `{"access_token":"local-token"}`
	case "POST /v2/checkout/orders":
		id := r.Header.Get("PayPal-Request-Id")
		if id == "" {
			return nil, fmt.Errorf("missing PayPal order key")
		}
		p.order.Store(id)
		body = `{"id":"MOCK123","links":[{"rel":"approve","href":"https://www.sandbox.paypal.com/checkoutnow?token=MOCK123"}]}`
	case "GET /v2/checkout/orders/MOCK123":
		status, captures := "APPROVED", "[]"
		if p.captures.Load() != 0 {
			status = "COMPLETED"
			captures = `[{"id":"CAPTURE1","status":"COMPLETED","final_capture":true,"amount":{"currency_code":"CNY","value":"5.05"}}]`
		}
		body = fmt.Sprintf(`{"id":"MOCK123","intent":"CAPTURE","status":%q,"purchase_units":[
			{"reference_id":%q,"invoice_id":%q,"payee":{"merchant_id":"merchant1"},
			"amount":{"currency_code":"CNY","value":"5.05"},"payments":{"captures":%s}}]}`, status, p.order.Load(), p.order.Load(), captures)
	case "POST /v2/checkout/orders/MOCK123/capture":
		if r.Header.Get("PayPal-Request-Id") != fmt.Sprint("cap-", p.order.Load()) {
			return nil, fmt.Errorf("unexpected PayPal capture key")
		}
		p.captures.Add(1)
		body = `{"id":"MOCK123"}`
	default:
		return nil, fmt.Errorf("unexpected merchant operation")
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestPaymentsPayPalAccountBinding(t *testing.T) {
	provider := new(paypalFixture)
	old := http.DefaultTransport
	http.DefaultTransport = provider
	defer func() { http.DefaultTransport = old }()
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	file := filepath.Join(t.TempDir(), "payments.json")
	t.Setenv("HOPAXIS_PAYMENT_FILE", file)
	cfg, _ := json.Marshal(payments.Config{Origin: "https://panel.invalid", Channels: map[string]payments.Channel{
		"paypal": {Merchant: "merchant1", App: "testApp", Secret: "mock-only", Webhook: "webhook1"},
	}})
	if e := os.WriteFile(file, cfg, 0600); e != nil {
		t.Fatal(e)
	}
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	aliceID, alice := paymentBuyer(t, s, guest, "alice@hopaxis.invalid")
	bobID, bob := paymentBuyer(t, s, guest, "bob@hopaxis.invalid")
	admin.call(t, "POST /payments/settings", `{"enabled":["paypal"],"min_cents":100,"max_cents":10000}`, 200)
	type view struct {
		Account string         `json:"account"`
		Orders  []paymentOrder `json:"orders"`
	}
	read := func(client webClient, want string) view {
		t.Helper()
		raw, _ := client.call(t, "GET /pay", "", 200)
		var v view
		if json.Unmarshal(raw, &v) != nil || v.Account != want {
			t.Fatal("incorrect current account")
		}
		return v
	}
	form := read(alice, aliceID)
	create := func(account string) string {
		return fmt.Sprintf(`{"provider":"paypal","request_id":"paypal_request_1","cents":505,"account":%q}`, account)
	}
	// An old tab is still displaying Alice's form but now sends Bob's cookie.
	bob.call(t, "POST /pay", `{"provider":"paypal","request_id":"paypal_request_1","cents":505}`, 400)
	bob.call(t, "POST /pay", create(""), 400)
	bob.call(t, "POST /pay", create(form.Account), 401)
	if len(read(bob, bobID).Orders) != 0 || len(read(alice, aliceID).Orders) != 0 || provider.calls.Load() != 0 {
		t.Fatal("stale form reached gateway or created an order")
	}
	raw, _ := alice.call(t, "POST /pay", create(form.Account), 200)
	var order struct{ ID string }
	if json.Unmarshal(raw, &order) != nil || order.ID == "" || provider.order.Load() != order.ID {
		t.Fatal("missing PayPal order")
	}
	pending := read(alice, aliceID)
	if len(pending.Orders) != 1 || pending.Orders[0].Provider != "paypal" || pending.Orders[0].URL == "" || pending.Orders[0].Status != "pending" || len(read(bob, bobID).Orders) != 0 {
		t.Fatal("PayPal checkout isolation")
	}
	confirm := "POST /pay/orders/" + order.ID + "/confirm"
	before := provider.calls.Load()
	guest.call(t, confirm, "{}", 401)
	bob.call(t, confirm, "{}", 404)
	if provider.calls.Load() != before || provider.captures.Load() != 0 {
		t.Fatal("stranger contacted PayPal")
	}
	alice.call(t, confirm, "{}", 200)
	done := read(alice, aliceID)
	if len(done.Orders) != 1 || done.Orders[0].Status != "sandbox" || done.Orders[0].URL != "" || provider.captures.Load() != 1 {
		t.Fatal("owner failed to confirm the same PayPal order")
	}
	before = provider.calls.Load()
	bob.call(t, confirm, "{}", 404)
	alice.call(t, confirm, "{}", 200)
	if provider.calls.Load() != before {
		t.Fatal("completed order contacted PayPal again")
	}
	alice.call(t, "POST /portal/logout", "{}", 200)
	alice.call(t, "GET /pay", "", 401)
	alice.call(t, "POST /pay", create(form.Account), 401)
	alice.call(t, confirm, "{}", 401)
}
