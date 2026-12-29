package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func renewalFixture(t *testing.T) (*settlementSite, webClient, webClient, renewalCommand) {
	t.Helper()
	f := newSettlementSite(t)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		p, e := commerceOffer(tx, commercePlan{Name: "定额", Template: "tpl", Destination: "dest", Price: 1000, Days: 1, Public: true, Limits: spec.ServiceLimits{QuotaBytes: 1000}})
		if e != nil {
			return e
		}
		f.plan = p.(commercePlan).ID
		return nil
	}))
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	var until int64
	settlementCheck(t, f.db.QueryRow("SELECT expires FROM commerce_subscriptions WHERE account=?", f.user).Scan(&until))
	visitor := testConsole(t, f.Server)
	visitor.call(t, "GET /portal/renewals", "", 401)
	admin := visitor.login(t)
	w := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(w, f.user))
	visitor.cookie = w.Result().Cookies()[0]
	visitor.call(t, "GET /commerce/renewals", "", 401)
	cmd := renewalCommand{Action: "enable", Plan: f.plan, Account: f.user, renewalQuote: renewalQuote{Expires: until}}
	renewalPost(t, visitor, cmd, 409)
	admin.call(t, "GET /commerce/renewals", "", 200)
	body := fmt.Sprintf(`{"plan":%q,"auto":true,"pack_bytes":250,"pack_price":90}`, f.plan)
	admin.call(t, "POST /commerce/renewals", body, 200)
	admin.call(t, "POST /commerce/renewals", body, 409)
	data, _ := visitor.call(t, "GET /portal/renewals", "", 200)
	var result struct{ Subscriptions []struct{ Rule renewalRule } }
	settlementCheck(t, json.Unmarshal(data, &result))
	if len(result.Subscriptions) != 1 || result.Subscriptions[0].Rule.Version == "" {
		t.Fatal(string(data))
	}
	cmd.Version = result.Subscriptions[0].Rule.Version
	return f, admin, visitor, cmd
}
func renewalPost(t *testing.T, w webClient, c renewalCommand, want int) []byte {
	t.Helper()
	data, e := json.Marshal(c)
	settlementCheck(t, e)
	body, _ := w.call(t, "POST /portal/renewals", string(data), want)
	return body
}
func TestCommerceRenewalOptIn(t *testing.T) {
	f, admin, user, cmd := renewalFixture(t)
	run := func(delta time.Duration) {
		t.Helper()
		settlementCheck(t, f.commerceRenewDue(t.Context(), func() time.Time { return time.Unix(cmd.Expires, 0).Add(delta) }))
	}
	count := func(n int64) { t.Helper(); f.expect(t, n, "SELECT count(*) FROM commerce_orders WHERE kind='renew'") }
	run(-time.Hour)
	count(0)
	cmd.Account = f.sponsor
	renewalPost(t, user, cmd, 401)
	cmd.Account = f.user
	renewalPost(t, user, cmd, 200)
	run(-7 * time.Hour)
	run(0)
	count(0)
	cmd.Action = "disable"
	renewalPost(t, user, cmd, 200)
	run(-time.Hour)
	count(0)
	cmd.Action = "enable"
	renewalPost(t, user, cmd, 200)
	f.adjust(t, f.user, -commerceMaxCents+1200)
	run(-time.Hour)
	count(0)
	f.adjust(t, f.user, 1000)
	admin.call(t, "POST /commerce/action", fmt.Sprintf(`{"action":"listing","id":%q,"enabled":false}`, f.plan), 200)
	run(-time.Hour)
	count(0)
	cur, e := current(f.db)
	settlementCheck(t, e)
	admin.call(t, "POST /commerce/action", fmt.Sprintf(`{"action":"listing","id":%q,"enabled":true,"revision":%d}`, f.plan, cur.Revision), 200)
	run(-time.Hour)
	run(-time.Hour)
	count(1)
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	run(-time.Hour)
	count(1)
	f.expect(t, 0, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, cmd.Expires+86400, "SELECT expires FROM commerce_subscriptions WHERE account=?", f.user)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, _, version, err := readSubscription(tx, f.user, f.plan)
		if err != nil {
			return err
		}
		_, err = commercePurchaseTx(tx, f.user, commercePurchase{Plan: f.plan, Key: identity.Random(), Version: version}, "stop")
		return err
	}))
	d, e := active(f.db)
	settlementCheck(t, e)
	for _, node := range d.Job.Nodes {
		f.ack(t, node)
	}
	settlementCheck(t, f.commerceReconcile())
	b, e := loadRenewalBook(f.db)
	settlementCheck(t, e)
	if len(b.Choices) != 0 {
		t.Fatal("stop retained consent")
	}
	f.adjust(t, f.user, 5000)
	run(23 * time.Hour)
	count(1)
	renewalPost(t, user, cmd, 409)
	cmd.Action = "pack"
	cmd.Key = identity.Random()
	renewalPost(t, user, cmd, 409)
}
func TestCommerceRenewalPack(t *testing.T) {
	f, _, user, cmd := renewalFixture(t)
	cmd.Action = "pack"
	quota := func(want uint64) {
		t.Helper()
		cur, e := current(f.db)
		settlementCheck(t, e)
		l := cur.Catalog.Services[0].Limits
		if l.QuotaBytes != want || l.ExpiresAt != renewalExpiry(cmd.Expires) {
			t.Fatal(l)
		}
	}
	for i := range 2 {
		cmd.Key = identity.Random()
		renewalPost(t, user, cmd, 200)
		renewalPost(t, user, cmd, 200)
		f.ack(t, "a")
		settlementCheck(t, f.commerceReconcile())
		renewalPost(t, user, cmd, 200)
		quota(1000 + 250*uint64(i+1))
	}
	cmd.Expires++
	renewalPost(t, user, cmd, 409)
	cmd.Key = identity.Random()
	renewalPost(t, user, cmd, 409)
	cmd.Expires--
	renewalPost(t, user, cmd, 200)
	d, e := active(f.db)
	settlementCheck(t, e)
	settlementCheck(t, f.cancel("admin", d.Job.ID))
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	renewalPost(t, user, cmd, 200)
	quota(1500)
	f.expect(t, commerceMaxCents-1380, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='refund' AND delta=90")
	settlementCheck(t, f.buy())
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	cmd.Key = identity.Random()
	renewalPost(t, user, cmd, 409)
	cur, e := current(f.db)
	settlementCheck(t, e)
	if cur.Catalog.Services[0].Limits.QuotaBytes != 1000 {
		t.Fatal("pack crossed expiry")
	}
}
func TestCommerceRenewalReset(t *testing.T) {
	now := time.Date(2028, 2, 28, 23, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		reset string
		hours int
	}{{"daily", 1}, {"weekly", 145}, {"monthly", 1}} {
		l := spec.ServiceLimits{QuotaBytes: 20, Reset: test.reset}
		if l.Reset == "monthly" {
			l.ResetDay = 31
		}
		until := now.Add(time.Duration(test.hours) * time.Hour).Unix()
		if !packPeriod(l, now, until) || packPeriod(l, now, until+1) || packPeriod(l, now, now.Unix()) {
			t.Fatal(test)
		}
	}
}

func TestCommerceRenewalRefundAndRevocation(t *testing.T) {
	f, admin, user, cmd := renewalFixture(t)
	renewalPost(t, user, cmd, 200)
	policy := func(auto bool) {
		t.Helper()
		body := fmt.Sprintf(`{"plan":%q,"auto":%t,"version":%q}`, cmd.Plan, auto, cmd.Version)
		admin.call(t, "POST /commerce/renewals", body, 200)
		b, e := loadRenewalBook(f.db)
		settlementCheck(t, e)
		cmd.Version = b.Plans[cmd.Plan].Version
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			enabled, e := commerceRenewalsEnabled(tx, cmd.Plan)
			if e == nil && enabled != auto {
				t.Fatalf("got renewal options %t, want %t", enabled, auto)
			}
			return e
		}))
	}
	policy(false)
	policy(true)
	run := func() {
		t.Helper()
		settlementCheck(t, f.commerceRenewDue(t.Context(), func() time.Time { return time.Unix(cmd.Expires-60, 0) }))
	}
	run()
	f.expect(t, 0, "SELECT count(*) FROM commerce_orders WHERE kind='renew'")
	renewalPost(t, user, cmd, 200)
	run()
	d, e := active(f.db)
	settlementCheck(t, e)
	settlementCheck(t, f.cancel("admin", d.Job.ID))
	f.expect(t, commerceMaxCents-2200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	run()
	f.expect(t, commerceMaxCents-1200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='renew' AND state='failed'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	f.expect(t, cmd.Expires, "SELECT expires FROM commerce_subscriptions WHERE account=?", f.user)
}
