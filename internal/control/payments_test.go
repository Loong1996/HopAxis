package control

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/payments"
)

func paymentBuyer(t *testing.T, s *Server, guest webClient, email string) (string, webClient) {
	t.Helper()
	var user string
	if e := s.db.Update(func(tx *sql.Tx) error {
		var err error
		user, err = commerceCreate(tx, email, []byte("test-only"), "")
		return err
	}); e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	if e := s.commerceSession(w, user); e != nil {
		t.Fatal(e)
	}
	buyer := guest
	buyer.cookie = w.Result().Cookies()[0]
	return user, buyer
}

// All keys are ephemeral. Signing an Alipay notification locally exercises
// real verification, authentication, order reconciliation and SQL settlement
// without contacting a merchant gateway or sending funds.
func TestPaymentsOrderToLedger(t *testing.T) {
	merchant, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	platform, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	public, e := x509.MarshalPKIXPublicKey(platform.Public())
	if e != nil {
		t.Fatal(e)
	}
	g := payments.Channel{
		Merchant: "208800001", App: "20260001", Live: true,
		Private: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(merchant)})),
		Public:  string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public})),
	}
	file := filepath.Join(t.TempDir(), "payment-test.json")
	t.Setenv("HOPAXIS_PAYMENT_FILE", file)
	writeConfig := func() {
		t.Helper()
		b, _ := json.Marshal(payments.Config{Origin: "https://panel.invalid", Channels: map[string]payments.Channel{"alipay": g}})
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig()
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	uid, buyer := paymentBuyer(t, s, guest, "buyer@hopaxis.invalid")
	_, other := paymentBuyer(t, s, guest, "stranger@hopaxis.invalid")
	guest.call(t, "GET /pay", "", 401)
	admin.call(t, "GET /pay", "", 401)
	buyer.call(t, "GET /payments", "", 401)
	admin.call(t, "POST /payments/settings", `{"enabled":["alipay"],"min_cents":0,"max_cents":10000}`, 422)
	checkout := func(n int, cents int, want int) string {
		t.Helper()
		raw, _ := buyer.call(t, "POST /pay", fmt.Sprintf(`{"provider":"alipay","request_id":"purchase_request_%d","cents":%d,"account":%q}`, n, cents, uid), want)
		var result struct{ ID string }
		if json.Unmarshal(raw, &result) != nil || (want == 200 && result.ID == "") {
			t.Fatal("no payment ID")
		}
		return result.ID
	}
	enable := func() {
		t.Helper()
		admin.call(t, "POST /payments/settings", `{"enabled":["alipay"],"min_cents":100,"max_cents":10000}`, 200)
	}
	checkout(1, 505, 409)
	enable()
	checkout(1, 99, 422)
	id := checkout(1, 505, 200)
	if checkout(1, 505, 200) != id {
		t.Fatal("order not idempotent")
	}
	checkout(1, 506, 409)
	body, _ := other.call(t, "GET /pay", "", 200)
	if strings.Contains(string(body), id) {
		t.Fatal("order visible to another user")
	}
	// Even the owner cannot use PayPal confirmation on an Alipay order.
	buyer.call(t, "POST /pay/orders/"+id+"/confirm", "{}", 404)
	body, _ = admin.call(t, "GET /payments", "", 200)
	if !strings.Contains(string(body), id) || strings.Contains(string(body), "PRIVATE KEY") || strings.Contains(string(body), "gateway.do") {
		t.Fatal("order management redaction")
	}
	expectBalance := func(cents, ledger int64) {
		t.Helper()
		var balance, n int64
		if e := s.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", uid).Scan(&balance); e != nil {
			t.Fatal(e)
		}
		if e := s.db.QueryRow("SELECT count(*) FROM commerce_ledger WHERE account=? AND kind='payment'", uid).Scan(&n); e != nil {
			t.Fatal(e)
		}
		if balance != cents || n != ledger {
			t.Fatalf("unexpected balance %d or entries %d", balance, n)
		}
	}
	expectBalance(0, 0)
	event := func(order, trade, total string) string {
		t.Helper()
		q := url.Values{"app_id": {g.App}, "seller_id": {g.Merchant}, "out_trade_no": {order}, "trade_no": {trade}, "trade_status": {"TRADE_SUCCESS"}, "total_amount": {total}, "notify_type": {"trade_status_sync"}}
		var pieces []string
		for k, v := range q {
			pieces = append(pieces, k+"="+v[0])
		}
		sort.Strings(pieces)
		digest := sha256.Sum256([]byte(strings.Join(pieces, "&")))
		signed, e := rsa.SignPKCS1v15(rand.Reader, platform, crypto.SHA256, digest[:])
		if e != nil {
			t.Fatal(e)
		}
		q.Set("sign_type", "RSA2")
		q.Set("sign", base64.StdEncoding.EncodeToString(signed))
		return q.Encode()
	}
	post := func(body string) int {
		response, e := guest.http.Post(guest.base+"/pay/hook/alipay", "application/x-www-form-urlencoded", strings.NewReader(body))
		if e != nil {
			return 0
		}
		defer response.Body.Close()
		b, _ := io.ReadAll(response.Body)
		if response.StatusCode == 200 && string(b) != "success" {
			return 0
		}
		return response.StatusCode
	}
	if post(event(id, "txn01", "6.00")) != 400 || post(event(id, "txn01", "5.05")+"&forged=1") != 400 {
		t.Fatal("bad amounts or signatures accepted")
	}
	expectBalance(0, 0)
	original := event(id, "txn01", "5.05")
	// In-flight authenticated callbacks still settle after disabling new orders.
	admin.call(t, "POST /payments/settings", `{"enabled":[],"min_cents":100,"max_cents":10000}`, 200)
	responses := make(chan int, 6)
	for range 6 {
		go func() { responses <- post(original) }()
	}
	for range 6 {
		if code := <-responses; code != 200 {
			t.Fatalf("duplicate webhook response %d", code)
		}
	}
	expectBalance(505, 1)
	if post(event(id, "txn02", "5.05")) != 400 {
		t.Error("same order settled twice")
	}
	enable()
	second := checkout(2, 600, 200)
	if post(event(second, "txn01", "6.00")) != 400 {
		t.Fatal("same transaction reused")
	}
	// A failed credit must roll back both the order state and transaction ID.
	if _, e = s.db.Exec(`CREATE TRIGGER deny_credit BEFORE INSERT ON commerce_ledger BEGIN SELECT RAISE(ABORT,'mock database error'); END`); e != nil {
		t.Fatal(e)
	}
	if post(event(second, "txn02", "6.00")) != 503 {
		t.Fatal("temporary DB error incorrectly acknowledged")
	}
	expectBalance(505, 1)
	if _, e = s.db.Exec("DROP TRIGGER deny_credit"); e != nil {
		t.Fatal(e)
	}
	if post(event(second, "txn02", "6.00")) != 200 {
		t.Fatal("retry failed")
	}
	expectBalance(1105, 2)
	// Even the same merchant key cannot turn a sandbox order into live credit.
	g.Live = false
	writeConfig()
	guest = testConsole(t, s)
	admin.base = guest.base
	buyer.base = guest.base
	checkout(3, 700, 409)
	enable()
	sandbox := checkout(3, 700, 200)
	if post(event(sandbox, "txn03", "7.00")) != 200 {
		t.Fatal("sandbox event rejected")
	}
	expectBalance(1105, 2)
	body, _ = buyer.call(t, "GET /pay", "", 200)
	if !strings.Contains(string(body), `"status":"sandbox"`) {
		t.Fatal("sandbox missing")
	}
}
