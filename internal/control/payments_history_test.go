package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

type pagingOrders struct {
	Orders []paymentOrder `json:"orders"`
	Next   string         `json:"next"`
}

func appendHistory(t *testing.T, f *directSite, start, count int, created int64) {
	t.Helper()
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		for n := start; n < start+count; n++ {
			id := fmt.Sprintf("HA%028d", n)
			if _, e := tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created) VALUES(?,?,?,?,?,?,?,'creating',?)", id, f.user, identity.Random(), "alipay", "fixture", false, 101, created); e != nil {
				return e
			}
			if _, e := tx.Exec("UPDATE pay_orders SET state=?,settled=?,transaction_id=?,checkout='',qr='' WHERE id=?", "sandbox", created, identity.Random(), id); e != nil {
				return e
			}
		}
		return nil
	}))
}
func discountedOrder(t *testing.T, f *directSite) (string, string) {
	t.Helper()
	raw := inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "issue", Code: commerceCode{Kind: "discount", Amount: 1000, Remaining: 1, Expires: time.Now().Unix() + 3600}}, 200)
	coupon := accessRead[map[string]string](t, raw)["code"]
	id := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", coupon))
	if d := f.metadata(t, id); d.Price.Fee != 10 || d.Price.Cents != 90 || d.Price.Total != 100 {
		t.Fatal("incorrect combined discount and fee", d.Price)
	}
	return id, coupon
}
func historicalDirect(t *testing.T) (*directSite, string) {
	f := newCommissionSite(t)
	id, _ := discountedOrder(t, f)
	// Closing sales does not invalidate the original merchant identity.
	f.configure(t, false, paymentTariff{Recovery: true, Fee: true, Fixed: 10})
	appendHistory(t, f, 1, 104, time.Now().Unix())
	return f, id
}

func TestPaymentPageAuthorization(t *testing.T) {
	f, id := historicalDirect(t)
	fetch := func(c webClient, path string) pagingOrders {
		raw, _ := c.call(t, "GET "+path, "", 200)
		return accessRead[pagingOrders](t, raw)
	}
	p := fetch(f.admin, "/payments")
	if p.Next == "" || len(p.Orders) != 100 {
		t.Fatal("missing order cursor")
	}
	appendHistory(t, f, 105, 1, time.Now().Unix())
	q := fetch(f.admin, "/payments?before="+p.Next)
	if len(q.Orders) != 5 || q.Next != "" || q.Orders[4].ID != id || !q.Orders[4].CanQuery {
		t.Fatal("older payment unavailable after insertion")
	}
	seen := map[string]bool{}
	for _, o := range append(p.Orders, q.Orders...) {
		if seen[o.ID] {
			t.Fatal("duplicate across pages")
		}
		seen[o.ID] = true
	}
	f.alice.call(t, "GET /payments?id="+id, "", 401)
	f.alice.call(t, "GET /pay?before="+p.Next, "", 422)
	f.admin.call(t, "GET /payments?id="+id+"&before="+p.Next, "", 422)
	f.admin.call(t, "GET /payments?id="+id+"&id="+id, "", 422)
	f.admin.call(t, "GET /payments?before=unknownpayment000", "", 409)
	if rows := fetch(f.bob, "/pay?id="+id); len(rows.Orders) != 0 {
		t.Fatal("cross-account receipt")
	}
	own := fetch(f.alice, "/pay?id="+id)
	if len(own.Orders) != 1 || own.Orders[0].ID != id || own.Orders[0].Account != "" || own.Orders[0].Transaction != "" || own.Orders[0].URL != "" {
		t.Fatal("incorrect or stale owned receipt")
	}
	archive := f.archive(t, id, false)
	inventoryPost(t, f.admin, "/payments/archive/apply", archive, 200)
	if rows := fetch(f.alice, "/pay?id="+id); len(rows.Orders) != 0 {
		t.Fatal("archive bypassed")
	}
	if rows := fetch(f.admin, "/payments?id="+id); len(rows.Orders) != 1 || !rows.Orders[0].Archived || !rows.Orders[0].CanQuery {
		t.Fatal("archived order not reviewable")
	}
	t.Log("105 rows with identical times, no gaps or overlaps after insertion, correct owner scope and archived visibility")
}

func TestPaymentLateCouponReuse(t *testing.T) {
	f := newCommissionSite(t)
	id, code := discountedOrder(t, f)
	competing := checkoutRequest{Account: f.sponsor, Kind: "alipay", Plan: f.plan, Version: "0", Coupon: code, Request: identity.Random()}
	inventoryPost(t, f.bob, "/pay/preview", competing, 409)
	f.expectPlan(t, 0, 1, 1)
	archive := f.archive(t, id, false)
	inventoryPost(t, f.admin, "/payments/archive/apply", archive, 200)
	second := f.order(t, f.bob, f.quote(t, f.bob, f.sponsor, "0", code))
	f.approve(t, second, "used-discount-first", 100)
	f.finish(t)
	for range 2 {
		f.approve(t, id, "issued-late", 100)
	}
	d := f.metadata(t, id)
	if d.Delivery != "manual" || d.Archived || d.Failure == "" {
		t.Fatal("late receipt lost or silently delivered", d.Delivery)
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_code_uses")
	f.expect(t, 0, "SELECT remaining FROM commerce_codes WHERE digest=?", identity.Hash(code))
	f.expect(t, 2, "SELECT count(*) FROM pay_orders WHERE state='paid'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions WHERE account=?", f.sponsor)
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions WHERE account=?", f.user)
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	f.expectPlan(t, 1, 0, 1)
	t.Log("late signed receipt after another customer used a released coupon. Both receipts retained once, one grant and an explicit pending review")
}

func TestCommerceInquiryBrowser(t *testing.T) {
	var checked func()
	f := shopBrowser(t, func(t *testing.T) *directSite {
		f, _ := historicalDirect(t)
		calls, _, _ := f.inquiryFixture(t, "browser-late-query", false)
		checked = func() {
			if calls.Load() != 1 {
				t.Fatal("provider verification count", calls.Load())
			}
		}
		return f
	}, "inquiry.py")
	checked()
	f.finish(t)
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='paid'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_code_uses")
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
}

// Check the registered administrative routes over TLS for every non-admin
// principal. A support tab is verified with the real issuing admin cookie
// present; losing the support scope must not fall through to that cookie.
func TestPaymentPrivilegedCommerceRoutes(t *testing.T) {
	f := newDirectSite(t, true)
	guest := f.admin
	guest.cookie = nil
	f.admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	restricted := []webClient{loginStaff(t, guest, staffCredentials)}
	for _, scope := range []string{"read", "write"} {
		item, _ := f.admin.call(t, "POST /keys", accessJSON(map[string]string{"name": "billing-scope-" + scope, "scope": scope}), 200)
		api := guest
		api.token = accessRead[struct{ Token string }](t, item).Token
		if api.token == "" {
			t.Fatal("missing restricted API key")
		}
		restricted = append(restricted, api)
	}
	existing, err := accessPolicy(f.db)
	settlementCheck(t, err)
	existing.Support = true
	policy := accessRead[accountPolicy](t, inventoryPost(t, f.admin, "/commerce/access", map[string]any{"policy": existing}, 200))
	entry := accessRead[struct{ Entry string }](t, inventoryPost(t, f.admin, "/commerce/support", map[string]any{
		"account": f.user, "reason": "Check billing visibility", "revision": policy.Revision,
	}, 200))
	payload, res := f.admin.call(t, "POST /portal/support/enter", accessJSON(map[string]string{"entry": entry.Entry}), 200)
	tab := accessRead[struct{ Tab string }](t, payload).Tab
	if len(res.Cookies()) != 1 || tab == "" {
		t.Fatal("missing independent support credential")
	}
	scope := func(r *http.Request) { r.AddCookie(res.Cookies()[0]); r.Header.Set(supportHeader, tab) }
	f.admin.call(t, "GET /portal/state", "", 200, scope)
	operations := []string{
		"GET /commerce/access", "POST /commerce/access", "POST /commerce/access/mail-test", "POST /commerce/support",
		"GET /payments", "POST /payments/settings", "POST /payments/orders/internal-id-test/check", "POST /payments/orders/internal-id-test/retry",
		"POST /payments/archive/preview", "POST /payments/archive/apply",
		"POST /payments/merchants/alipay", "POST /payments/merchants/alipay/test",
		"GET /commerce/codes", "POST /commerce/codes/issue", "POST /commerce/codes/revoke",
		"POST /commerce/plans/fixture/preview", "POST /commerce/plans/fixture/apply", "GET /commerce/plans/fixture/batches",
		"POST /commerce/plans/fixture/batches/1/preview", "POST /commerce/plans/fixture/batches/1/apply",
		"GET /commerce/descriptions", "POST /commerce/descriptions", "POST /commerce/descriptions/preview",
		"GET /commerce/renewals", "POST /commerce/renewals", "GET /commerce/commissions", "POST /commerce/commissions",
		"POST /commerce/statements/preview", "POST /commerce/statements/export", "GET /commerce/tickets", "POST /commerce/tickets",
	}
	for _, operation := range operations {
		body := ""
		if strings.HasPrefix(operation, "POST ") {
			body = "{}"
		}
		for _, client := range []webClient{guest, f.alice, f.bob} {
			client.call(t, operation, body, 401)
		}
		for _, client := range restricted {
			client.call(t, operation, body, 403)
		}
		f.admin.call(t, operation, body, 403, scope)
	}
	// Also target the user portal with the customer's own Cookie
	// present, as when multiple portal tabs share the same browser.
	withCustomer := func(r *http.Request) { scope(r); r.AddCookie(f.alice.cookie) }
	for _, operation := range []string{
		"GET /pay", "POST /pay", "POST /pay/preview", "POST /pay/orders/internal-id-test/cancel",
		"POST /pay/orders/internal-id-test/check", "GET /pay/orders/internal-id-test/qr",
		"GET /portal/commissions", "POST /portal/commissions", "POST /portal/action", "POST /portal/security/verify",
		"POST /portal/codes/preview", "POST /portal/renewals", "POST /portal/statements/preview",
		"POST /portal/statements/export", "POST /portal/tickets",
	} {
		body := ""
		if strings.HasPrefix(operation, "POST ") {
			body = accessJSON(map[string]string{"account": f.user})
		}
		f.admin.call(t, operation, body, 403, withCustomer)
	}
	f.admin.call(t, "POST /portal/support/leave", "{}", 200, scope)
	f.admin.call(t, "GET /payments", "", 401, scope)
	f.admin.call(t, "GET /payments", "", 200)
	f.alice.call(t, "GET /portal/state", "", 200)
	t.Logf("%d admin routes denied for guest, two customers, restricted staff, read and write keys and active support. No mixed-Cookie fallback.", len(operations))
}
