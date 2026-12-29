package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestCheckinOrder(t *testing.T) {
	f, admin, user, initial := renewalFixture(t)
	read := func(state string, allowed bool, wantQuota uint64) renewalCommand {
		t.Helper()
		raw, _ := user.call(t, "GET /portal/renewals", "", 200)
		var reply struct {
			Checkin       checkinOffer
			Subscriptions []struct {
				Plan                string
				Expires             int64
				Rule                renewalRule
				Quota               uint64
				SubscriptionVersion string `json:"subscription_version"`
				Allowed             bool   `json:"checkin_allowed"`
			}
		}
		settlementCheck(t, json.Unmarshal(raw, &reply))
		if len(reply.Subscriptions) != 1 || reply.Checkin.State != state {
			t.Fatal(string(raw))
		}
		sub := reply.Subscriptions[0]
		if sub.Allowed != allowed || sub.Quota != wantQuota || sub.SubscriptionVersion == "" || (reply.Checkin.Key != "") != allowed {
			t.Fatal(string(raw))
		}
		return renewalCommand{Action: "checkin", Account: f.user, Plan: sub.Plan, Key: reply.Checkin.Key, SubscriptionVersion: sub.SubscriptionVersion, renewalQuote: renewalQuote{Version: sub.Rule.Version, Expires: sub.Expires}}
	}
	configure := func(version string, bytes uint64, code int) {
		t.Helper()
		body := fmt.Sprintf(`{"plan":%q,"version":%q,"auto":true,"pack_bytes":250,"pack_price":90,"checkin_bytes":%d}`, f.plan, version, bytes)
		admin.call(t, "POST /commerce/renewals", body, code)
	}
	read("", false, 1000)
	configure(initial.Version, maxPackQuota, 422)
	configure(initial.Version, 123, 200)
	configure(initial.Version, 124, 409)
	cmd := read("available", true, 1000)
	user.call(t, "POST /portal/renewals", `{"action":"checkin","checkin_bytes":99999}`, 400)
	wrong := cmd
	wrong.Account = f.sponsor
	renewalPost(t, user, wrong, 401)
	wrong = cmd
	wrong.Key = identity.Random()
	renewalPost(t, user, wrong, 409)
	configure(cmd.Version, 150, 200)
	renewalPost(t, user, cmd, 409)
	cmd = read("available", true, 1000)
	// A paid pack preserves expiry but supersedes the open check-in form.
	pack := cmd
	pack.Action, pack.Key = "pack", identity.Random()
	renewalPost(t, user, pack, 200)
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	renewalPost(t, user, cmd, 409)
	cmd = read("available", true, 1250)
	claim := func(cmd renewalCommand, state string) string {
		t.Helper()
		var o commerceOrder
		settlementCheck(t, json.Unmarshal(renewalPost(t, user, cmd, 200), &o))
		if o.Kind != "checkin" || o.Charged != 0 || o.Expires != initial.Expires || o.State != state || o.ID == "" {
			t.Fatalf("unexpected check-in order: %+v", o)
		}
		return o.ID
	}
	first := claim(cmd, "pending")
	read("pending", false, 1250)
	if claim(cmd, "pending") != first {
		t.Fatal("duplicate pending grant")
	}
	settlementCheck(t, f.cancel("admin", first))
	read("pending", false, 1250)
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	retry := read("failed", true, 1250)
	if retry.Key == cmd.Key || retry.SubscriptionVersion != cmd.SubscriptionVersion || claim(cmd, "failed") != first {
		t.Fatal("rollback lost the original order or changed the subscription")
	}
	second := claim(retry, "pending")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	post := read("completed", false, 1400)
	if post.SubscriptionVersion == retry.SubscriptionVersion || claim(retry, "completed") != second {
		t.Fatal("completion did not invalidate older confirmations or lost idempotency")
	}
	wrong = retry
	wrong.Plan = identity.Random()
	renewalPost(t, user, wrong, 409)
	wrong = retry
	wrong.Key = identity.Random()
	renewalPost(t, user, wrong, 409)
	f.expect(t, commerceMaxCents-1290, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 2, "SELECT count(*) FROM commerce_ledger WHERE kind='order' AND account=?", f.user)
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	settlementCheck(t, f.buy())
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	if next := read("completed", false, 1000); next.Expires != initial.Expires+86400 {
		t.Fatal("renewal did not reset the quota")
	}
}

func TestCheckinBeijingMidnight(t *testing.T) {
	f, _, _, cmd := renewalFixture(t)
	before := time.Date(2027, 1, 1, 15, 59, 59, 0, time.UTC)
	after := before.Add(time.Second)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		first, err := currentCheckin(tx, f.user, before)
		if err != nil {
			return err
		}
		next, err := currentCheckin(tx, f.user, after)
		if err != nil {
			return err
		}
		if first.Day != "2027-01-01" || next.Day != "2027-01-02" || first.Key == next.Key {
			t.Fatal("expected a fresh account slot at 16:00 UTC")
		}
		_, err = commerceOrderTx(tx, f.user, commercePurchase{Plan: f.plan, Version: "0", Key: first.Key}, "checkin", cmd.renewalQuote, after)
		if err == nil || err.Error() != "今日已签到或日期已变化，请刷新" {
			t.Fatalf("stale key: %v", err)
		}
		return nil
	}))
}

func TestCheckinQuotaPeriodAndStop(t *testing.T) {
	f, admin, user, cmd := renewalFixture(t)
	admin.call(t, "POST /commerce/renewals", fmt.Sprintf(`{"plan":%q,"version":%q,"checkin_bytes":150}`, cmd.Plan, cmd.Version), 200)
	book, err := loadRenewalBook(f.db)
	settlementCheck(t, err)
	cmd.Action, cmd.Version = "checkin", book.Plans[f.plan].Version
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		enabled, err := commerceRenewalsEnabled(tx, f.plan)
		if err != nil || !enabled {
			t.Fatal("check-in-only plan not recognized", err)
		}
		offer, err := currentCheckin(tx, f.user, time.Now())
		if err != nil {
			return err
		}
		cmd.Key = offer.Key
		_, _, cmd.SubscriptionVersion, err = readSubscription(tx, f.user, f.plan)
		if err != nil {
			return err
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		svc := cur.Catalog.Services[0]
		order := commerceOrder{Kind: "checkin"}
		plan := commercePlan{ID: f.plan, Limits: *svc.Limits}
		plan.Limits.Reset = "daily"
		limits := plan.Limits
		svc.Limits = &limits
		if err := commerceApplyPack(tx, plan, &svc, &order, cmd.renewalQuote, time.Unix(cmd.Expires-86401, 0)); err == nil {
			t.Fatal("one-time grant would cross a quota reset")
		}
		if err := commerceApplyPack(tx, plan, &svc, &order, cmd.renewalQuote, time.Unix(cmd.Expires, 0)); err == nil {
			t.Fatal("granted after expiry")
		}
		return nil
	}))
	renewalPost(t, user, cmd, 200)
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, _, version, err := readSubscription(tx, f.user, f.plan)
		if err != nil {
			return err
		}
		_, err = commercePurchaseTx(tx, f.user, commercePurchase{Plan: f.plan, Key: identity.Random(), Version: version}, "stop")
		return err
	}))
	finish := func() {
		t.Helper()
		d, err := active(f.db)
		settlementCheck(t, err)
		for _, id := range d.Job.Nodes {
			f.ack(t, id)
		}
		settlementCheck(t, f.commerceReconcile())
	}
	finish()
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Services = nil
	submit(t, f.Server, c, cur.Revision)
	settlementCheck(t, f.buy())
	finish()
	rebought, err := current(f.db)
	settlementCheck(t, err)
	if svc := rebought.Catalog.Services[0]; svc.ID == cur.Catalog.Services[0].ID || svc.Limits.QuotaBytes != 1000 {
		t.Fatal("recreated subscription inherited check-in quota")
	}
}
