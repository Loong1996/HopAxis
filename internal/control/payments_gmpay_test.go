package control

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bytes"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
	qrcode "github.com/skip2/go-qrcode"
)

func TestPaymentsGMPayOrderToLedger(t *testing.T) {
	t.Run("hosted", func(t *testing.T) { testGMPayLedger(t, false) })
	t.Run("inline", func(t *testing.T) { testGMPayLedger(t, true) })
}

func testGMPayLedger(t *testing.T, inline bool) {
	alerts := make(chan string, 40)
	oldHook := paymentAlertHook
	paymentAlertHook = func(_ *Server, msg string) { alerts <- msg }
	defer func() { paymentAlertHook = oldHook }()
	const secret = "local-only-merchant-credential"
	address := "TTestTronAddress001"
	if inline {
		address = "TBXSw8fM4jpQkGc6zZjsVABFpVN7UvXPdV" // synthetic 0x41 + 20 x 0x11
	}
	const trade = "20260523171652123456001"
	var requests atomic.Int32
	expires := time.Now().Unix() + 600
	// The gateway is an HTTPS loopback fixture. The production client neither
	// follows redirects nor accepts an insecure endpoint.
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := map[string]any{"trade_id": trade, "amount": json.Number("10.50"), "currency": "CNY", "actual_amount": json.Number("1.50007"),
			"receive_address": address, "token": "USDT", "status": 1}
		switch r.Method + " " + r.URL.Path {
		case "POST /payments/gmpay/v1/order/create-transaction":
			var payload map[string]any
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["network"] != "tron" || payload["callback_version"] != float64(2) {
				t.Error("incorrect network or version")
				w.WriteHeader(400)
				return
			}
			q["order_id"] = payload["order_id"]
			q["payment_url"] = "https://" + r.Host + "/pay/checkout-counter/" + trade
			q["expiration_time"] = expires
		case "GET /pay/checkout-counter-resp/" + trade:
			q["network"] = "tron"
			q["payment_type"] = "gmpay"
			q["expiration_time"] = expires * 1000
		default:
			t.Error("unexpected path", r.URL)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "data": q})
	}))
	defer gateway.Close()
	old := http.DefaultTransport
	http.DefaultTransport = gateway.Client().Transport
	defer func() { http.DefaultTransport = old }()
	c := payments.Channel{Merchant: "1000", Secret: secret, Live: true, Endpoint: gateway.URL, CallbackVersion: 2}
	file := filepath.Join(t.TempDir(), "payments.json")
	t.Setenv("HOPAXIS_PAYMENT_FILE", file)
	selectFixtureStore(t)
	cfg, _ := json.Marshal(payments.Config{Origin: "https://panel.invalid", Channels: map[string]payments.Channel{"usdt_tron": c, "usdt_polygon": c}})
	if e := os.WriteFile(file, cfg, 0600); e != nil {
		t.Fatal(e)
	}
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	user, buyer := paymentBuyer(t, s, guest, "gmpay@hopaxis.invalid")
	const enable = `{"enabled":["usdt_tron","usdt_polygon"],"min_cents":1,"max_cents":10000}`
	create := fmt.Sprintf(`{"provider":"usdt_tron","request_id":"usdt_checkout_1","cents":1050,"account":%q}`, user)
	buyer.call(t, "POST /pay", create, 409)
	if inline {
		admin.call(t, "POST /payments/settings", `{"enabled":["usdt_tron"],"inline":["usdt_polygon"],"min_cents":1,"max_cents":10000}`, 422)
		admin.call(t, "POST /payments/settings", `{"enabled":["usdt_tron"],"inline":["usdt_tron"],"alert_paid":true,"alert_failed":true,"min_cents":1,"max_cents":10000}`, 200)
	}
	// A legacy client can still edit the limits without resetting the opt-ins.
	admin.call(t, "POST /payments/settings", enable, 200)
	settings, err := paymentConfig(s.db)
	if err != nil || settings.AlertPaid != inline || settings.AlertFailed != inline || (settings.Inline["usdt_tron"] != "") != inline {
		t.Fatal("settings compatibility", err)
	}
	buyer.call(t, "POST /pay", strings.Replace(create, "1050", "1", 1), 422)
	raw, _ := buyer.call(t, "POST /pay", create, 200)
	var order struct{ ID string }
	if json.Unmarshal(raw, &order) != nil || order.ID == "" {
		t.Fatal("no order ID")
	}
	retry, _ := buyer.call(t, "POST /pay", create, 200)
	buyer.call(t, "POST /pay", strings.Replace(create, "tron", "polygon", 1), 409)
	if string(raw) != string(retry) || requests.Load() != 2 {
		t.Fatal("duplicate order")
	}
	verifyView := func(wantURL bool, status string) {
		t.Helper()
		b, _ := buyer.call(t, "GET /pay", "", 200)
		var list struct{ Orders []paymentOrder }
		if json.Unmarshal(b, &list) != nil || len(list.Orders) != 1 {
			t.Fatal(string(b))
		}
		o := list.Orders[0]
		if o.ID != order.ID || o.Network != "tron" || o.Status != status || o.Transaction != "" ||
			strings.Contains(string(b), secret) || strings.Contains(string(b), address) != (inline && wantURL) || strings.Contains(string(b), "alert_paid") {
			t.Fatal("order or disclosure error")
		}
		if wantURL {
			if inline && (o.URL != "" || o.Address != address || strings.Contains(string(b), gateway.URL)) ||
				!inline && o.URL != gateway.URL+"/pay/checkout-counter/"+trade || o.USDT != "1.50007" || o.Expires != expires {
				t.Fatal("missing checkout")
			}
		} else if o.URL != "" || o.USDT != "" || o.Expires != 0 {
			t.Fatal("stale checkout")
		}
	}
	verifyView(true, "pending")
	b, _ := admin.call(t, "GET /payments", "", 200)
	if strings.Contains(string(b), gateway.URL) || strings.Contains(string(b), address) || strings.Contains(string(b), secret) {
		t.Fatal("merchant secret or checkout leaked")
	}
	if inline {
		_, other := paymentBuyer(t, s, guest, "other@hopaxis.invalid")
		qr := "GET /pay/orders/" + order.ID + "/qr"
		image, resp := buyer.call(t, qr, "", 200)
		expected, err := qrcode.Encode(address, qrcode.Medium, 256)
		if err != nil || !bytes.Equal(image, expected) || resp.Header.Get("Content-Type") != "image/png" {
			t.Fatal("address QR was not exact")
		}
		other.call(t, qr, "", 404)
		raw, _ := other.call(t, "GET /pay", "", 200)
		if strings.Contains(string(raw), address) || strings.Contains(string(raw), order.ID) {
			t.Fatal("inline quote leaked")
		}
		admin.call(t, "POST /payments/settings", `{"enabled":["usdt_tron"],"inline":[],"min_cents":1,"max_cents":10000}`, 200)
		verifyView(false, "pending")
		buyer.call(t, qr, "", 404)
	}
	admin.call(t, "POST /payments/settings", `{"enabled":[],"min_cents":1,"max_cents":10000}`, 200)
	verifyView(false, "pending")

	notice := map[string]any{"pid": "1000", "order_id": order.ID, "trade_id": trade, "network": "tron", "amount": json.Number("10.5"), "actual_amount": json.Number("1.50007"),
		"receive_address": address, "token": "USDT", "status": 2, "block_transaction_id": strings.Repeat("ab", 32)}
	sign := func(f map[string]any) string {
		var parts []string
		for k, v := range f {
			parts = append(parts, fmt.Sprint(k, "=", v))
		}
		sort.Strings(parts)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(strings.Join(parts, "&")))
		body := maps.Clone(f)
		body["signature"] = hex.EncodeToString(mac.Sum(nil))
		raw, _ := json.Marshal(body)
		return string(raw)
	}
	post := func(kind, body string) int {
		res, e := guest.http.Post(guest.base+"/pay/hook/"+kind, "application/json", strings.NewReader(body))
		if e != nil {
			return 0
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode == 200 && string(raw) != "success" {
			return 0
		}
		return res.StatusCode
	}
	for k, v := range map[string]any{"amount": 11, "actual_amount": json.Number("1.50008"), "status": 5, "trade_id": "1234", "network": "polygon", "receive_address": "other", "pid": "1001", "token": "USDC"} {
		f := maps.Clone(notice)
		f[k] = v
		if post("usdt_tron", sign(f)) != 400 {
			t.Fatal("accepted signed mismatch", k)
		}
	}
	valid := sign(notice)
	if post("usdt_polygon", valid) != 400 || post("usdt_tron", strings.Replace(valid, "10.5", "10.6", 1)) != 400 {
		t.Fatal("cross-channel or unsigned modification")
	}
	verifyView(false, "pending")
	results := make(chan int, 6)
	for range 6 {
		go func() { results <- post("usdt_tron", valid) }()
	}
	for range 6 {
		if code := <-results; code != 200 {
			t.Fatal(code)
		}
	}
	verifyView(false, "paid")
	var cents int64
	if e := s.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", user).Scan(&cents); e != nil || cents != 1050 || requests.Load() != 2 {
		t.Fatal("settlement", cents, e)
	}
	notice["block_transaction_id"] = strings.Repeat("cd", 32)
	if post("usdt_tron", sign(notice)) != 400 {
		t.Fatal("different payment on settled order")
	}
	if inline {
		want := map[string]bool{
			"支付 · usdt_tron · 回调核验失败":                                     true,
			"支付 · usdt_polygon · 回调核验失败":                                  true,
			"支付 · usdt_tron · 收款已入账 · 订单尾号 " + order.ID[len(order.ID)-8:]: true,
		}
		for len(want) > 0 {
			select {
			case msg := <-alerts:
				if !want[msg] {
					t.Fatal("unexpected or duplicate alert", msg)
				}
				delete(want, msg)
			case <-time.After(time.Second):
				t.Fatal("missing alerts", want)
			}
		}
	}
	if len(alerts) != 0 {
		t.Fatal("unexpected alert")
	}
}
