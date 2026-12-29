package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Exercise the production mux, cookies and SQLite transactions entirely in
// process. No listener, merchant configuration or outbound transport is needed.
type finalCommerceTransport struct{ http.Handler }

func (h finalCommerceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result(), nil
}

func finalCommerceSite(t *testing.T) *inventorySite {
	t.Helper()
	for _, key := range []string{"HOPAXIS_RUNTIME_TEST", "HOPAXIS_PAYMENT_FILE", "HOPAXIS_FEDERATION_FILE",
		"HOPAXIS_TELEGRAM_ADMIN_ID", tgSecretFile, "HOPAXIS_DISCORD_PUBLIC_KEY", "HOPAXIS_MARKET_SOURCES"} {
		t.Setenv(key, "")
	}
	f := newSettlementSite(t) // forces local SQLite and joins all background workers
	f.adjust(t, f.sponsor, 200)
	client := webClient{base: "https://fixture.invalid/api/v2", http: &http.Client{
		Transport: finalCommerceTransport{f.Handler()},
	}}
	portal := func(id string) webClient {
		w := httptest.NewRecorder()
		settlementCheck(t, f.commerceSession(w, id))
		c := client
		c.cookie = w.Result().Cookies()[0]
		return c
	}
	return &inventorySite{f, client.login(t), portal(f.user), portal(f.sponsor)}
}

func finalLatency(t *testing.T, label string, samples []time.Duration) {
	t.Helper()
	slices.Sort(samples)
	q := func(p int) time.Duration { return samples[(p*len(samples)-1)/100].Round(time.Microsecond) }
	t.Logf("%s n=%d p50=%s p95=%s p99=%s max=%s", label, len(samples), q(50), q(95), q(99), q(100))
}

// All workers start at one barrier. Report failures on the test goroutine only.
func finalBurst(t *testing.T, label string, n int, work func(int) error) {
	t.Helper()
	start := make(chan struct{})
	var ready, workers sync.WaitGroup
	ready.Add(n)
	times, errs := make([]time.Duration, n), make([]error, n)
	for i := range n {
		workers.Go(func() {
			ready.Done()
			<-start
			begin := time.Now()
			errs[i] = work(i)
			times[i] = time.Since(begin)
		})
	}
	ready.Wait()
	close(start)
	workers.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("%s worker %d: %v", label, i, err)
		}
	}
	finalLatency(t, label, times)
}

func finalPost(c webClient, path string, value any, want ...int) (int, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return 0, err
	}
	r, err := http.NewRequest("POST", c.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(c.cookie)
	resp, err := c.http.Do(r)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if !slices.Contains(want, resp.StatusCode) {
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, fmt.Errorf("%s got %d want %v: %s", path, resp.StatusCode, want, b)
	}
	return resp.StatusCode, nil
}

func finalWinner(t *testing.T, statuses []int) int {
	t.Helper()
	winner := -1
	for i, code := range statuses {
		if code == 200 {
			if winner >= 0 {
				t.Fatalf("multiple successful submissions %v", statuses)
			}
			winner = i
		}
	}
	if winner < 0 {
		t.Fatalf("no successful submission %v", statuses)
	}
	return winner
}

// Net totals alone could hide a transient double debit and compensation.
// Also verify every running balance, partitioned by the credited account.
func finalBalances(t *testing.T, f *inventorySite, buyer, sponsor int64) {
	t.Helper()
	for id, want := range map[string]int64{f.user: buyer, f.sponsor: sponsor} {
		f.expect(t, want, "SELECT cents FROM commerce_accounts WHERE id=?", id)
		f.expect(t, want, "SELECT COALESCE(SUM(delta),0) FROM commerce_ledger WHERE account=?", id)
	}
	f.expect(t, 0, `SELECT count(*) FROM (
		SELECT balance,SUM(delta) OVER(PARTITION BY account ORDER BY seq) AS running FROM commerce_ledger
	) WHERE running<>balance OR balance<0 OR balance>?`, commerceMaxCents)
}

// Insert the local pending state immediately before receipt reconciliation.
// Live selects the production accounting branch only. No gateway is installed.
func finalReceipt(t *testing.T, f *inventorySite, account string, cents int64, live bool) (payments.Gateway, payments.Receipt) {
	t.Helper()
	g := payments.Gateway{Kind: "paypal", Channel: payments.Channel{Merchant: "fixture", Live: live}}
	r := payments.Receipt{ID: payments.NewID(), Transaction: identity.Random(), Reference: identity.Random(), Cents: cents}
	_, err := f.db.Exec(`INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created,reference,checkout,qr)
		VALUES(?,?,?,?,?,?,?,'pending',?,?,'fixture','fixture')`,
		r.ID, account, identity.Random(), g.Kind, g.Identity(), live, cents, time.Now().Unix()-7200, r.Reference)
	settlementCheck(t, err)
	return g, r
}

func TestCommerceFinalReceipts(t *testing.T) {
	f := finalCommerceSite(t)
	p := &paymentServer{Server: f.Server}
	g, a := finalReceipt(t, f, f.user, 123, true)
	_, b := finalReceipt(t, f, f.sponsor, 123, true)
	b.Transaction = a.Transaction
	confirm := "/pay/orders/" + a.ID + "/confirm"
	f.bob.call(t, "POST "+confirm, "{}", 404)
	f.alice.call(t, "POST "+confirm, "{}", 409) // no gateway to capture a pending payment
	for _, mutate := range []func(*payments.Gateway, *payments.Receipt){
		func(g *payments.Gateway, r *payments.Receipt) { g.Live = false },
		func(g *payments.Gateway, r *payments.Receipt) { g.Merchant = "different" },
		func(g *payments.Gateway, r *payments.Receipt) { r.Cents++ },
		func(g *payments.Gateway, r *payments.Receipt) { r.Reference = b.Reference },
	} {
		ch, r := g, a
		mutate(&ch, &r)
		if !errors.Is(p.settle(ch, r), payments.ErrInvalid) {
			t.Fatal("accepted mismatched receipt")
		}
	}
	_, err := f.db.Exec(`CREATE TRIGGER defer_payment BEFORE INSERT ON commerce_ledger
		WHEN NEW.kind='payment' BEGIN SELECT RAISE(ABORT,'defer'); END`)
	settlementCheck(t, err)
	if err := p.settle(g, a); err == nil {
		t.Fatal("settlement survived ledger failure")
	}
	f.expect(t, 2, "SELECT count(*) FROM pay_orders WHERE state='pending' AND settled IS NULL AND transaction_id IS NULL AND checkout<>'' AND qr<>''")
	finalBalances(t, f, commerceMaxCents-200, 200)
	_, err = f.db.Exec("DROP TRIGGER defer_payment")
	settlementCheck(t, err)

	// The first order claiming a provider transaction wins. All exact retries
	// of that order must succeed. No retry of the other order can be credited.
	receipts := []payments.Receipt{a, b}
	wins := make([]bool, 32)
	finalBurst(t, "same transaction across two accounts", len(wins), func(i int) error {
		err := p.settle(g, receipts[i%2])
		wins[i] = err == nil
		if errors.Is(err, payments.ErrInvalid) {
			return nil
		}
		return err
	})
	for i, won := range wins {
		if won != wins[i%2] || wins[0] == wins[1] {
			t.Fatalf("inconsistent settlement decisions %v", wins)
		}
	}
	buyer, sponsor := commerceMaxCents-200, int64(200)
	loser := a
	if wins[0] {
		buyer += 123
		loser = b
	} else {
		sponsor += 123
	}
	finalBalances(t, f, buyer, sponsor)
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='paid' AND settled>0 AND checkout='' AND qr=''")
	f.expect(t, 1, "SELECT count(*) FROM events WHERE action='paid'")
	loser.Transaction = identity.Random()
	settlementCheck(t, p.settle(g, loser))
	sandbox, quote := finalReceipt(t, f, f.sponsor, 123, false)
	settlementCheck(t, p.settle(sandbox, quote))
	finalBurst(t, "confirmed order replay and account switch", 24, func(i int) error {
		client, status := f.alice, 200
		if i%2 == 1 {
			client, status = f.bob, 404
		}
		_, err := finalPost(client, confirm, struct{}{}, status)
		return err
	})
	f.expect(t, 2, "SELECT count(*) FROM commerce_ledger WHERE kind='payment' AND note='paypal'")
	f.expect(t, 2, "SELECT count(*) FROM events WHERE action='paid'")
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='sandbox'")
	finalBalances(t, f, commerceMaxCents-77, 323)
}

// Use the local PayPal protocol fixture for the pending -> sandbox path.
// The fixture checks the idempotency header of every capture attempt.
func TestCommerceFinalOwnerConfirmation(t *testing.T) {
	f := finalCommerceSite(t)
	provider := new(paypalFixture)
	old := http.DefaultTransport
	http.DefaultTransport = provider
	defer func() { http.DefaultTransport = old }()
	g := payments.Gateway{Kind: "paypal", Channel: payments.Channel{Merchant: "merchant1"}}
	p := &paymentServer{Server: f.Server, gateways: map[string]payments.Gateway{g.Kind: g}}
	mux := http.NewServeMux()
	p.routes(mux)
	alice, bob := f.alice, f.bob
	alice.http = &http.Client{Transport: finalCommerceTransport{mux}}
	bob.http = alice.http
	settlementCheck(t, persist.Save(f.db, "payment-config", paymentSettings{
		Min: 1, Max: 1000, Active: map[string]string{g.Kind: g.Identity()},
	}))
	form := map[string]any{"provider": g.Kind, "request_id": identity.Random(), "account": f.user, "cents": 505}
	finalBurst(t, "pending checkout creation", 16, func(int) error {
		_, err := finalPost(alice, "/pay", form, 200)
		return err
	})
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='pending' AND account=?", f.user)
	if provider.calls.Load() != 2 {
		t.Fatal("duplicate checkout sent to fixture")
	}
	confirm := "/pay/orders/" + provider.order.Load().(string) + "/confirm"
	finalBurst(t, "pending owner confirmations and foreign tabs", 24, func(i int) error {
		client, want := alice, 200
		if i%2 != 0 {
			client, want = bob, 404
		}
		_, err := finalPost(client, confirm, struct{}{}, want)
		return err
	})
	before := provider.calls.Load()
	_, err := finalPost(alice, confirm, struct{}{}, 200)
	settlementCheck(t, err)
	_, err = finalPost(bob, confirm, struct{}{}, 404)
	settlementCheck(t, err)
	if before != provider.calls.Load() || provider.captures.Load() == 0 {
		t.Fatal("missing capture or terminal order contacted provider")
	}
	// Recheck the terminal receipt through the full controller middleware,
	// which has no payment provider installed and must still serve its owner.
	f.alice.call(t, "POST "+confirm, "{}", 200)
	f.bob.call(t, "POST "+confirm, "{}", 404)
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='sandbox' AND transaction_id='CAPTURE1'")
	f.expect(t, 1, "SELECT count(*) FROM events WHERE action='sandbox'")
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE note='paypal'")
	finalBalances(t, f, commerceMaxCents-200, 200)
}

func TestCommerceFinalLastSeatAndRestock(t *testing.T) {
	f := finalCommerceSite(t)
	f.offer(t, "active", 1)
	users := []string{f.user, f.sponsor}
	clients := []webClient{f.alice, f.bob}
	status := make([]int, 32)
	buys := make([]commerceCommand, len(status))
	finalBurst(t, "last active seat", len(status), func(i int) error {
		buys[i] = inventoryPurchase(users[i%2], f.plan, "0")
		var err error
		status[i], err = finalPost(clients[i%2], "/portal/action", buys[i], 200, 409)
		return err
	})
	other := 1 - finalWinner(t, status)%2
	f.expectPlan(t, 0, 1, 0)
	targetFinish(t, f.settlementSite)
	f.expectPlan(t, 1, 0, 0)
	inventoryPost(t, clients[other], "/portal/action", buys[other], 409)
	adds := make([]commerceCommand, len(status))
	finalBurst(t, "competing restocks", len(status), func(i int) error {
		adds[i] = commerceCommand{Action: "restock", ID: f.plan, Amount: 1, ExpectedStock: new(1), Key: identity.Random()}
		var err error
		status[i], err = finalPost(f.admin, "/commerce/action", adds[i], 200, 409)
		return err
	})
	inventoryPost(t, f.admin, "/commerce/action", adds[finalWinner(t, status)], 200)
	f.expect(t, 1, "SELECT count(*) FROM events WHERE action='commerce_restock'")
	f.expectPlan(t, 1, 0, 1)
	inventoryPost(t, clients[other], "/portal/action", buys[other], 200)
	targetFinish(t, f.settlementSite)
	f.expectPlan(t, 2, 0, 0)
	f.expect(t, 2, "SELECT count(*) FROM commerce_orders WHERE state='completed'")
	f.expect(t, 2, "SELECT count(*) FROM commerce_ledger WHERE kind='order' AND delta=-100")
	finalBalances(t, f, commerceMaxCents-300, 110)
}

func TestCommerceFinalStockRefundAndRetry(t *testing.T) {
	f := finalCommerceSite(t)
	f.offer(t, "sold", 2)
	code := commerceCode{Kind: "discount", Amount: 2500, Remaining: 1, Expires: time.Now().Unix() + 3600}
	var issued struct{ Code string }
	settlementCheck(t, json.Unmarshal(inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "issue", Code: code}, 200), &issued))
	cmd := inventoryPurchase(f.user, f.plan, "0")
	cmd.Coupon = issued.Code
	cmd.commerceSelection = commerceSelection{PeriodDays: new(1), Quantity: new(2), UnitPrice: new(int64(100))}
	finalBurst(t, "two-period order and stale tabs", 24, func(i int) error {
		client, status := f.alice, 200
		if i%3 == 0 {
			client, status = f.bob, 401
		}
		_, err := finalPost(client, "/portal/action", cmd, status)
		return err
	})
	f.expectPlan(t, 0, 2, 0)
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE state='pending' AND charged=150")
	f.expect(t, 0, "SELECT remaining FROM commerce_codes")
	f.ack(t, "ix")
	f.expire(t, "a")
	p := &paymentServer{Server: f.Server}
	g, r := finalReceipt(t, f, f.user, 201, true)
	var conflict *fail
	if err := p.settle(g, r); !errors.As(err, &conflict) || conflict.code != 409 {
		t.Fatalf("payment used reserved refund capacity: %v", err)
	}
	f.expect(t, 1, "SELECT count(*) FROM pay_orders WHERE state='pending' AND transaction_id IS NULL")
	f.expectPlan(t, 0, 2, 0)
	finalBalances(t, f, commerceMaxCents-350, 200)
	targetFinish(t, f.settlementSite)
	// Fail after stock, coupon and refund writes. All three must roll back.
	_, err := f.db.Exec(`CREATE TRIGGER defer_refund BEFORE UPDATE ON commerce_orders
		WHEN NEW.state='failed' BEGIN SELECT RAISE(ABORT,'defer'); END`)
	settlementCheck(t, err)
	f.expectPlan(t, 0, 2, 0)
	f.expect(t, 0, "SELECT remaining FROM commerce_codes")
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	_, err = f.db.Exec("DROP TRIGGER defer_refund")
	settlementCheck(t, err)
	finalBurst(t, "refund recovery", 12, func(int) error { return f.commerceReconcile() })
	f.expectPlan(t, 0, 0, 2)
	f.expect(t, 1, "SELECT remaining FROM commerce_codes")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='refund' AND delta=150")
	f.expect(t, 0, "SELECT count(*) FROM commerce_code_uses")
	finalBalances(t, f, commerceMaxCents-200, 200)
	var failed commerceOrder
	settlementCheck(t, json.Unmarshal(inventoryPost(t, f.alice, "/portal/action", cmd, 200), &failed))
	if failed.State != "failed" {
		t.Fatal("failed order was resubmitted")
	}
	cmd.Key = identity.Random()
	inventoryPost(t, f.alice, "/portal/action", cmd, 200)
	targetFinish(t, f.settlementSite)
	settlementCheck(t, f.commerceReconcile())
	finalBurst(t, "payment after successful repurchase", 16, func(int) error { return p.settle(g, r) })
	f.expectPlan(t, 2, 0, 0)
	f.expect(t, 1, "SELECT count(*) FROM commerce_codes WHERE remaining=0")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='commission' AND delta=15")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='payment' AND delta=201")
	f.expect(t, 0, "SELECT count(*) FROM kv WHERE k LIKE 'commerce-retry/%'")
	finalBalances(t, f, commerceMaxCents-149, 215)
}

func finalMeteredSite(t *testing.T) (*inventorySite, spec.Service) {
	t.Helper()
	f := finalCommerceSite(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Templates = append(c.Templates, spec.Template{ID: "meter", Driver: "native", Protocol: "tcp", Meter: true, Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "a"}}})
	line := spec.Service{ID: "priced", Name: "Metered", TemplateID: "meter", Target: "dest.test:443", Disabled: true}
	c.Services = []spec.Service{line}
	submit(t, f.Server, c, cur.Revision)
	return f, line
}

// One target is shared by a subscription, a self-service rule and an
// independently charged line. A late report on the final ACK must compensate
// the whole restore, even for the relay that has already acknowledged it.
func TestCommerceFinalManagedRollback(t *testing.T) {
	f, line := finalMeteredSite(t)
	f.offer(t, "active", 1)
	settlementCheck(t, f.buy())
	targetFinish(t, f.settlementSite)
	settlementCheck(t, f.commerceReconcile())
	f.expectPlan(t, 1, 0, 0)
	var sub string
	settlementCheck(t, f.db.QueryRow("SELECT service FROM commerce_subscriptions WHERE account=?", f.user).Scan(&sub))
	setup := f.configure(t)
	id := f.openLine(t, grantStock(setup, f.sponsor, line.ID))
	grants, err := meteredLoad(f.db)
	settlementCheck(t, err)
	if len(grants) != 1 || grants[0].ID != id || grants[0].Entries["a"] == "" {
		t.Fatal("missing metered entry")
	}
	g := grants[0]
	cur, err := current(f.db)
	settlementCheck(t, err)
	grant := selfCommand{Action: "grant", Account: f.user, Revision: cur.Revision, Grant: &selfGrant{
		Limit: 1, First: 21000, Last: 21002, Templates: []selfOption{{"tpl", "entry"}}, Destinations: []selfOption{{"dest", "exit"}},
	}}
	inventoryPost(t, f.admin, "/selfservice", grant, 200)
	create := selfCommand{Action: "create", Account: f.user, Revision: cur.Revision, Version: 1, Name: "own", Port: 21002,
		Template: selfHandle(f.user, "t", "tpl"), Destination: selfHandle(f.user, "d", "dest")}
	statuses := make([]int, 16)
	finalBurst(t, "one self-service slot and stale tabs", len(statuses), func(i int) error {
		if i%4 == 0 {
			_, e := finalPost(f.bob, "/portal/selfservice", create, 401)
			return e
		}
		var e error
		statuses[i], e = finalPost(f.alice, "/portal/selfservice", create, 200, 409)
		return e
	})
	finalWinner(t, statuses)
	targetFinish(t, f.settlementSite)
	before, err := current(f.db)
	settlementCheck(t, err)
	var own string
	for _, s := range before.Catalog.Services {
		if s.Owner == "selfservice-"+f.user {
			own = s.ID
		}
	}
	if own == "" || len(before.Plan.Routes) != 3 {
		t.Fatalf("missing service or route: %v", before.Plan.Routes)
	}
	inventoryPost(t, f.bob, "/portal/selfservice", selfCommand{Action: "delete", ID: own, Account: f.sponsor, Revision: before.Revision}, 404)
	other, _ := f.alice.call(t, "GET /portal/metered?account="+f.sponsor, "", 200)
	if bytes.Contains(other, []byte(id)) || bytes.Contains(other, []byte("dest.test")) {
		t.Fatal("foreign grant in portal")
	}
	stop := targetEdit(t, f.admin, true, "DEST.TEST.:00443")
	for _, sid := range []string{own, line.ID, sub} {
		targetCheckStep(t, stop, sid, "stop", "")
	}
	targetConfirm(t, f.admin, stop)
	targetFinish(t, f.settlementSite)
	held := func(due int64) {
		t.Helper()
		cur, e := current(f.db)
		settlementCheck(t, e)
		grants, e := meteredLoad(f.db)
		settlementCheck(t, e)
		if len(cur.Plan.Routes) != 0 || len(cur.Plan.EntryHolds[line.ID].Ports) == 0 || len(grants) != 1 || grants[0].State != "paused" || grants[0].Due != due {
			t.Fatalf("lost policy hold or debt: routes=%v grants=%+v", cur.Plan.Routes, grants)
		}
		f.stock(t, 1, 0, 1, 0)
		f.expectPlan(t, 1, 0, 0)
	}
	held(0)
	if err := f.buy(); err == nil {
		t.Fatal("renewal escaped policy hold")
	}
	stopped, err := current(f.db)
	settlementCheck(t, err)
	inventoryPost(t, f.alice, "/portal/selfservice", selfCommand{Action: "start", ID: own, Account: f.user, Revision: stopped.Revision, Version: 2}, 409)
	clear := targetEdit(t, f.admin, true)
	for _, sid := range []string{own, line.ID, sub} {
		targetCheckStep(t, clear, sid, "restore", "")
	}
	targetConfirm(t, f.admin, clear)
	f.ack(t, "ix")
	d, err := active(f.db)
	settlementCheck(t, err)
	if d.Job.Completed != 1 || len(d.Job.Nodes) != 2 || d.Job.Nodes[1] != "a" {
		t.Fatalf("expected final entry ACK: %+v", d.Job)
	}
	entry, err := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", "a")
	settlementCheck(t, err)
	day := g.Start
	sample := spec.Usage{Day: day, NodeID: "a", Role: "entry", ServiceID: line.ID, ListenerID: g.Entries["a"], RX: 3 << 30}
	batch := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{sample}}
	report := spec.Report{Applied: entry.Generation, Operation: entry.Operation, Batch: &batch, Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", "limits-v1"}}}
	finalBurst(t, "late usage on last restore ACK", 12, func(int) error {
		reply, err := f.exchange(f.peers["a"], report)
		if err != nil {
			return err
		}
		if reply.Ack != batch.ID || reply.Target == nil || reply.Target.Generation <= entry.Generation || len(reply.Target.Listeners) != 0 {
			return errors.New("missing batch receipt or compensating assignment")
		}
		return nil
	})
	if last := targetCheck(t, f.admin, "").Last; last == nil || last.State != "rolling_back" {
		t.Fatalf("restore did not roll back: %+v", last)
	}
	targetFinish(t, f.settlementSite)
	if last := targetCheck(t, f.admin, "").Last; last == nil || last.State != "failed" {
		t.Fatalf("restore not compensated: %+v", last)
	}
	f.expect(t, 1, "SELECT count(*) FROM batches WHERE id=?", batch.ID)
	f.expect(t, 3<<30, "SELECT rx FROM usage WHERE service=?", line.ID)
	targetCheckStep(t, targetRetry(t, f.admin), line.ID, "", "未结算")
	settlementCheck(t, f.meteredReconcile())
	held(300)
	targetCheckStep(t, targetRetry(t, f.admin), line.ID, "", "欠费")
	finalBalances(t, f, commerceMaxCents-300, 210)
	p := &paymentServer{Server: f.Server}
	ch, recharge := finalReceipt(t, f, f.sponsor, 100, true)
	finalBurst(t, "top-up and metered reconciliation", 24, func(i int) error {
		if i%2 == 0 {
			return p.settle(ch, recharge)
		}
		return f.meteredReconcile()
	})
	settlementCheck(t, f.meteredReconcile())
	held(0)
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='metered' AND delta=-300 AND account=?", f.sponsor)
	finalBalances(t, f, commerceMaxCents-300, 10)
	retry := targetRetry(t, f.admin)
	for _, sid := range []string{own, line.ID, sub} {
		targetCheckStep(t, retry, sid, "restore", "")
	}
	targetConfirm(t, f.admin, retry)
	targetFinish(t, f.settlementSite)
	after, err := current(f.db)
	settlementCheck(t, err)
	if memberHash(targetRoutes(after.Plan)) != memberHash(targetRoutes(before.Plan)) {
		t.Fatalf("changed routes: %v vs %v", after.Plan.Routes, before.Plan.Routes)
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE state='completed'")
	f.stock(t, 1, 0, 1, 0)
	f.expectPlan(t, 1, 0, 0)
	finalBalances(t, f, commerceMaxCents-300, 10)
}

// Reusing a catalog ID must not transfer an old listener's bill or arrears.
func TestCommerceFinalRetiredListener(t *testing.T) {
	f, line := finalMeteredSite(t)
	open := func(stock meteredCommand, account string) string {
		t.Helper()
		cmd := grantStock(stock, account, line.ID)
		cmd.Rate.Price = 101
		return f.openLine(t, cmd)
	}
	oldID := open(f.configure(t), f.sponsor)
	f.closeLine(t, oldID)
	f.stock(t, 1, 0, 1, 0)
	f.deleteLine(t, line.ID)
	f.stock(t, 0, 0, 0, 1)
	cur, err := current(f.db)
	settlementCheck(t, err)
	cur.Catalog.Services = []spec.Service{line}
	submit(t, f.Server, cur.Catalog, cur.Revision)
	newID := open(f.stock(t, 0, 0, 0, 1), f.user)
	grants, err := meteredLoad(f.db)
	settlementCheck(t, err)
	if len(grants) != 2 || grants[0].ID != oldID || grants[1].ID != newID || grants[0].Entries["a"] == grants[1].Entries["a"] {
		t.Fatal("entry identity reused after transfer")
	}
	usage := func(g *meteredGrant, n uint64) spec.Usage {
		return spec.Usage{Day: g.Start, NodeID: "a", ServiceID: g.Service, ListenerID: g.Entries["a"], Role: "entry", RX: n}
	}
	mixed := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{usage(grants[0], 3<<29), usage(grants[1], 1<<29)}}
	post := func(b spec.Batch) error { return f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", b) }) }
	finalBurst(t, "retired and current listener replays", 16, func(int) error {
		if err := post(mixed); err != nil {
			return err
		}
		return f.meteredReconcile()
	})
	finalBalances(t, f, commerceMaxCents-250, 49)
	add := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{usage(grants[0], 1<<29)}}
	settlementCheck(t, post(add))
	settlementCheck(t, f.meteredReconcile())
	old, err := meteredOrders(f.db, oldID)
	settlementCheck(t, err)
	if o := old[grants[0].Start]; o.Cost != 202 || o.Paid != 151 {
		t.Fatalf("bad arrears %+v", o)
	}
	finalBalances(t, f, commerceMaxCents-250, 49)

	// Close and reopen the on-disk DB before replaying the late batch. The
	// fast scan must still collect old debt without any new usage in range.
	opts := f.options
	settlementCheck(t, f.Close())
	s, err := Open(opts)
	settlementCheck(t, err)
	t.Cleanup(func() { s.Close() })
	s.stop()
	s.workers.Wait()
	f.Server = s
	settlementCheck(t, post(add))
	f.adjust(t, f.sponsor, 2)
	future := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	settlementCheck(t, f.meteredScan(future))
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='metered' AND account=? AND delta=-51", f.sponsor)
	settlementCheck(t, f.meteredReconcile())
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='metered' AND account=? AND delta=-50", f.user)
	finalBalances(t, f, commerceMaxCents-250, 0)
	old, err = meteredOrders(f.db, oldID)
	settlementCheck(t, err)
	if o := old[grants[0].Start]; o.Paid != 202 || o.Gap {
		t.Fatalf("unsettled old order %+v", o)
	}
	grants, err = meteredLoad(f.db)
	settlementCheck(t, err)
	if len(grants) != 2 || grants[0].State != "closed" || grants[0].Due != 0 || grants[1].State != "active" || grants[1].Due != 0 {
		t.Fatal("old debt changed the new grant")
	}
}

// The older, smaller account intentionally precedes all of the large account's
// orders. A LIMIT on the latest global rows would silently drop its records.
func TestCommerceFinalHistory(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_COMMERCE_HISTORY") != "1" {
		t.Skip("set HOPAXIS_TEST_COMMERCE_HISTORY=1 for the large SQLite fixture")
	}
	f := finalCommerceSite(t)
	const count = 100_000
	const small = 100
	const start = commerceMaxCents - 200
	seed := func(user string, n int, balance int64) {
		t.Helper()
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			_, err := tx.Exec(`WITH RECURSIVE seq(n) AS (
				SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<?)
				INSERT INTO commerce_orders(id,digest,account,plan,service,kind,charged,expires,created,state,commission)
				SELECT printf('%s-%08d',?,n),'fixture',?,?,'retired','purchase',1,1700086400+n,1700000000+n,'completed',0 FROM seq`,
				n, user, user, f.plan)
			if err != nil {
				return err
			}
			_, err = tx.Exec(`INSERT INTO commerce_ledger(ref,account,kind,delta,balance,note,at)
				SELECT 'order/'||id,account,'order',-1,?-ROW_NUMBER() OVER(ORDER BY rowid),'fixture',created
				FROM commerce_orders WHERE account=? ORDER BY rowid`, balance, user)
			if err != nil {
				return err
			}
			_, err = tx.Exec("UPDATE commerce_accounts SET cents=cents-? WHERE id=?", n, user)
			return err
		}))
	}
	seed(f.sponsor, small, 200)
	seed(f.user, count, start)
	finalBalances(t, f, start-count, 200-small)
	for _, who := range []struct {
		label, account string
		client         webClient
		n              int
	}{
		{"large", f.user, f.alice, count}, {"sparse", f.sponsor, f.bob, small},
	} {
		for _, kind := range []string{"orders", "ledger"} {
			q := portalLedgerRequest{portalLedgerFilter: portalLedgerFilter{Type: kind, Account: who.account}}
			if kind == "ledger" {
				q.State = "out"
			}
			var first portalLedgerResult
			var durations []time.Duration
			for range 20 {
				begin := time.Now()
				first = portalLedgerRead(t, who.client, q, 200)
				durations = append(durations, time.Since(begin))
				if first.Summary == nil || first.Summary.Count != int64(who.n) || len(first.Items) != 50 || first.First == "" || first.Next == "" ||
					kind == "orders" && first.Summary.Completed != int64(who.n) || kind == "ledger" && first.Summary.Expense != int64(who.n) {
					t.Fatalf("%s %s bad summary %+v", who.label, kind, first.Summary)
				}
			}
			finalLatency(t, who.label+" "+kind+" first page", durations)
			if who.n != count {
				continue
			}
			q.Session, q.Cursor, q.Export = first.Session, first.First, true
			portalLedgerRead(t, f.bob, q, 401)
			durations = nil
			remaining := who.n
			for q.Cursor != "" {
				begin := time.Now()
				page := portalLedgerRead(t, who.client, q, 200)
				durations = append(durations, time.Since(begin))
				if len(page.Items) == 0 || len(page.Items) > 250 || page.Summary != nil {
					t.Fatal("invalid export page")
				}
				for _, item := range page.Items {
					if remaining <= 0 || item.At != 1700000000+int64(remaining) || kind == "orders" && item.Suffix != fmt.Sprintf("%08d", remaining) ||
						kind == "ledger" && item.Cents != -1 {
						t.Fatalf("%s repeated or missing item %d", kind, remaining)
					}
					remaining--
				}
				q.Cursor = page.Next
			}
			if remaining != 0 {
				t.Fatalf("%s lost %d rows", kind, remaining)
			}
			finalLatency(t, kind+" export page", durations)
		}
	}
	finalBalances(t, f, start-count, 200-small)
	finalMeteredHistory(t, f)
}

// 100 closed grants, 1,000 days each. Small daily samples cost zero until a
// late GiB arrives for a single historical listener, outside the two-day scan.
func finalMeteredHistory(t *testing.T, f *inventorySite) {
	t.Helper()
	now := time.Now().UTC()
	first, last := now.AddDate(0, 0, -1000).Format(time.DateOnly), now.AddDate(0, 0, -1).Format(time.DateOnly)
	var grants []meteredGrant
	for i := range 100 {
		id := fmt.Sprintf("history-%d", i)
		grants = append(grants, meteredGrant{ID: id, State: "closed", Account: f.sponsor, Service: id, Name: "history", Start: first, End: last,
			Entries: map[string]string{"a": id}, Rate: meteredRate{Price: 100, Multiplier: 1000}})
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, meteredKey, grants); err != nil {
			return err
		}
		_, err := tx.Exec(`WITH RECURSIVE days(day) AS (SELECT ? UNION ALL SELECT date(day,'+1 day') FROM days WHERE day<?),
			lines(n) AS (SELECT 0 UNION ALL SELECT n+1 FROM lines WHERE n<99)
			INSERT INTO usage(day,node,role,service,listener,rx,tx,incomplete)
			SELECT day,'a','entry','history-'||n,'history-'||n,1048576,0,0 FROM days CROSS JOIN lines`, first, last)
		return err
	}))
	f.expect(t, 100000, "SELECT count(*) FROM usage")
	begin := time.Now()
	settlementCheck(t, f.meteredReconcile())
	t.Logf("metered initial 100000 records: %s", time.Since(begin))
	add := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{NodeID: "a", Day: first, ServiceID: "history-0", ListenerID: "history-0", Role: "entry", RX: 1 << 30}}}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", add) }))
	for _, since := range []string{last, ""} {
		var times []time.Duration
		for range 10 {
			begin := time.Now()
			settlementCheck(t, f.meteredScan(since))
			times = append(times, time.Since(begin))
		}
		want := int64(0)
		label := "two-day"
		if since == "" {
			label = "full"
			want = 1
		}
		finalLatency(t, "metered "+label+" scan", times)
		f.expect(t, want, "SELECT count(*) FROM commerce_ledger WHERE kind='metered'")
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE account=? AND kind='metered' AND delta=-100", f.sponsor)
	orders, err := meteredOrders(f.db, "history-0")
	settlementCheck(t, err)
	if len(orders) != 1000 || orders[first].Paid != 100 || orders[first].RX != (1<<30)+(1<<20) {
		t.Fatalf("missing historical debt: %+v", orders[first])
	}
	finalBalances(t, f, commerceMaxCents-200-100000, 0)
}

// A later grant can fail after the first grant's debit and day order were
// written. Its transaction must leave neither money nor a "settled" fast-scan
// snapshot behind. Both grants share a single account.
func TestCommerceFinalFastScanRetry(t *testing.T) {
	f, line := finalMeteredSite(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	second := line
	second.ID, second.Name = "second", "Second"
	cur.Catalog.Services = append(cur.Catalog.Services, second)
	submit(t, f.Server, cur.Catalog, cur.Revision)
	first := grantStock(f.configure(t), f.sponsor, line.ID)
	first.Rate.Price = 101
	f.openLine(t, first)
	f.openLine(t, grantStock(f.stock(t, 1, 0, 1, 0), f.sponsor, second.ID))
	grants, err := meteredLoad(f.db)
	settlementCheck(t, err)
	if len(grants) != 2 {
		t.Fatal("missing metered grants")
	}
	since := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	sample := func(i int, n uint64) spec.Usage {
		g := grants[i]
		return spec.Usage{Day: g.Start, NodeID: "a", ServiceID: g.Service, ListenerID: g.Entries["a"], Role: "entry", RX: n}
	}
	add := func(rows ...spec.Usage) {
		t.Helper()
		batch := spec.Batch{ID: identity.Random(), Usage: rows}
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", batch) }))
	}
	scan := func() {
		t.Helper()
		for range 3 {
			settlementCheck(t, f.meteredScan(since))
		}
	}
	add(sample(0, 1<<29), sample(1, 1<<29))
	scan()
	finalBalances(t, f, commerceMaxCents-200, 100)
	add(sample(0, 1<<29), sample(1, 1<<28))
	_, err = f.db.Exec(`CREATE TRIGGER defer_second BEFORE INSERT ON commerce_ledger
		WHEN NEW.kind='metered' AND NEW.delta=-25 BEGIN SELECT RAISE(ABORT,'second line'); END`)
	settlementCheck(t, err)
	if err := f.meteredScan(since); err == nil {
		t.Fatal("second line failure did not abort scan")
	}
	finalBalances(t, f, commerceMaxCents-200, 100)
	f.expect(t, 2, "SELECT count(*) FROM commerce_ledger WHERE kind='metered'")
	_, err = f.db.Exec("DROP TRIGGER defer_second")
	settlementCheck(t, err)
	scan()
	finalBalances(t, f, commerceMaxCents-200, 24)
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='metered' AND delta=-51")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='metered' AND delta=-25")
	// A zero-byte gap still invalidates the prior sample. Later data cannot
	// turn an incomplete day into a new debit.
	gap := sample(0, 0)
	gap.Incomplete = true
	for _, row := range []spec.Usage{gap, sample(0, 1<<28)} {
		add(row)
		scan()
		orders, err := meteredOrders(f.db, grants[0].ID)
		settlementCheck(t, err)
		if o := orders[grants[0].Start]; !o.Gap || o.Paid != 101 || o.Cost != 101 || o.RX != 1<<30 {
			t.Fatalf("lost trusted baseline %+v", o)
		}
	}
	finalBalances(t, f, commerceMaxCents-200, 24)
	// An unchanged sample cannot suppress suspension when the wallet drains.
	f.adjust(t, f.sponsor, -24)
	scan()
	for range 2 {
		targetFinish(t, f.settlementSite)
		scan()
	}
	grants, err = meteredLoad(f.db)
	settlementCheck(t, err)
	if len(grants) != 2 || grants[0].State != "paused" || grants[1].State != "paused" {
		t.Fatal("empty wallet did not suspend both lines")
	}
	f.stock(t, 1, 0, 2, 0)
	finalBalances(t, f, commerceMaxCents-200, 0)
}
