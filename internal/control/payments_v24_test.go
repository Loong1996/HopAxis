package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestPaymentVaultLocalOnly(t *testing.T) {
	f := newDirectSite(t, true)
	cfg, e := paymentConfig(f.db)
	settlementCheck(t, e)
	path := "/payments/merchants/usdt_solana"
	channel := payments.Channel{Merchant: "unit-merchant42", Endpoint: "https://cashier.invalid", Secret: "secret-merchant-synthetic-fixture", Live: true, CallbackVersion: 2}
	update := map[string]any{"revision": cfg.Revision, "confirm": true, "origin": "https://panel.test", "channel": channel}
	inventoryPost(t, f.alice, path, update, 401)
	admin := f.admin
	raw, _ := admin.call(t, "POST /keys", `{"name":"payauth","scope":"write"}`, 200)
	key := accessRead[struct{ Token string }](t, raw)
	limited := admin
	limited.token = key.Token
	inventoryPost(t, limited, path, update, 403)
	invalid := channel
	invalid.Endpoint = "https://127.0.0.1"
	update["channel"] = invalid
	inventoryPost(t, admin, path, update, 422)
	update["channel"] = channel
	// Never use a real network, even if the handler changes.
	old := panelPaymentTransport
	defer func() { panelPaymentTransport = old }()
	panelPaymentTransport = localAliTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.String() != "https://cashier.invalid/api/v1/version" || r.Header.Get("Authorization") != "" || r.Body != nil {
			return nil, fmt.Errorf("unexpected check request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"version":"1.9.8"}`))}, nil
	})
	inventoryPost(t, admin, path, update, 200)
	inventoryPost(t, admin, path, update, 409)
	cfg, e = paymentConfig(f.db)
	settlementCheck(t, e)
	if strings.Contains(accessJSON(cfg), channel.Secret) || strings.Contains(accessJSON(cfg), channel.Merchant) || !strings.HasPrefix(cfg.Vault["usdt_solana"], "enc1.") || cfg.Active["alipay"] != f.gateway.Identity() || cfg.Active["usdt_solana"] != "" {
		t.Fatal("vault or per-channel authorization broken")
	}
	if _, e = identity.OpenMaterial(f.auth.Root.Key, merchantKey("usdt_aptos"), cfg.Vault["usdt_solana"]); e == nil {
		t.Fatal("credential swap")
	}
	fresh := &paymentServer{Server: f.Server, gateways: f.p.gateways}
	fresh.restoreMerchants()
	if fresh.providers()["usdt_solana"].Secret != channel.Secret {
		t.Fatal("vault did not reload")
	}
	view, _ := admin.call(t, "GET /payments", "", 200)
	if bytes.Contains(view, []byte(channel.Secret)) || bytes.Contains(view, []byte(channel.Merchant)) || bytes.Contains(view, []byte(channel.Endpoint)) || !bytes.Contains(view, []byte(maskedMerchant(channel.Merchant))) {
		t.Fatal("unexpected merchant disclosure")
	}
	body := inventoryPost(t, admin, path+"/test", map[string]any{"revision": cfg.Revision}, 200)
	if !bytes.Contains(body, []byte("1.9.8")) {
		t.Fatal("missing gateway version")
	}
	settings := map[string]any{"enabled": []string{"usdt_solana"}, "inline": []string{"usdt_solana"}, "min_cents": 2, "max_cents": 1500}
	inventoryPost(t, admin, "/payments/settings", settings, 409)
	settings["revision"] = cfg.Revision
	inventoryPost(t, admin, "/payments/settings", settings, 200)
	buyer, _ := f.alice.call(t, "GET /pay", "", 200)
	if !bytes.Contains(buyer, []byte(`"inline":true`)) || bytes.Contains(buyer, []byte("alipay")) || bytes.Contains(buyer, []byte("merchant")) {
		t.Fatal("unexpected buyer view")
	}
	inventoryPost(t, admin, path, map[string]any{"revision": cfg.Revision + 1, "remove": true, "confirm": true}, 200)
	if _, ok := f.p.providers()["usdt_solana"]; ok {
		t.Fatal("retained removed credential")
	}
}

func TestPaymentPoliciesAndOwnerQuery(t *testing.T) {
	f := newDirectSite(t, true)
	settings := map[string]any{"min_cents": 1, "max_cents": 5000, "enabled": []string{"alipay"}, "rules": paymentRules{Pending: 1, RechargeMinutes: 2, Recharge: "预付服务"}}
	settings["routes"] = map[string]string{"wechat": "alipay"}
	inventoryPost(t, f.admin, "/payments/settings", settings, 422)
	settings["routes"] = map[string]string{"alipay": "alipay"}
	inventoryPost(t, f.admin, "/payments/settings", settings, 200)
	in := checkoutRequest{Account: f.user, Request: identity.Random(), Cents: 100, Kind: "alipay"}
	id := f.order(t, f.alice, in)
	if f.order(t, f.alice, in) != id {
		t.Fatal("idempotency at limit")
	}
	in.Request = identity.Random()
	inventoryPost(t, f.alice, "/pay", in, 409)
	view, _ := f.alice.call(t, "GET /pay?id="+id, "", 200)
	order := accessRead[pagingOrders](t, view).Orders[0]
	u, e := url.Parse(order.URL)
	settlementCheck(t, e)
	var biz map[string]string
	settlementCheck(t, json.Unmarshal([]byte(u.Query().Get("biz_content")), &biz))
	if !order.CanQuery || order.CloseAt == nil || *order.CloseAt != order.Created+120 || order.Expires != *order.CloseAt || biz["subject"] != "预付服务" || biz["timeout_express"] != "2m" {
		t.Fatal("rule snapshot did not reach checkout")
	}
	calls, _, _ := f.inquiryFixture(t, "paid-from-read-only-query", false)
	path := "/pay/orders/" + id + "/check"
	inventoryPost(t, f.bob, path, map[string]string{"account": f.sponsor}, 404)
	inventoryPost(t, f.bob, path, map[string]string{"account": f.user}, 401)
	if calls.Load() != 0 {
		t.Fatal("foreign owner queried order")
	}
	for range 2 {
		inventoryPost(t, f.alice, path, map[string]string{"account": f.user}, 200)
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate query")
	}
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='paid'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='payment' AND ref=? AND account=? AND delta=100", "payment/alipay/"+id, f.user)
}

func TestPaymentPlanDeadlines(t *testing.T) {
	f := newDirectSite(t, true)
	offer := func(minutes *int, status int) {
		cur, e := current(f.db)
		settlementCheck(t, e)
		p := commercePlan{Name: "限时测试", Price: 100, Days: 5, Public: true, Stock: 1, StockMode: "sold", Template: "tpl", Destination: "dest", PaymentMinutes: minutes}
		raw := inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "offer", Revision: &cur.Revision, Plan: p}, status)
		if status == 200 {
			f.plan = accessRead[commercePlan](t, raw).ID
		}
	}
	offer(new(-1), 422)
	offer(new(10081), 422)
	for _, minutes := range []int{1, 90, 0} {
		offer(&minutes, 200)
		in := f.quote(t, f.alice, f.user, "0", "")
		preview := accessRead[checkoutPreview](t, inventoryPost(t, f.alice, "/pay/preview", in, 200))
		if preview.Minutes != minutes {
			t.Fatal("preview", minutes)
		}
		id := f.order(t, f.alice, in)
		raw, _ := f.alice.call(t, "GET /pay?id="+id, "", 200)
		o := accessRead[pagingOrders](t, raw).Orders[0]
		if o.CloseAt == nil || o.URL == "" {
			t.Fatal("missing order")
		}
		if minutes > 0 {
			if *o.CloseAt != o.Created+int64(minutes*60) {
				t.Fatal("wrong deadline")
			}
			settlementCheck(t, f.expirePayments(*o.CloseAt-1))
			f.expectPlan(t, 0, 1, 0)
			settlementCheck(t, f.expirePayments(*o.CloseAt))
			f.expectPlan(t, 0, 0, 1)
			raw, _ = f.alice.call(t, "GET /pay?id="+id, "", 200)
			if closed := accessRead[pagingOrders](t, raw).Orders[0]; closed.Status != "expired" || closed.URL != "" {
				t.Fatal("expired checkout")
			}
		} else {
			if *o.CloseAt != 0 || o.Expires <= 0 {
				t.Fatal("zero close did not retain merchant deadline")
			}
			settlementCheck(t, f.expirePayments(o.Created+365*86400))
			f.expectPlan(t, 0, 1, 0)
			d := f.metadata(t, id)
			inventoryPost(t, f.alice, "/pay/orders/"+id+"/cancel", map[string]any{"account": f.user, "revision": d.Revision, "confirm": true}, 200)
			f.expectPlan(t, 0, 0, 1)
		}
	}
	if !(paymentDetail{}).due(110, 1910) || (paymentDetail{}).due(110, 1909) {
		t.Fatal("legacy policy")
	}
}
func TestPaymentReceiptBeforeSweeper(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "sold", 1)
	id := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", ""))
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, d, e := readPayment(tx, id)
		if e != nil {
			return e
		}
		d.CloseAt = new(time.Now().Unix() - 1)
		return savePaymentDetail(tx, id, &d)
	}))
	raw, _ := f.alice.call(t, "GET /pay?id="+id, "", 200)
	if accessRead[pagingOrders](t, raw).Orders[0].URL != "" {
		t.Fatal("expired link")
	}
	f.approve(t, id, "incoming-before-timer", 100)
	f.finish(t)
	if d := f.metadata(t, id); d.Business.Attempt != 2 || d.Delivery != "completed" {
		t.Fatal("late receipt skipped reacquisition")
	}
	f.expectPlan(t, 1, 0, 0)
}

func TestPaymentExpiryCursorNeverClose(t *testing.T) {
	f := newDirectSite(t, true)
	now := time.Now().Unix()
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		for i := range 130 {
			id := payments.NewID()
			_, e := tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created) VALUES(?,?,?,?,?,?,?,'creating',?)", id, f.user, identity.Random(), "alipay", f.gateway.Identity(), true, 100, now-2000)
			if e != nil {
				return e
			}
			if _, e = tx.Exec("UPDATE pay_orders SET state='pending',checkout=?,qr=?,reference=? WHERE id=? AND state='creating'", "", "", id, id); e != nil {
				return e
			}
			if i < 128 {
				d := paymentDetail{CloseAt: new(int64), Price: paymentPrice{Cents: 100, Minor: 100, Currency: "CNY", Precision: 2}}
				if e = savePaymentDetail(tx, id, &d); e != nil {
					return e
				}
			}
		}
		return nil
	}))
	for range 2 {
		settlementCheck(t, f.expirePayments(now))
	}
	f.expect(t, 128, "SELECT count(*) FROM pay_orders WHERE state='pending'")
	f.expect(t, 2, "SELECT count(*) FROM pay_orders WHERE state='expired'")
}

func TestPaymentPayPalStaleCapture(t *testing.T) {
	f := newDirectSite(t, true)
	mock := new(paypalFixture)
	old := panelPaymentTransport
	defer func() { panelPaymentTransport = old }()
	panelPaymentTransport = mock
	cfg, e := paymentConfig(f.db)
	settlementCheck(t, e)
	ch := payments.Channel{Merchant: "merchant1", App: "testApp", Secret: "mock-only", Webhook: "webhook1"}
	inventoryPost(t, f.admin, "/payments/merchants/paypal", map[string]any{"revision": cfg.Revision, "channel": ch, "origin": "https://panel.test", "confirm": true}, 200)
	inventoryPost(t, f.admin, "/payments/settings", map[string]any{"revision": cfg.Revision + 1, "enabled": []string{"paypal"}, "min_cents": 1, "max_cents": 9999}, 200)
	id := f.order(t, f.alice, checkoutRequest{Kind: "paypal", Cents: 505, Account: f.user, Request: identity.Random()})
	d := f.metadata(t, id)
	d.CloseAt = new(time.Now().Unix() - 5)
	settlementCheck(t, persist.Save(f.db, payDetailKey(id), d))
	before := mock.calls.Load()
	f.alice.call(t, "POST /pay/orders/"+id+"/confirm", "{}", 409)
	raw, _ := f.alice.call(t, "GET /pay?id="+id, "", 200)
	if mock.calls.Load() != before || accessRead[pagingOrders](t, raw).Orders[0].URL != "" {
		t.Fatal("expired capture reached merchant")
	}
}
