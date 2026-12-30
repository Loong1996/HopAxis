package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A metered bill can arrive while a pack debit is reserved for rollback.
// Exercise both accounts on one Node, with separate subscription and pool limits.
func TestCommerceWaveSharedQuotaAndRefund(t *testing.T) {
	t.Setenv("HOPAXIS_RUNTIME_TEST", "")
	f := newSettlementSite(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Templates[0].Meter = true
	c.Templates[0].Paths = []spec.Path{{Entry: "a"}}
	c.Services = []spec.Service{{ID: "meter", TemplateID: "tpl", Target: "meter.test:443", Disabled: true}}
	submit(t, f.Server, c, cur.Revision)
	// Start with 1000 and 640 cents. The second account also earns the
	// buyer's 60-cent referral commission when the first order settles.
	f.adjust(t, f.user, -commerceMaxCents+1200)
	f.adjust(t, f.sponsor, 640)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		p, e := commerceOffer(tx, commercePlan{Name: "周期套餐", Template: "tpl", Destination: "dest",
			Days: 30, Price: 1000, MaxQuantity: 2, Periods: []commercePeriod{testPeriod(7, 300)},
			Public: true, Limits: spec.ServiceLimits{QuotaBytes: 1000}})
		if e != nil {
			return e
		}
		f.plan = p.(commercePlan).ID
		return configureRenewals(tx, renewalSettings{Plan: f.plan, renewalRule: renewalRule{
			Packs: []renewalPack{{Bytes: 100, Price: 60}, {Bytes: 200, Price: 100}}, PackMaxQuantity: 2,
		}})
	}))

	var last spec.Assignment
	exchange := func(ack bool, b *spec.Batch) spec.Reply {
		t.Helper()
		if ack {
			var e error
			last, e = read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", "a")
			settlementCheck(t, e)
		}
		reply, e := f.exchange(f.peers["a"], spec.Report{Applied: last.Generation, Operation: last.Operation, Batch: b,
			Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", "limits-v1", spec.AccountLimitFeature}}})
		settlementCheck(t, e)
		if b != nil && reply.Ack != b.ID {
			t.Fatal("missing batch receipt")
		}
		return reply
	}
	exchange(false, nil)
	const quota = (1<<30 + 100) * 3 / 2
	configure := func(id string) accountLimitRule {
		t.Helper()
		r, e := f.updateAccountLimit(accountLimitRule{Account: id, Enabled: true, QuotaBytes: quota,
			Direction: "total", Cycle: "monthly", ResetDay: 1, MultiplierMilli: 1500})
		settlementCheck(t, e)
		return r
	}
	rule := configure(f.user)
	configure(f.sponsor)
	guest := testConsole(t, f.Server)
	portal := func(account string) webClient {
		t.Helper()
		w := httptest.NewRecorder()
		settlementCheck(t, f.commerceSession(w, account))
		client := guest
		client.cookie = w.Result().Cookies()[0]
		return client
	}
	buyer, other := portal(f.user), portal(f.sponsor)
	balance := func(want int64) {
		t.Helper()
		f.expect(t, want, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
		f.expect(t, 100, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	}
	key := identity.Random()
	buy := func(client webClient, account string) commerceOrder {
		t.Helper()
		cmd := commerceCommand{Account: account, Action: "purchase", Key: key, ID: f.plan, SubscriptionVersion: "0",
			commerceSelection: commerceSelection{PeriodDays: new(7), Quantity: new(2), UnitPrice: new(int64(300))}}
		body, e := json.Marshal(cmd)
		settlementCheck(t, e)
		raw, _ := client.call(t, "POST /portal/action", string(body), 200)
		var o commerceOrder
		settlementCheck(t, json.Unmarshal(raw, &o))
		if o.Charged != 600 || o.Account != account || o.Expires-o.Created != 14*86400 {
			t.Fatalf("unexpected term %+v", o)
		}
		return o
	}
	first := buy(buyer, f.user)
	exchange(true, nil)
	settlementCheck(t, f.commerceReconcile())
	second := buy(other, f.sponsor)
	exchange(true, nil)
	settlementCheck(t, f.commerceReconcile())
	if replay := buy(buyer, f.user); first.ID == second.ID || replay.ID != first.ID || replay.State != "completed" {
		t.Fatal("order replay crossed accounts")
	}
	balance(400)

	cur, err = current(f.db)
	settlementCheck(t, err)
	cmd := meteredCommand{Action: "grant", Key: key, Account: f.user, Service: "meter", Revision: cur.Revision, Rate: meteredRate{Price: 250, Multiplier: 1000}}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, e := meteredChange(tx, cmd)
		return e
	}))
	exchange(true, nil)
	settlementCheck(t, f.meteredReconcile())

	quote := func(want uint64) renewalCommand {
		t.Helper()
		raw, _ := buyer.call(t, "GET /portal/renewals", "", 200)
		var state struct {
			Subscriptions []struct {
				Rule    renewalRule
				Version string `json:"subscription_version"`
				Quota   uint64
				Expires int64
			}
		}
		settlementCheck(t, json.Unmarshal(raw, &state))
		if len(state.Subscriptions) != 1 || state.Subscriptions[0].Quota != want || state.Subscriptions[0].Expires != first.Expires {
			t.Fatalf("unexpected subscription %s", raw)
		}
		sub := state.Subscriptions[0]
		return renewalCommand{Action: "pack", Account: f.user, Key: identity.Random(), Plan: f.plan, SubscriptionVersion: sub.Version,
			renewalQuote: renewalQuote{Expires: sub.Expires, Version: sub.Rule.Version, PackBytes: new(uint64(200)), Quantity: new(2)}}
	}
	pack := func(c renewalCommand, state string) string {
		t.Helper()
		var o commerceOrder
		settlementCheck(t, json.Unmarshal(renewalPost(t, buyer, c, 200), &o))
		if o.Account != f.user || o.Charged != 200 || o.State != state || o.Expires != first.Expires {
			t.Fatalf("unexpected pack %+v", o)
		}
		return o.ID
	}
	paid := quote(1000)
	paid.Key = key
	renewalPost(t, other, paid, 401)
	id := pack(paid, "pending")
	exchange(true, nil)
	if pack(paid, "completed") != id {
		t.Fatal("lost completed pack")
	}
	balance(200)
	failed := quote(1400)
	ref := pack(failed, "pending")
	if pack(failed, "pending") != ref {
		t.Fatal("replayed pack created another debit")
	}
	settlementCheck(t, f.cancel("admin", ref))
	balance(0)

	day := time.Now().UTC().Format(time.DateOnly)
	sample := func(account string, rx uint64) spec.Usage {
		t.Helper()
		sid := "meter"
		if account != "" {
			settlementCheck(t, f.db.QueryRow("SELECT service FROM commerce_subscriptions WHERE account=?", account).Scan(&sid))
		}
		for _, l := range last.Listeners {
			if l.ServiceID == sid && l.Role == "entry" {
				return spec.Usage{Day: day, NodeID: "a", Role: "entry", ListenerID: l.ID, ServiceID: sid, RX: rx}
			}
		}
		t.Fatal("missing listener", sid)
		return spec.Usage{}
	}
	a, b, m := sample(f.user, 100), sample(f.sponsor, 20), sample("", 1<<30)
	wrong, transit := m, m
	wrong.ServiceID, transit.Role = b.ServiceID, "transit"
	batch := &spec.Batch{ID: identity.Random(), Usage: []spec.Usage{a, b, m, wrong, transit}}
	usage := func(client webClient, account string, used uint64, paused bool) {
		t.Helper()
		raw, _ := client.call(t, "GET /portal/account-limits?account="+f.user, "", 200)
		var row accountLimitSummary
		settlementCheck(t, json.Unmarshal(raw, &row))
		if row.Account != account || row.Used != used || row.Paused != paused {
			t.Fatalf("unexpected portal usage %s", raw)
		}
	}
	checkPools := func(paused bool) {
		t.Helper()
		reply := exchange(false, batch)
		if len(reply.AccountLimits) != 2 {
			t.Fatalf("unexpected pools %+v", reply.AccountLimits)
		}
		for _, pool := range reply.AccountLimits {
			if slices.Contains(pool.Entries, a.ListenerID) {
				if len(pool.Entries) != 2 || !slices.Contains(pool.Entries, m.ListenerID) || pool.Paused != paused {
					t.Fatalf("incorrect shared pause %+v", pool)
				}
			} else if !slices.Equal(pool.Entries, []string{b.ListenerID}) || pool.Paused {
				t.Fatalf("other account affected %+v", pool)
			}
		}
		usage(buyer, f.user, quota, paused)
		usage(other, f.sponsor, 30, false)
	}
	meter := func(state string, due int64) {
		t.Helper()
		for range 2 {
			settlementCheck(t, f.meteredReconcile())
		}
		grants, e := meteredLoad(f.db)
		settlementCheck(t, e)
		if len(grants) != 1 {
			t.Fatalf("expected one metered grant, got %d", len(grants))
		}
		if grants[0].State != state || grants[0].Due != due {
			t.Fatalf("expected %s with %d due, got %+v", state, due, grants[0])
		}
	}
	checkPools(true)
	meter("wait_stop", 250)
	balance(0)
	exchange(true, nil)
	for range 2 {
		settlementCheck(t, f.commerceReconcile())
	}
	balance(200)
	meter("stopping", 250)
	exchange(true, nil)
	meter("paused", 250)
	usage(buyer, f.user, quota, true)
	if pack(failed, "failed") != ref {
		t.Fatal("lost compensated pack")
	}
	quote(1400)
	balance(200)
	f.adjust(t, f.user, 51)
	meter("starting", 0)
	exchange(true, nil)
	meter("active", 0)
	// Settling debt must not lift the independent shared quota pause.
	checkPools(true)
	rule.QuotaBytes++
	_, err = f.updateAccountLimit(rule)
	settlementCheck(t, err)
	checkPools(false)
	meter("active", 0)
	balance(1)
	for account, want := range map[string]int64{f.user: 1, f.sponsor: 100} {
		f.expect(t, want, "SELECT SUM(delta) FROM commerce_ledger WHERE account=?", account)
		f.expect(t, want, "SELECT balance FROM commerce_ledger WHERE account=? ORDER BY seq DESC LIMIT 1", account)
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='metered' AND delta=-250 AND account=?", f.user)
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='refund' AND delta=200 AND account=?", f.user)
	f.expect(t, 4, "SELECT count(*) FROM commerce_orders")
}
