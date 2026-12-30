package control

import (
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const trafficGrantPath = "/commerce/renewals/grant"

func grantDraft(t *testing.T, f *directSite) trafficGrantRequest {
	t.Helper()
	raw, _ := f.admin.call(t, "GET "+trafficGrantPath+"?account="+f.user, "", 200)
	items := accessRead[[]trafficGrantTarget](t, raw)
	for _, item := range items {
		if item.Plan == f.plan {
			return trafficGrantRequest{Account: f.user, Plan: f.plan, Key: identity.Random(), Version: item.Version, CycleExpires: item.CycleExpires, Bytes: 151, Note: "管理员内部备注", Confirm: true}
		}
	}
	t.Fatal("missing target")
	return trafficGrantRequest{}
}

func TestCommerceAdminPackV24(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 3)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	sid, until, _ := f.sub(t)
	cmd := grantDraft(t, f)
	cmd.Plan = "" // auto-target the account's only active, capped subscription
	post := func(c trafficGrantRequest, status int) []byte {
		return inventoryPost(t, f.admin, trafficGrantPath, c, status)
	}
	inventoryPost(t, f.alice, trafficGrantPath, cmd, 401)
	invalid := cmd
	invalid.Bytes = 0
	post(invalid, 422)
	invalid = cmd
	invalid.Bytes = maxPackQuota
	post(invalid, 409)
	invalid = cmd
	invalid.Note = ""
	post(invalid, 422)
	invalid = cmd
	invalid.CycleExpires++
	post(invalid, 409)
	order := accessRead[commerceOrder](t, post(cmd, 200))
	if order.Charged != 0 || order.Kind != "admin_pack" || order.State != "pending" || order.Expires != until {
		t.Fatal(order)
	}
	d, e := active(f.db)
	settlementCheck(t, e)
	if d.Job.Actor != "admin" {
		t.Fatal(d.Job.Actor)
	}
	if replay := accessRead[commerceOrder](t, post(cmd, 200)); replay.ID != order.ID {
		t.Fatal("duplicate grant")
	}
	invalid = cmd
	invalid.Bytes++
	post(invalid, 409)
	f.finish(t)
	if replay := accessRead[commerceOrder](t, post(cmd, 200)); replay.State != "completed" {
		t.Fatal("lost committed grant")
	}
	cmd.Key = identity.Random()
	post(cmd, 409)
	if got := f.snapshotOf(t, sid).Limits.QuotaBytes; got != 1151 {
		t.Fatal("wrong quota", got)
	}
	raw, _ := f.admin.call(t, "GET /commerce/state", "", 200)
	if !strings.Contains(string(raw), cmd.Note) || !strings.Contains(string(raw), `"traffic_grants":true`) {
		t.Fatal("missing grant controls or note")
	}
	raw, _ = f.alice.call(t, "GET /portal/state", "", 200)
	if strings.Contains(string(raw), cmd.Note) {
		t.Fatal("admin note leaked")
	}
	cmd = grantDraft(t, f)
	order = accessRead[commerceOrder](t, post(cmd, 200))
	settlementCheck(t, f.cancel("admin", order.ID))
	f.finish(t)
	if replay := accessRead[commerceOrder](t, post(cmd, 200)); replay.State != "failed" {
		t.Fatal("lost failed grant")
	}
	if got := f.snapshotOf(t, sid).Limits.QuotaBytes; got != 1151 {
		t.Fatal("rollback changed quota", got)
	}
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='order' AND account=?", f.user)
	f.offer(t, "active", 3)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	cmd = grantDraft(t, f)
	invalid = cmd
	invalid.Plan = ""
	post(invalid, 409)
	post(cmd, 200)
	f.finish(t)
	if got := f.snapshotOf(t, sid).Limits.QuotaBytes; got != 1151 {
		t.Fatal("granted wrong subscription", got)
	}
}

func TestCommerceCyclicPackV24(t *testing.T) {
	f := newDirectSite(t, true)
	cur, e := current(f.db)
	settlementCheck(t, e)
	plan := commercePlan{Name: "Daily", Template: "tpl", Destination: "dest", Price: 100, Days: 30, Public: true, Limits: spec.ServiceLimits{QuotaBytes: 1000, Reset: "daily"}}
	offer := inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "offer", Revision: &cur.Revision, Plan: plan}, 200)
	f.plan = accessRead[commercePlan](t, offer).ID
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	sid, until, stamp := f.sub(t)
	settings := renewalSettings{Plan: f.plan, renewalRule: weightedRule()}
	settings.PackMaxQuantity = 100
	for i := 1; i <= 21; i++ {
		settings.Packs = append(settings.Packs, renewalPack{Bytes: uint64(i * 50), Price: int64(i)})
	}
	inventoryPost(t, f.admin, "/commerce/renewals", settings, 422)
	settings.Packs = settings.Packs[:20]
	inventoryPost(t, f.admin, "/commerce/renewals", settings, 200)
	type sub struct {
		Rule         renewalRule
		CycleExpires int64         `json:"cycle_expires"`
		Packs        []renewalPack `json:"pack_options"`
	}
	state := func() sub {
		b, _ := f.alice.call(t, "GET /portal/renewals", "", 200)
		return accessRead[struct{ Subscriptions []sub }](t, b).Subscriptions[0]
	}
	if len(state().Packs) != 0 {
		t.Fatal("incompatible node offered dated pack")
	}
	f.bonusNode(t, "a")
	s := state()
	if len(s.Packs) != 20 || s.CycleExpires != time.Now().UTC().Truncate(24*time.Hour).Add(24*time.Hour).Unix() {
		t.Fatal("wrong cycle or tier count", s)
	}
	cmd := renewalCommand{Action: "pack", Account: f.user, Plan: f.plan, Key: identity.Random(), SubscriptionVersion: stamp,
		renewalQuote: renewalQuote{Version: s.Rule.Version, Expires: until, CycleExpires: s.CycleExpires, PackBytes: new(uint64(1000)), Quantity: new(100)}}
	stale := cmd
	stale.CycleExpires--
	renewalPost(t, f.alice, stale, 409)
	o := accessRead[commerceOrder](t, renewalPost(t, f.alice, cmd, 200))
	if o.Charged != 2000 || o.Expires != until {
		t.Fatal("wrong total or expiry", o)
	}
	f.finish(t)
	svc := f.snapshotOf(t, sid)
	if svc.Limits.QuotaBytes != 1000 || svc.Limits.Bonus == nil || len(svc.Limits.Bonus.Grants) != 1 {
		t.Fatal("changed base or missed grant")
	}
	g := svc.Limits.Bonus.Grants[0]
	if g.Expires != s.CycleExpires || g.Bytes != 100000 {
		t.Fatal(g)
	}
	f.bonusNode(t, "a", spec.LimitUsage{ServiceID: sid, UsedBytes: 1099, Bonus: &spec.BonusReport{At: time.Now().Unix(), Grants: []spec.BonusUse{{ID: g.ID, Remaining: 99901}}}})
	body, _ := f.alice.call(t, "GET /portal/renewals", "", 200)
	history := accessRead[struct {
		Packs    []bonusHistory `json:"pack_history"`
		Checkins []bonusHistory `json:"checkin_history"`
	}](t, body)
	if len(history.Checkins) != 0 || len(history.Packs) != 1 || history.Packs[0].Bytes != 100000 || history.Packs[0].Remaining == nil || *history.Packs[0].Remaining != 99901 {
		t.Fatal("wrong meter", history)
	}
	_, _, cmd.SubscriptionVersion = f.sub(t)
	cmd.Key = identity.Random()
	o = accessRead[commerceOrder](t, renewalPost(t, f.alice, cmd, 200))
	settlementCheck(t, f.cancel("admin", o.ID))
	f.finish(t)
	f.expect(t, commerceMaxCents-2300, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	if !f.snapshotOf(t, sid).Limits.Bonus.Same(svc.Limits.Bonus) {
		t.Fatal("cancelled pack changed policy")
	}
	after, err := datedGrants(svc.Limits.Bonus, *svc.Limits, nil, time.Unix(s.CycleExpires, 0).UTC())
	settlementCheck(t, err)
	if after != nil {
		t.Fatal("paid pack renewed at cycle boundary")
	}
}

func TestCommerceSharedPackV24(t *testing.T) {
	f := bonusSharedFixture(t)
	first := grantDraft(t, f)
	got := accessRead[commerceOrder](t, inventoryPost(t, f.admin, trafficGrantPath, first, 200))
	if got.State != "completed" {
		t.Fatal(got)
	}
	sid, until, stamp := f.sub(t)
	inventoryPost(t, f.admin, "/commerce/renewals", renewalSettings{Plan: f.plan, renewalRule: renewalRule{PackBytes: 300, PackPrice: 11}}, 200)
	book, e := loadRenewalBook(f.db)
	settlementCheck(t, e)
	cmd := renewalCommand{Action: "pack", Key: identity.Random(), Account: f.user, Plan: f.plan, SubscriptionVersion: stamp, renewalQuote: renewalQuote{Expires: until, Version: book.Plans[f.plan].Version, CycleExpires: first.CycleExpires, PackBytes: new(uint64(300)), Quantity: new(1)}}
	renewalPost(t, f.alice, cmd, 200)
	renewalPost(t, f.alice, cmd, 200)
	rec, e := selfLoad(f.db, f.user)
	settlementCheck(t, e)
	source := rec.Sources[sid]
	if source.ExtraBytes != 0 || source.Grant.Limits.Bonus == nil || len(source.Grant.Limits.Bonus.Grants) != 2 {
		t.Fatal("double-counted shared allowance")
	}
	var total uint64
	for _, g := range source.Grant.Limits.Bonus.Grants {
		total += g.Bytes
		if g.Expires != first.CycleExpires {
			t.Fatal("not current cycle")
		}
	}
	if total != 451 {
		t.Fatal(total)
	}
	f.expect(t, commerceMaxCents-331, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
}
