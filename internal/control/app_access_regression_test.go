package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/payments"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func lightTestOptions(t *testing.T) Options {
	t.Helper()
	for _, key := range []string{"HOPAXIS_DB_DRIVER", "HOPAXIS_DB_DSN_FILE", "HOPAXIS_PAYMENT_FILE", "HOPAXIS_FEDERATION_FILE", "HOPAXIS_PLUGIN_CATALOGS", "HOPAXIS_PLUGIN_CATALOG_URL"} {
		if strings.HasPrefix(key, "HOPAXIS_DB_") && "Test"+os.Getenv("HOPAXIS_RUNTIME_TEST") == t.Name() {
			continue
		}
		t.Setenv(key, "")
	}
	return Options{Version: "dev", DataDir: t.TempDir(), Password: "testing-credential-2026", Profile: "light"}
}

func appTestConsole(t *testing.T, opts Options) (*Server, webClient, webClient) {
	t.Helper()
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	guest := testConsole(t, s)
	return s, guest, guest.login(t)
}

func appTestChange(t *testing.T, admin webClient, action, id string) {
	t.Helper()
	raw, _ := admin.call(t, "GET /apps", "", 200)
	var cfg appConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	admin.call(t, "POST /apps", fmt.Sprintf(`{"action":%q,"id":%q,"revision":%d}`, action, id, cfg.Revision), 200)
}

func TestAppAccessLightScopeAndPlugins(t *testing.T) {
	_, guest, admin := appTestConsole(t, lightTestOptions(t))
	for _, path := range []string{"/portal", "/pay", "/status"} {
		resp, err := guest.http.Get(strings.TrimSuffix(guest.base, "/api/v2") + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("%s returned %d", path, resp.StatusCode)
		}
	}
	for _, path := range []string{"/themes", "/dns", "/sources", "/statusboard", "/assistant/config", "/selfservice", "/metered", "/account-limits",
		"/commerce/renewals", "/commerce/history?type=orders", "/portal/history?type=ledger", "/commerce/overview", "/portal/notices", "/portal/telegram", "/portal/discord", "/bulletins"} {
		admin.call(t, "GET "+path, "", 404)
	}
	for _, path := range []string{"/commerce/accounts", "/portal/register", "/portal/action", "/observe/schedule", "/notifications/test", "/pay"} {
		admin.call(t, "POST "+path, "{}", 404)
	}
	guest.call(t, "POST /portal/logout", "{}", 200)
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	observer := loginStaff(t, guest, staffCredentials)
	observer.call(t, "GET /observe/tests", "", 404)
	denied := func(client webClient) {
		t.Helper()
		client.call(t, "GET /apps", "", 403)
		client.call(t, "POST /apps", `{"action":"full","revision":1}`, 403)
		client.call(t, "POST /plugins/manage", "{}", 403)
	}
	denied(observer)
	for _, scope := range []string{"read", "write"} {
		raw, _ := admin.call(t, "POST /keys", fmt.Sprintf(`{"name":"%s-key","scope":%q}`, scope, scope), 200)
		var key struct{ Token string }
		if json.Unmarshal(raw, &key) != nil || key.Token == "" {
			t.Fatal("missing API token")
		}
		client := admin // An explicit API token wins over an admin session cookie.
		client.token = key.Token
		denied(client)
	}
	plugin := func(op string, want int) {
		t.Helper()
		admin.call(t, "POST /plugins/manage", fmt.Sprintf(`{"id":"bbr","sha256":%q,"operation":%q}`, plugins.Builtin().SHA256, op), want)
	}
	plugin("install", 200)
	plugin("disable", 200)
	appTestChange(t, admin, "full", "")
	observer.call(t, "GET /observe/tests", "", 200)
	observer.call(t, "POST /observe/tests", "{}", 403)
	plugin("disable", 409)
	plugin("enable", 200)
	appTestChange(t, admin, "light", "")
	observer.call(t, "GET /observe/tests", "", 404)
	plugin("disable", 200)
	plugin("uninstall", 200)
}

// An authenticated database predating the registry has no application key.
// Startup flags apply only to a new database, even when old accounts exist.
func TestAppAccessLegacyUpgrade(t *testing.T) {
	opts := lightTestOptions(t)
	var account string
	t.Run("before upgrade", func(t *testing.T) {
		opts.Profile = "full"
		s, guest, admin := appTestConsole(t, opts)
		account, _ = paymentBuyer(t, s, guest, "legacy@example.test")
		admin.call(t, "POST /notifications", `{"threshold":78,"enabled":false,"destination":{"kind":"webhook","secret":"https://example.invalid/test-secret"}}`, 200)
		if err := s.recordNotice("webhook", "old-event", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("DELETE FROM kv WHERE k=?", appKey); err != nil {
			t.Fatal(err)
		}
	})
	opts.Profile, opts.Password = "light", ""
	_, _, admin := appTestConsole(t, opts)
	raw, _ := admin.call(t, "GET /commerce/state", "", 200)
	if account == "" || !bytes.Contains(raw, []byte(account)) {
		t.Fatal("legacy account missing")
	}
	admin.call(t, "GET /commerce/overview", "", 200)
	appTestChange(t, admin, "disable", "notifications")
	appTestChange(t, admin, "remove", "notifications")
	admin.call(t, "GET /notifications", "", 404)
	admin.call(t, "POST /notifications", `{"threshold":56}`, 404)
	admin.call(t, "GET /commerce/history?type=orders", "", 200)
	appTestChange(t, admin, "enable", "notifications")
	raw, _ = admin.call(t, "GET /notifications", "", 200)
	var view struct {
		Config     noticeSettings
		Configured bool
		Events     []noticeEvent
	}
	if json.Unmarshal(raw, &view) != nil || !view.Configured || view.Config.Threshold != 78 || bytes.Contains(raw, []byte("test-secret")) || len(view.Events) != 1 || view.Events[0].Message != "old-event" {
		t.Fatal("notification history or redaction changed across reinstall")
	}
}

func TestAppAccessCommerceAndLegacyTickets(t *testing.T) {
	s, guest, admin := appTestConsole(t, lightTestOptions(t))
	submit(t, s, spec.Catalog{
		Nodes:        []spec.Node{{ID: "ix", Address: "10.1.0.2", Pool: "20001-20003"}},
		Destinations: []spec.Destination{{ID: "dest", Name: "Private", Target: "private.example:443"}},
		Templates:    []spec.Template{{ID: "tpl", Name: "Internal", Driver: "native", Protocol: "tcp", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "ix"}}}},
	}, 0)
	appTestChange(t, admin, "enable", "commerce")
	account, buyer := paymentBuyer(t, s, guest, "ticket@example.test")
	admin.call(t, "POST /commerce/action", `{"action":"offer","revision":1,"plan":{"name":"Monthly","template":"tpl","destination":"dest","days":30,"price":100,"public":true}}`, 200)
	admin.call(t, "GET /commerce/overview", "", 404)
	admin.call(t, "GET /notifications", "", 404)
	buyer.call(t, "GET /portal/notices?account="+account, "", 200)
	buyer.call(t, "GET /portal/history?type=orders&account="+account, "", 200)
	buyer.call(t, "GET /apps", "", 401)
	buyer.call(t, "POST /apps", `{"action":"full","revision":2}`, 401)
	const open = `{"action":"settings","settings":{"tickets":true}}`
	admin.call(t, "POST /commerce/action", open, 409)
	appTestChange(t, admin, "enable", "tickets")
	admin.call(t, "POST /commerce/action", open, 200)
	const create = `{"action":"create","subject":"legacy-ticket","text":"initial message"}`
	raw, _ := buyer.call(t, "POST /portal/action", create, 200)
	var ticket struct{ ID string }
	if json.Unmarshal(raw, &ticket) != nil || ticket.ID == "" {
		t.Fatal("missing ticket")
	}
	buyer.call(t, "POST /portal/notices", fmt.Sprintf(`{"action":"settings","account":%q,"version":"0","settings":{"enabled":true,"days":7,"percent":80}}`, account), 200)
	reply := fmt.Sprintf(`{"action":"reply","id":%q,"text":"follow-up"}`, ticket.ID)
	admin.call(t, "POST /commerce/action", reply, 200)
	appTestChange(t, admin, "disable", "tickets")
	appTestChange(t, admin, "remove", "tickets")
	admin.call(t, "GET /commerce/tickets", "", 404)
	buyer.call(t, "POST /portal/tickets", create, 404)
	buyer.call(t, "GET /portal/ticket?id="+ticket.ID, "", 409)
	admin.call(t, "GET /commerce/ticket?id="+ticket.ID, "", 409)
	buyer.call(t, "POST /portal/action", create, 409)
	buyer.call(t, "POST /portal/action", fmt.Sprintf(`{"action":"close","id":%q}`, ticket.ID), 409)
	admin.call(t, "POST /commerce/action", reply, 409)
	raw, _ = buyer.call(t, "GET /portal/state", "", 200)
	var view struct {
		Apps        map[string]bool
		Settings    commerceSettings
		TicketTools bool `json:"ticket_tools"`
		Tickets     json.RawMessage
		Plans       []struct{ Body commercePlan }
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if enabled, ok := view.Apps["tickets"]; !ok || enabled || view.Settings.Tickets || view.TicketTools || view.Tickets != nil {
		t.Fatal("disabled tickets still advertised by portal")
	}
	if len(view.Plans) != 1 || view.Plans[0].Body.Name != "Monthly" || view.Plans[0].Body.Destination != "" || view.Plans[0].Body.Template != "" {
		t.Fatal("unexpected customer plan projection")
	}
	checkNotices := func(want int) {
		t.Helper()
		raw, _ := buyer.call(t, "GET /portal/notices?account="+account, "", 200)
		var inbox customerInbox
		if json.Unmarshal(raw, &inbox) != nil || len(inbox.Items) != want || want > 0 && inbox.Items[0].Kind != "ticket" {
			t.Fatalf("expected %d notifications for visible tickets, got %+v", want, inbox.Items)
		}
	}
	checkNotices(0)
	appTestChange(t, admin, "enable", "tickets")
	buyer.call(t, "GET /portal/state", "", 200)
	checkNotices(1)
	raw, _ = buyer.call(t, "GET /portal/ticket?id="+ticket.ID, "", 200)
	if !bytes.Contains(raw, []byte("initial message")) || !bytes.Contains(raw, []byte("follow-up")) {
		t.Fatal("ticket thread did not survive reinstall")
	}
	buyer.call(t, "POST /portal/action", fmt.Sprintf(`{"action":"close","id":%q}`, ticket.ID), 200)
}

func TestAppAccessPendingPaymentAfterRemoval(t *testing.T) {
	opts := lightTestOptions(t)
	provider := new(paypalFixture)
	old := http.DefaultTransport
	http.DefaultTransport = provider
	t.Cleanup(func() { http.DefaultTransport = old })
	file := filepath.Join(opts.DataDir, "payments.json")
	t.Setenv("HOPAXIS_PAYMENT_FILE", file)
	cfg, err := json.Marshal(payments.Config{Origin: "https://panel.invalid", Channels: map[string]payments.Channel{
		"paypal": {Merchant: "merchant1", App: "testApp", Secret: "mock-only", Webhook: "webhook1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, cfg, 0600); err != nil {
		t.Fatal(err)
	}
	s, guest, admin := appTestConsole(t, opts)
	appTestChange(t, admin, "enable", "payments")
	account, buyer := paymentBuyer(t, s, guest, "buyer@example.test")
	_, other := paymentBuyer(t, s, guest, "other@example.test")
	admin.call(t, "POST /payments/settings", `{"enabled":["paypal"],"min_cents":100,"max_cents":10000}`, 200)
	cmd := fmt.Sprintf(`{"provider":"paypal","request_id":"uninstall_test_1","cents":505,"account":%q}`, account)
	raw, _ := buyer.call(t, "POST /pay", cmd, 200)
	var order struct{ ID string }
	if json.Unmarshal(raw, &order) != nil || order.ID == "" {
		t.Fatal("missing pending order")
	}
	appTestChange(t, admin, "disable", "payments")
	appTestChange(t, admin, "remove", "payments")
	buyer.call(t, "GET /pay", "", 404)
	buyer.call(t, "POST /pay", strings.Replace(cmd, "test_1", "test_2", 1), 404)
	confirm := "POST /pay/orders/" + order.ID + "/confirm"
	guest.call(t, confirm, "{}", 401)
	other.call(t, confirm, "{}", 404)
	if provider.captures.Load() != 0 {
		t.Fatal("unauthorized capture")
	}
	for range 2 {
		buyer.call(t, confirm, "{}", 200)
	}
	appTestChange(t, admin, "enable", "payments")
	raw, _ = buyer.call(t, "GET /pay", "", 200)
	var view struct{ Orders []paymentOrder }
	if json.Unmarshal(raw, &view) != nil || len(view.Orders) != 1 || view.Orders[0].ID != order.ID || view.Orders[0].Status != "sandbox" || provider.captures.Load() != 1 {
		t.Fatal("pending order must be confirmed exactly once after payment app removal")
	}
}
