package control

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestCommerceRenewalTieredPack(t *testing.T) {
	f, admin, user, cmd := renewalFixture(t)
	post := func(settings string, code int) {
		t.Helper()
		admin.call(t, "POST /commerce/renewals", fmt.Sprintf(`{"plan":%q,"version":%q,%s}`, cmd.Plan, cmd.Version, settings), code)
	}
	for _, bad := range []string{
		`"packs":[{"bytes":10,"price":20},{"bytes":10,"price":30}]`,
		`"packs":[{"bytes":10,"price":0}]`,
		`"packs":[{"bytes":10,"price":20}],"pack_bytes":10,"pack_price":50`,
		`"pack_max_quantity":101`, `"checkin_bytes":10,"checkin_max_bytes":9`,
		`"checkin_bytes":10,"checkin_end":"2028-02-30"`,
	} {
		post(bad, 422)
	}
	post(`"packs":[{"bytes":250,"price":90},{"bytes":500,"price":150}],"pack_max_quantity":4,"checkin_bytes":11,"checkin_max_bytes":19`, 200)
	type subscription struct {
		Rule    renewalRule
		Version string `json:"subscription_version"`
		Quota   uint64
		Added   uint64 `json:"added_bytes"`
		Reward  uint64 `json:"checkin_reward_bytes"`
		Options []struct {
			renewalPack
			Max int `json:"max_quantity"`
		} `json:"pack_options"`
	}
	read := func(want uint64) (subscription, checkinOffer) {
		t.Helper()
		raw, _ := user.call(t, "GET /portal/renewals", "", 200)
		var data struct {
			Subscriptions []subscription
			Checkin       checkinOffer
		}
		settlementCheck(t, json.Unmarshal(raw, &data))
		if len(data.Subscriptions) != 1 {
			t.Fatal(string(raw))
		}
		sub := data.Subscriptions[0]
		if sub.Quota != want || sub.Added != want-1000 || sub.Rule.PackBytes != 250 || sub.Rule.PackPrice != 90 ||
			len(sub.Options) != 2 || sub.Options[1].Max != 4 || sub.Options[1].Bytes != 500 || sub.Options[1].Price != 150 ||
			sub.Reward < 11 || sub.Reward > 19 {
			t.Fatal(string(raw))
		}
		return sub, data.Checkin
	}
	finish := func() {
		t.Helper()
		f.ack(t, "a")
		settlementCheck(t, f.commerceReconcile())
	}
	first, _ := read(1000)
	cmd.Action, cmd.Key, cmd.Version = "pack", identity.Random(), first.Rule.Version
	cmd.PackBytes, cmd.Quantity = new(uint64(500)), new(3)
	renewalPost(t, user, cmd, 422)
	cmd.SubscriptionVersion = first.Version
	for _, n := range []int{-1, 0, 5, 1000} {
		bad := cmd
		bad.Quantity = &n
		renewalPost(t, user, bad, 422)
	}
	wrong := cmd
	wrong.PackBytes = new(uint64(501))
	renewalPost(t, user, wrong, 422)
	order := func(c renewalCommand, want string) string {
		t.Helper()
		var resp struct {
			commerceOrder
			Grant renewalGrant
		}
		settlementCheck(t, json.Unmarshal(renewalPost(t, user, c, 200), &resp))
		if resp.Grant != (renewalGrant{UnitBytes: 500, UnitPrice: 150, Quantity: 3}) || resp.Charged != 450 || resp.State != want || resp.Expires != cmd.Expires {
			t.Fatalf("unexpected order %+v", resp)
		}
		return resp.ID
	}
	id := order(cmd, "pending")
	if order(cmd, "pending") != id {
		t.Fatal("duplicate debit")
	}
	wrong = cmd
	wrong.Quantity = new(1)
	renewalPost(t, user, wrong, 409)
	wrong = cmd
	wrong.PackBytes = new(uint64(250))
	renewalPost(t, user, wrong, 409)
	finish()
	next, today := read(2500)
	wrong = cmd
	wrong.SubscriptionVersion = next.Version
	renewalPost(t, user, wrong, 409)
	wrong = cmd
	wrong.Key = identity.Random()
	renewalPost(t, user, wrong, 409)
	claim := cmd
	claim.Action, claim.Key, claim.SubscriptionVersion = "checkin", today.Key, next.Version
	renewalPost(t, user, claim, 422)
	claim.PackBytes, claim.Quantity = nil, nil
	renewalPost(t, user, claim, 200)
	finish()
	sub, earned := read(2500 + next.Reward)
	if earned.GrantedBytes != next.Reward || earned.State != "completed" {
		t.Fatal("confirmed reward differs from preview")
	}
	cmd.Key, cmd.SubscriptionVersion = identity.Random(), sub.Version
	secondID := order(cmd, "pending")
	finish()
	after, _ := read(4000 + next.Reward)
	f.expect(t, commerceMaxCents-2100, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 4, "SELECT count(*) FROM commerce_orders")
	// Compensate the entire third batch, leaving the two settled batches
	// and the intervening check-in intact.
	failed := cmd
	failed.Key, failed.SubscriptionVersion = identity.Random(), after.Version
	failedID := order(failed, "pending")
	settlementCheck(t, f.cancel("admin", failedID))
	finish()
	if order(failed, "failed") != failedID {
		t.Fatal("lost compensated batch")
	}
	read(4000 + next.Reward)
	f.expect(t, commerceMaxCents-2100, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	post(`"auto":true`, 200)
	if order(cmd, "completed") != secondID || secondID == id {
		t.Fatal("wrong replay after settings changed")
	}
	settlementCheck(t, f.buy())
	finish()
	cur, err := current(f.db)
	settlementCheck(t, err)
	if cur.Catalog.Services[0].Limits.QuotaBytes != 1000 {
		t.Fatal("grant carried over to next term")
	}
}

func TestCheckinRewardDeadline(t *testing.T) {
	r := renewalRule{CheckinBytes: 10, CheckinMaxBytes: 100, CheckinEnd: "2028-02-29"}
	end := time.Date(2028, 2, 29, 16, 0, 0, 0, time.UTC)
	reward := r.checkinReward("user", "plan", end.Add(-time.Second))
	if reward < 10 || reward > 100 || reward != r.checkinReward("user", "plan", end.Add(-24*time.Hour)) || r.checkinReward("user", "plan", end) != 0 {
		t.Fatalf("reward range or Beijing cutoff violated: %d", reward)
	}
	r.PackMaxQuantity = 100
	if r.packLimit(renewalPack{Bytes: 1, Price: commerceMaxCents}, 1) != 1 || r.packLimit(renewalPack{Bytes: 500, Price: 1}, maxPackQuota-999) != 1 {
		t.Fatal("per-order price or quota limit ignored")
	}
}
