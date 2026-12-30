package control

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func rejectSelfAssignment(t *testing.T, f *inventorySite) {
	t.Helper()
	d, err := active(f.db)
	settlementCheck(t, err)
	if d.Job.Status != "pending" || d.Job.Completed >= len(d.Job.Nodes) {
		t.Fatal("missing Node deployment", d.Job.Status)
	}
	id := d.Job.Nodes[d.Job.Completed]
	a, err := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", id)
	settlementCheck(t, err)
	_, err = f.exchange(f.peers[id], spec.Report{
		Status:   spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1", spec.SelfTargetFeature, spec.SharedFeature, "transport-v1", spec.RestartFeature}},
		Rejected: a.Generation, Operation: a.Operation})
	settlementCheck(t, err)
	review, err := active(f.db)
	settlementCheck(t, err)
	if review.Job.Status != "rolling_back" {
		t.Fatal("missing rollback", review.Job.Status)
	}
	productAck(t, f)
}

func TestSelfProductRejectedRenewalRefund(t *testing.T) {
	f, p := productSite(t)
	sid, version := productPurchase(t, f, f.user, f.alice)
	service := productCreate(t, f, sid, 0)
	before, policy := selfCurrent(t, f)
	wallet := commerceMaxCents - 200 - p.Price
	f.expect(t, wallet, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	renew := inventoryPurchase(f.user, f.plan, version)
	request := func() commerceOrder {
		var value commerceOrder
		settlementCheck(t, json.Unmarshal(inventoryPost(t, f.alice, "/portal/action", renew, 200), &value))
		return value
	}
	pending := request()
	reservations, err := loadSelfInventory(f.db)
	settlementCheck(t, err)
	if pending.State != "pending" || pending.Service != "" || reservations.Pending[pending.ID].Service != sid {
		t.Fatal("unexpected order state, reservation or private source exposed to buyer", pending.State)
	}
	f.expect(t, wallet-p.Price, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	original, rec := selfCurrent(t, f)
	if !reflect.DeepEqual(policy.Sources[sid], rec.Sources[sid]) || !reflect.DeepEqual(original.Plan.Listeners, before.Plan.Listeners) {
		t.Fatal("pending order applied before Node ACK")
	}
	rejectSelfAssignment(t, f)
	for range 2 {
		settlementCheck(t, f.commerceReconcile())
		failed := request()
		if failed.ID != pending.ID || failed.State != "failed" {
			t.Fatal("failed order replayed", failed.State)
		}
		f.expect(t, wallet, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	}
	after, rec := selfCurrent(t, f)
	if !reflect.DeepEqual(policy.Sources[sid], rec.Sources[sid]) || !reflect.DeepEqual(after.Plan.SelfHolds, before.Plan.SelfHolds) ||
		!reflect.DeepEqual(after.Plan.Listeners, before.Plan.Listeners) || after.Catalog.Services[0].ID != service {
		t.Fatal("refund changed the existing entitlement, listener or reservation")
	}
	inventory, err := loadSelfInventory(f.db)
	settlementCheck(t, err)
	if len(inventory.Active) != 1 || len(inventory.Pending) != 0 {
		t.Fatal("residual inventory after refund")
	}
	f.expectPlan(t, 1, 0, 0)
}

func TestSelfProductAutomaticRenewalAndPack(t *testing.T) {
	const base = 100 << 20
	const pack = 5 << 20
	f, p := productSiteWithQuota(t, base)
	sid, _ := productPurchase(t, f, f.user, f.alice)
	id := productCreate(t, f, sid, 0)
	first, _ := selfCurrent(t, f)
	original := first.Catalog.Services[0]
	var expiry int64
	settlementCheck(t, f.db.QueryRow("SELECT expires FROM commerce_subscriptions WHERE account=?", f.user).Scan(&expiry))
	inventoryPost(t, f.admin, "/commerce/renewals", renewalSettings{Plan: f.plan, renewalRule: renewalRule{Auto: true, PackBytes: pack, PackPrice: 10}}, 200)
	book, err := loadRenewalBook(f.db)
	settlementCheck(t, err)
	cmd := renewalCommand{Action: "enable", Plan: f.plan, Account: f.user, renewalQuote: renewalQuote{Expires: expiry, Version: book.Plans[f.plan].Version}}
	renewalPost(t, f.alice, cmd, 200)
	cmd.Action, cmd.Key = "pack", identity.Random()
	renewalPost(t, f.alice, cmd, 200)
	productAck(t, f)
	renewalPost(t, f.alice, cmd, 200)
	withPack, rec := selfCurrent(t, f)
	if rec.source(sid).ExtraBytes != pack || withPack.Catalog.Services[0].GrantQuota.QuotaBytes != base+pack {
		t.Fatal("pack did not increase exactly one existing grant")
	}
	due := func() time.Time { return time.Unix(expiry-3600, 0) }
	for range 2 {
		settlementCheck(t, f.commerceRenewDue(t.Context(), due))
		productAck(t, f)
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='renew'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='pack'")
	f.expect(t, commerceMaxCents-200-2*p.Price-10, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	last, rec := selfCurrent(t, f)
	v := last.Catalog.Services[0]
	if v.ID != id || v.Port != original.Port || v.GrantQuota.PoolID != original.GrantQuota.PoolID || v.GrantQuota.ExpiresAt == original.GrantQuota.ExpiresAt ||
		v.GrantQuota.QuotaBytes != base || rec.source(sid).ExtraBytes != 0 || !reflect.DeepEqual(first.Plan.SelfHolds, last.Plan.SelfHolds) {
		t.Fatal("automatic renewal changed the source, port, reservation or retained a term-only pack")
	}
}

func TestSelfGrantRollbackRetainsOriginalDeadline(t *testing.T) {
	f, _ := productSite(t)
	g := testCustomerGrant()
	expires := time.Now().UTC().Add(35 * time.Minute).Truncate(time.Second)
	g.ExpiresAt = expires.Format(time.RFC3339)
	grant := func() {
		cmd := selfCommandAt(t, f, "grant")
		cmd.Grant = &g
		inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	}
	grant()
	productCreate(t, f, manualSelfSource, 21000)
	g.ExpiresAt = expires.Add(time.Hour).Format(time.RFC3339)
	grant()
	check := func() {
		t.Helper()
		wake, err := loadSelfDeadlines(f.db)
		settlementCheck(t, err)
		cur, rec := selfCurrent(t, f)
		if wake[f.user] != expires.Unix() || rec.Grant.ExpiresAt != expires.Format(time.RFC3339) || cur.Catalog.Services[0].Limits.ExpiresAt != rec.Grant.ExpiresAt {
			t.Fatal("unconfirmed extension superseded the original deadline")
		}
	}
	check()
	rejectSelfAssignment(t, f)
	check()
}

func managedExample(t *testing.T, f *inventorySite, source string, override selfManaged) selfCommand {
	t.Helper()
	cmd := selfCommandAt(t, f, "create")
	cmd.Name = "代建独立额度"
	cmd.Port = 21000
	cmd.Template = "tpl"
	cmd.Source = source
	cmd.DestinationMode = "custom"
	cmd.TargetHost = "45.244.171.3"
	cmd.TargetPort = 443
	cmd.Managed = &override
	return cmd
}

func TestSelfManagedCeilingsThroughRenewal(t *testing.T) {
	f, _ := productSiteWithQuota(t, 250<<20)
	sid, _ := productPurchase(t, f, f.user, f.alice)
	_, rec := selfCurrent(t, f)
	independent := time.Now().UTC().Add(72 * time.Hour).Format(time.RFC3339)
	overrides := selfManaged{Up: 16, Down: 4, Limits: &spec.ServiceLimits{
		ExpiresAt: independent, MaxIPs: 7, MaxConnections: 16, QuotaBytes: 80 << 20, Direction: "upload", MultiplierMilli: 1250}}
	cmd := managedExample(t, f, rec.source(sid).handle(f.user), overrides)
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	productAck(t, f)
	cur, rec := selfCurrent(t, f)
	initial := cur.Catalog.Services[0]
	if initial.Limits.ExpiresAt != rec.source(sid).Grant.ExpiresAt || initial.GrantQuota.QuotaBytes != 250<<20 || initial.SharedQuota.QuotaBytes != 80<<20 ||
		initial.UpMbps != 16 || initial.DownMbps != 4 || initial.SharedQuota.ExpiresAt != independent {
		t.Fatal("initial limits not intersected")
	}
	applySelfReset(t, f, selfReset{Scope: "rule", Rule: initial.ID, Reason: "单条授权周期调整"})
	cur, _ = selfCurrent(t, f)
	epoch := cur.Catalog.Services[0].SharedQuota.Epoch
	second := productCreate(t, f, sid, 21001)
	cur, _ = selfCurrent(t, f)
	if cur.Catalog.Services[0].UpMbps != 10 || cur.Catalog.Services[0].DownMbps != 4 {
		t.Fatal("split exceeded current shared budget")
	}
	pause := selfCommandAt(t, f, "stop")
	pause.ID = second
	inventoryPost(t, f.alice, "/portal/selfservice", pause, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if cur.Catalog.Services[0].UpMbps != 16 || cur.Catalog.Services[0].DownMbps != 4 {
		t.Fatal("old split permanently reduced admin ceiling")
	}
	productPurchase(t, f, f.user, f.alice)
	cur, rec = selfCurrent(t, f)
	v := cur.Catalog.Services[0]
	if v.GrantQuota.PoolID != initial.GrantQuota.PoolID || v.GrantQuota.ExpiresAt == initial.GrantQuota.ExpiresAt || v.GrantQuota.ExpiresAt != rec.source(sid).Grant.ExpiresAt ||
		v.Limits.ExpiresAt != independent || v.Limits.MaxConnections != 16 || v.Limits.MaxIPs != 7 || v.SharedQuota.Epoch != epoch || epoch == "" ||
		v.UpMbps != 16 || v.DownMbps != 4 || !reflect.DeepEqual(*v.Self.Override, overrides) {
		t.Fatal("managed and grant restrictions were not updated independently")
	}
	adminBody, _ := f.admin.call(t, "GET /selfservice?account="+f.user, "", 200)
	userBody, _ := f.alice.call(t, "GET /portal/selfservice", "", 200)
	for i, b := range [][]byte{adminBody, userBody} {
		var state struct {
			Rules []struct{ Managed *selfManaged }
		}
		settlementCheck(t, json.Unmarshal(b, &state))
		if (state.Rules[0].Managed != nil) != (i == 0) {
			t.Fatal("private limits exposed to the wrong session")
		}
	}
}

func TestSelfManagedIndependentExpiry(t *testing.T) {
	f := selfBatchSite(t)
	expiry := time.Now().UTC().Add(2200 * time.Millisecond)
	limits := selfManaged{Up: 4, Limits: &spec.ServiceLimits{ExpiresAt: expiry.Format(time.RFC3339Nano)}}
	cmd := managedExample(t, f, manualSelfSource, limits)
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	productAck(t, f)
	cur, _ := selfCurrent(t, f)
	v := cur.Catalog.Services[0]
	wake, err := loadSelfDeadlines(f.db)
	settlementCheck(t, err)
	if wake[f.user] != expiry.Unix() || v.Limits.ExpiresAt != limits.Limits.ExpiresAt {
		t.Fatal("independent deadline was not recorded")
	}
	time.Sleep(time.Until(expiry) + time.Millisecond)
	if _, err = selfLiveAccess(f.db, f.user, v.ID); err == nil {
		t.Fatal("live samples accessible after expiration")
	}
	settlementCheck(t, f.selfExpireDue(time.Now()))
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if !cur.Catalog.Services[0].Disabled || !slices.Contains(cur.Catalog.Services[0].Self.Stops, "expired") || len(cur.Plan.Listeners) > 0 {
		t.Fatal("expired listener still active")
	}
	cmd = selfCommandAt(t, f, "grant")
	g := testCustomerGrant()
	g.ExpiresAt = time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	cmd.Grant = &g
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if !cur.Catalog.Services[0].Disabled {
		t.Fatal("grant extension reopened independently expired rule")
	}
	limits.Limits.ExpiresAt = time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	cmd = managedExample(t, f, manualSelfSource, limits)
	cmd.Action, cmd.ID = "update", v.ID
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if !cur.Catalog.Services[0].Disabled {
		t.Fatal("editing an expired rule reopened it implicitly")
	}
	cmd = selfCommandAt(t, f, "start")
	cmd.ID = v.ID
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if cur.Catalog.Services[0].Disabled || len(cur.Plan.Listeners) == 0 {
		t.Fatal("explicit administrative restart failed")
	}
}
