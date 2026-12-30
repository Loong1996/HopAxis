package control

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func (f *directSite) archive(t *testing.T, id string, restore bool) archiveApplyRequest {
	t.Helper()
	req := archiveRequest{IDs: []string{id}, Restore: restore}
	raw := inventoryPost(t, f.admin, "/payments/archive/preview", req, 200)
	view := accessRead[struct {
		Token string
		Items []archiveItem
	}](t, raw)
	if len(view.Items) != 1 || view.Items[0].ID != id || view.Token == "" {
		t.Fatal("missing preview")
	}
	return archiveApplyRequest{archiveRequest: req, Confirm: true, Token: view.Token}
}
func TestPaymentArchiveLateAndRecovery(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "sold", 1)
	in := f.quote(t, f.alice, f.user, "0", "")
	id := f.order(t, f.alice, in)
	d := f.metadata(t, id)
	cancel := map[string]any{"account": f.user, "revision": d.Revision, "confirm": true}
	inventoryPost(t, f.bob, "/pay/orders/"+id+"/cancel", cancel, 401)
	archive := f.archive(t, id, false)
	inventoryPost(t, f.alice, "/payments/archive/apply", archive, 401)
	inventoryPost(t, f.admin, "/payments/archive/apply", archive, 200)
	inventoryPost(t, f.admin, "/payments/archive/apply", archive, 200)
	f.expectPlan(t, 0, 0, 1)
	raw, _ := f.alice.call(t, "GET /pay", "", 200)
	if bytes.Contains(raw, []byte(id)) {
		t.Fatal("archived order remained visible")
	}
	f.approve(t, id, "late", 100)
	f.finish(t)
	d = f.metadata(t, id)
	if d.Archived || d.Delivery != "completed" || d.Business.Attempt != 2 {
		t.Fatalf("late settlement failed: %s %d", d.Delivery, d.Business.Attempt)
	}
	f.expectPlan(t, 1, 0, 0)
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='paid'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='online' AND state='completed'")
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	inventoryPost(t, f.admin, "/payments/archive/preview", archive.archiveRequest, 409)
	f.approve(t, id, "late", 100)
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
	f.expectPlan(t, 1, 0, 0)
}

func TestPaymentArchiveRacingCallback(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 1)
	id := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", ""))
	archive := f.archive(t, id, false)
	body := accessJSON(archive)
	req, e := http.NewRequest("POST", f.admin.base+"/payments/archive/apply", strings.NewReader(body))
	settlementCheck(t, e)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(f.admin.cookie)
	result := make(chan int, 1)
	go func() {
		res, e := f.admin.http.Do(req)
		if e != nil {
			result <- 0
			return
		}
		defer res.Body.Close()
		result <- res.StatusCode
	}()
	f.approve(t, id, "racing", 100)
	if status := <-result; status != 200 && status != 409 {
		t.Fatal(status)
	}
	f.finish(t)
	if d := f.metadata(t, id); d.Archived || d.Delivery != "completed" {
		t.Fatal("lost receipt")
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE state='completed'")
	f.expectPlan(t, 1, 0, 0)
}

func TestPaymentExpiryAndCompensation(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "sold", 1)
	id := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", ""))
	settlementCheck(t, f.expirePayments(time.Now().Unix()+1801))
	f.expectPlan(t, 0, 0, 1)
	inventoryPost(t, f.bob, "/portal/action", inventoryPurchase(f.sponsor, f.plan, "0"), 200)
	f.finish(t)
	f.approve(t, id, "after-stock-release", 100)
	d := f.metadata(t, id)
	if d.Delivery != "manual" || d.Failure == "" {
		t.Fatal("late payment silently lost")
	}
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='paid'")
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions WHERE account=?", f.user)
	f.expectPlan(t, 1, 0, 0)
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "restock", ID: f.plan, Amount: 1, ExpectedStock: new(1), Key: identity.Random()}, 200)
	confirmation := map[string]any{"revision": d.Revision, "key": identity.Random(), "reason": "approved late payment reconciliation", "confirm": true}
	for range 2 {
		inventoryPost(t, f.admin, "/payments/orders/"+id+"/retry", confirmation, 200)
	}
	f.finish(t)
	if f.metadata(t, id).Delivery != "completed" {
		t.Fatal("compensation failed")
	}
	f.expectPlan(t, 2, 0, 0)
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions WHERE account=?", f.user)
}
func TestPaymentNoInventedRefund(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "sold", 1)
	id := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", ""))
	f.approve(t, id, "deploy-failure", 100)
	f.expire(t, "ix")
	f.ack(t, "ix")
	settlementCheck(t, f.commerceReconcile())
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='paid'")
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions")
	if f.metadata(t, id).Delivery != "manual" {
		t.Fatal("missing manual review")
	}
	f.expectPlan(t, 0, 0, 1)
	f.approve(t, id, "deploy-failure", 100)
	if f.metadata(t, id).Delivery != "manual" {
		t.Fatal("replay re-issued entitlement")
	}
}
func TestPaymentSandboxAndCancellation(t *testing.T) {
	f := newDirectSite(t, false)
	f.offer(t, "sold", 1)
	id := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", ""))
	d := f.metadata(t, id)
	cancel := map[string]any{"account": f.user, "revision": d.Revision, "confirm": true}
	inventoryPost(t, f.alice, "/pay/orders/"+id+"/cancel", cancel, 200)
	inventoryPost(t, f.alice, "/pay/orders/"+id+"/cancel", cancel, 200)
	f.expectPlan(t, 0, 0, 1)
	f.approve(t, id, "test-only", 100)
	f.expectPlan(t, 0, 0, 1)
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions")
	for _, restore := range []bool{false, true} {
		inventoryPost(t, f.admin, "/payments/archive/apply", f.archive(t, id, restore), 200)
		if f.metadata(t, id).Archived == restore {
			t.Fatal("archive state")
		}
	}
}

type localAliTransport func(*http.Request) (*http.Response, error)

func (f localAliTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func (f *directSite) inquiryFixture(t *testing.T, trade string, stall bool) (*atomic.Int32, chan struct{}, chan struct{}) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := new(atomic.Int32)
	started, release := make(chan struct{}, 1), make(chan struct{})
	// No delegation to a real HTTP transport, even for an unexpected URL.
	http.DefaultTransport = localAliTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.String() != "https://openapi.alipay.com/gateway.do" || r.ParseForm() != nil || r.FormValue("method") != "alipay.trade.query" {
			return nil, fmt.Errorf("unauthorized network request")
		}
		var params map[string]string
		if err := json.Unmarshal([]byte(r.FormValue("biz_content")), &params); err != nil {
			return nil, err
		}
		if stall {
			started <- struct{}{}
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-release:
			}
		}
		payload, _ := json.Marshal(map[string]string{"out_trade_no": params["out_trade_no"], "seller_id": f.gateway.Merchant, "total_amount": "1.00", "trade_no": trade, "trade_status": "TRADE_SUCCESS", "code": "10000"})
		sum := sha256.Sum256(payload)
		sig, e := rsa.SignPKCS1v15(rand.Reader, f.signer, crypto.SHA256, sum[:])
		if e != nil {
			return nil, e
		}
		jsonBody, _ := json.Marshal(map[string]any{"alipay_trade_query_response": json.RawMessage(payload), "sign": base64.StdEncoding.EncodeToString(sig)})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(jsonBody))}, nil
	})
	return calls, started, release
}

func TestPaymentInquiryOrdering(t *testing.T) {
	for _, mode := range []string{"callback", "query", "together", "automatic", "outside", "merchant"} {
		t.Run(mode, func(t *testing.T) {
			f := newDirectSite(t, true)
			f.offer(t, "active", 1)
			f.configure(t, true, paymentTariff{Recovery: true})
			id := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", ""))
			f.configure(t, false, paymentTariff{Recovery: true})
			calls, started, release := f.inquiryFixture(t, "inquiry-transaction", mode == "together")
			path := "/payments/orders/" + id + "/check"
			switch mode {
			case "outside":
				_, e := f.db.Exec("UPDATE pay_orders SET created=? WHERE id=?", time.Now().Add(-paymentRecoveryWindow).Unix(), id)
				settlementCheck(t, e)
				inventoryPost(t, f.admin, path, struct{}{}, 409)
				if calls.Load() != 0 {
					t.Fatal("outside recovery window")
				}
				f.approve(t, id, "inquiry-transaction", 100)
				if f.metadata(t, id).Delivery != "manual" {
					t.Fatal("unreviewed late recovery")
				}
				return
			case "merchant":
				copy := f.gateway
				copy.Merchant = "another"
				f.p.gateways["alipay"] = copy
				inventoryPost(t, f.admin, path, struct{}{}, 409)
				if calls.Load() != 0 {
					t.Fatal("sent to replacement merchant")
				}
				return
			case "callback":
				f.approve(t, id, "inquiry-transaction", 100)
				inventoryPost(t, f.admin, path, struct{}{}, 200)
				if calls.Load() != 0 {
					t.Fatal("queried paid order")
				}
			case "query":
				inventoryPost(t, f.admin, path, struct{}{}, 200)
				f.approve(t, id, "inquiry-transaction", 100)
			case "automatic":
				d := f.metadata(t, id)
				d.Next = time.Now().Unix() - 1
				settlementCheck(t, persist.Save(f.db, payDetailKey(id), d))
				_, e := f.p.checkDue(t.Context(), 0, time.Now().Unix())
				settlementCheck(t, e)
				if calls.Load() != 1 {
					t.Fatal("missed reconciliation", calls.Load())
				}
			case "together":
				done := make(chan error, 1)
				go func() { done <- f.p.inquire(t.Context(), id, true) }()
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("missing inquiry")
				}
				inventoryPost(t, f.admin, path, struct{}{}, 429)
				inventoryPost(t, f.admin, "/payments/archive/preview", archiveRequest{IDs: []string{id}}, 409)
				f.approve(t, id, "inquiry-transaction", 100)
				close(release)
				settlementCheck(t, <-done)
			}
			f.finish(t)
			f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE state='completed'")
			f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='paid'")
			f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
		})
	}
}

func TestPaymentExactCurrenciesAndReceipts(t *testing.T) {
	examples := []struct {
		kind, currency, rate string
		amount, minor        int64
		scale                int
	}{
		{"paypal", "USD", "7.20000000", 765, 106, 2},
		{"paypal", "JPY", "0.05", 125, 25, 0},
		{"paypal", "TWD", "0.2", 50, 3, 0},
		{"stripe", "TWD", "0.2", 50, 250, 2},
		{"stripe", "EUR", "8", 4, 1, 2},
	}
	for _, tc := range examples {
		q, e := (paymentTariff{Rate: tc.rate, Currency: tc.currency}).quote(tc.kind, "", tc.amount)
		if e != nil || q.Minor != tc.minor || q.Precision != tc.scale {
			t.Fatal(tc, q, e)
		}
	}
	for _, rate := range []string{"-1", "0", "1.000000001", "1e3", "NaN", "+1"} {
		if _, e := (paymentTariff{Rate: rate, Currency: "USD"}).quote("paypal", "", 120); e == nil {
			t.Fatal("accepted invalid rate", rate)
		}
	}
	f := newDirectSite(t, true)
	// Use stored provider snapshots with the production receipt verifier.
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		for i, tc := range examples {
			price, _ := (paymentTariff{Rate: tc.rate, Currency: tc.currency}).quote(tc.kind, "", tc.amount)
			gateway := payments.Gateway{Kind: tc.kind, Channel: payments.Channel{Merchant: "test", Live: true}}
			id := payments.NewID()
			_, e := tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created,reference,transaction_id,settled) VALUES(?,?,?,?,?,1,?,'paid',10,?,?,11)", id, f.user, identity.Random(), tc.kind, gateway.Identity(), tc.amount, "ref", fmt.Sprint(i))
			if e != nil {
				return e
			}
			d := paymentDetail{Price: price, Merchant: gateway.Identity()}
			if e = savePaymentDetail(tx, id, &d); e != nil {
				return e
			}
		}
		totals, e := commerceReceiptAmounts(tx, 11, 12)
		if e == nil && (totals["TWD"] != "5.50" || totals["JPY"] != "25" || totals["USD"] != "1.06" || totals["EUR"] != "0.01") {
			t.Fatal(totals)
		}
		return e
	}))
}
