package control

import (
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func weightedRule() renewalRule {
	return renewalRule{CheckinTiers: []checkinTier{{Min: 1, Max: 1, Weight: 0}, {Min: 100, Max: 200, Weight: 3}, {Min: 300, Max: 300, Weight: 1}}, CheckinValidity: "months", CheckinMonths: 1}
}
func TestCommerceWeightedBoundary(t *testing.T) {
	r := weightedRule()
	settlementCheck(t, r.validateReward(1000))
	if r.pickWeighted(0, 0) != 100 || r.pickWeighted(2, 100) != 200 || r.pickWeighted(3, 99) != 300 || r.pickWeighted(4, 101) != 100 {
		t.Fatal("incorrect weighted endpoints")
	}
	wrong := r
	wrong.CheckinTiers = slices.Clone(r.CheckinTiers)
	for i := range wrong.CheckinTiers {
		wrong.CheckinTiers[i].Weight = 0
	}
	if wrong.validateReward(1000) == nil {
		t.Fatal("all-zero weights accepted")
	}
	wrong = r
	wrong.CheckinMonths = 13
	if wrong.validateReward(1000) == nil {
		t.Fatal("oversized award window")
	}
	wrong = r
	wrong.CheckinBytes = 10
	if wrong.validateReward(1000) == nil {
		t.Fatal("mixed reward policy")
	}
	wrong = r
	wrong.CheckinStart = "2027-02-29"
	if wrong.validateReward(1000) == nil {
		t.Fatal("invalid calendar date")
	}
	at := time.Date(2028, 1, 31, 15, 59, 59, 0, time.UTC)
	r.CheckinStart = "2028-01-31"
	r.CheckinEnd = "2028-01-31"
	z := r.checkinReward("alice", "plan-a", at)
	if z < 100 || z != r.checkinReward("alice", "plan-b", at) || r.checkinReward("alice", "plan-a", at.Add(time.Second)) != 0 {
		t.Fatal("reroll or time-zone error")
	}
	if clampedMonth(at, 1) != time.Date(2028, 2, 29, 15, 59, 59, 0, time.UTC) {
		t.Fatal("independent expiry does not clamp to leap day")
	}
	cycle := renewalRule{CheckinValidity: "cycle"}
	daily := spec.ServiceLimits{QuotaBytes: 1000, Reset: "daily"}
	if got := cycle.grantExpiry(daily, at.Add(7*24*time.Hour).Unix(), at); got != time.Date(2028, 2, 1, 0, 0, 0, 0, time.UTC).Unix() {
		t.Fatal("daily boundary")
	}
	monthly := spec.ServiceLimits{QuotaBytes: 1000, Reset: "monthly", ResetDay: 31}
	if got := cycle.grantExpiry(monthly, at.AddDate(0, 3, 0).Unix(), at); got != time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC).Unix() {
		t.Fatal("clamped cycle day")
	}
	if got := cycle.grantExpiry(monthly, at.Add(time.Minute).Unix(), at); got != at.Add(time.Minute).Unix() {
		t.Fatal("cycle grant outlived subscription")
	}
}
func (f *directSite) bonusNode(t *testing.T, id string, usage ...spec.LimitUsage) {
	t.Helper()
	a, e := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", id)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	st := spec.NodeStatus{ID: id, Revision: a.Revision, Drivers: []string{"native", "limits-v1", spec.SharedFeature, spec.SelfTargetFeature, spec.BonusFeature}}
	if len(usage) > 0 {
		st.Limits = &spec.LimitReport{Entries: usage}
	}
	_, e = f.exchange(f.peers[id], spec.Report{Status: st, Applied: a.Generation, Operation: a.Operation})
	settlementCheck(t, e)
}
func (f *directSite) nextClaim(t *testing.T, plan string, want bool) renewalCommand {
	t.Helper()
	body, _ := f.alice.call(t, "GET /portal/renewals", "", 200)
	data := accessRead[struct {
		Checkin       checkinOffer
		Subscriptions []struct {
			Plan                string
			Until               int64  `json:"expires"`
			Allowed             bool   `json:"checkin_allowed"`
			SubscriptionVersion string `json:"subscription_version"`
			Reward              uint64 `json:"checkin_reward_bytes"`
			Rule                renewalRule
		}
	}](t, body)
	for _, v := range data.Subscriptions {
		if v.Plan == plan {
			if v.Allowed != want || len(v.Rule.CheckinTiers) > 0 && v.Reward != 0 {
				t.Fatalf("wrong eligibility or disclosed draw %s", body)
			}
			return renewalCommand{Account: f.user, Plan: plan, Key: data.Checkin.Key, Action: "checkin", SubscriptionVersion: v.SubscriptionVersion, renewalQuote: renewalQuote{Expires: v.Until, Version: v.Rule.Version}}
		}
	}
	t.Fatal("missing subscription")
	return renewalCommand{}
}

func TestCommerceWeightedConcurrentPlans(t *testing.T) {
	f := newDirectSite(t, true)
	var ids []string
	for range 2 {
		f.offer(t, "active", 2)
		inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
		f.finish(t)
		ids = append(ids, f.plan)
		inventoryPost(t, f.admin, "/commerce/renewals", renewalSettings{Plan: f.plan, renewalRule: weightedRule()}, 200)
	}
	// The old Node keeps enforcing the existing limit. The new operation must
	// not silently degrade to an unrestricted grant.
	unavailable := f.nextClaim(t, ids[0], false)
	renewalPost(t, f.alice, unavailable, 409)
	f.bonusNode(t, "a")
	a := f.nextClaim(t, ids[0], true)
	b := f.nextClaim(t, ids[1], true)
	if a.Key != b.Key || a.Key == "" || a.Key != f.nextClaim(t, ids[0], true).Key {
		t.Fatal("refresh or plan switch changed the account slot")
	}
	winner := inventoryRace(t, "/portal/renewals", [2]webClient{f.alice, f.alice}, [2]any{a, b})
	cmd := []renewalCommand{a, b}[winner]
	f.plan = cmd.Plan
	f.finish(t)
	f.bonusNode(t, "a")
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='checkin'")
	f.nextClaim(t, ids[0], false)
	f.nextClaim(t, ids[1], false)
	order := accessRead[commerceOrder](t, renewalPost(t, f.alice, cmd, 200))
	if order.State != "completed" {
		t.Fatal("replay lost committed result")
	}
	sid, until, stamp := f.sub(t)
	svc := f.snapshotOf(t, sid)
	if svc.Limits.Bonus == nil || len(svc.Limits.Bonus.Grants) != 1 || svc.Limits.QuotaBytes != 1000 {
		t.Fatal("bonus minted into renewable base")
	}
	credit := svc.Limits.Bonus.Grants[0]
	if credit.Bytes < 100 || credit.Expires <= until {
		t.Fatal("independent expiry lost")
	}
	report := &spec.BonusReport{At: time.Now().Unix(), Grants: []spec.BonusUse{{ID: credit.ID, Remaining: credit.Bytes - 22}}}
	f.bonusNode(t, "a", spec.LimitUsage{ServiceID: sid, UsedBytes: 1022, Bonus: report})
	body, _ := f.alice.call(t, "GET /portal/renewals", "", 200)
	h := accessRead[struct {
		Items []bonusHistory `json:"checkin_history"`
	}](t, body)
	if len(h.Items) != 1 || h.Items[0].Remaining == nil || *h.Items[0].Remaining != credit.Bytes-22 || h.Items[0].Expires != credit.Expires {
		t.Fatalf("history did not use actual Node report %+v", h.Items)
	}
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, stamp), 200)
	f.finish(t)
	svc = f.snapshotOf(t, sid)
	if svc.Limits.Bonus == nil || svc.Limits.Bonus.Grants[0] != credit {
		t.Fatal("renewal cleared or duplicated independent grant")
	}
	_, extended, stamp := f.sub(t)
	if extended != until+86400 {
		t.Fatal("bonus shifted renewal term")
	}
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "stop", Account: f.user, ID: f.plan, Key: identity.Random(), SubscriptionVersion: stamp}, 200)
	f.finish(t)
	f.nextClaim(t, ids[1-winner], false)
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='checkin'")
}

func bonusSharedFixture(t *testing.T) *directSite {
	t.Helper()
	f := newDirectSite(t, true)
	cur, e := current(f.db)
	settlementCheck(t, e)
	c := cur.Catalog
	c.Templates[0].Meter = true
	submit(t, f.Server, c, cur.Revision)
	for _, id := range []string{"a", "ix"} {
		f.bonusNode(t, id)
	}
	f.offerSelf(t, 1, 1)
	in := f.edit(t, "future")
	in.Plan.Limits = spec.ServiceLimits{QuotaBytes: 1048576, Reset: "daily"}
	f.previewPlan(t, &in)
	version := f.publishPlan(t, in)
	purchase := inventoryPurchase(f.user, f.plan, "0")
	purchase.PlanVersion = &version.Version
	inventoryPost(t, f.alice, "/portal/action", purchase, 200)
	f.finish(t)
	for _, id := range []string{"a", "ix"} {
		f.bonusNode(t, id)
	}
	return f
}
func TestCommerceWeightedSelf(t *testing.T) {
	f := bonusSharedFixture(t)
	inventoryPost(t, f.admin, "/commerce/renewals", renewalSettings{Plan: f.plan, renewalRule: weightedRule()}, 200)
	cmd := f.nextClaim(t, f.plan, true)
	raw := renewalPost(t, f.alice, cmd, 200)
	o := accessRead[commerceOrder](t, raw)
	if o.State != "completed" {
		t.Fatal("idle grant did not settle")
	}
	var locked renewalGrant
	settlementCheck(t, persist.Load(f.db, "commerce-grant/"+o.ID, &locked))
	id, _, stamp := f.sub(t)
	state, e := selfLoad(f.db, f.user)
	settlementCheck(t, e)
	src := state.Sources[id]
	if locked.Bonus == nil || src.ExtraBytes != 0 || src.Grant.Limits.Bonus == nil || src.Grant.Limits.Bonus.Grants[0] != *locked.Bonus {
		t.Fatal("shared transfer incorrect")
	}
	purchase := inventoryPurchase(f.user, f.plan, stamp)
	purchase.PlanVersion = new(int64(2))
	inventoryPost(t, f.alice, "/portal/action", purchase, 200)
	state, e = selfLoad(f.db, f.user)
	settlementCheck(t, e)
	if !state.Sources[id].Grant.Limits.Bonus.Same(src.Grant.Limits.Bonus) {
		t.Fatal("shared renewal changed monthly credits")
	}
	f.expectPlan(t, 1, 0, 0)
}
