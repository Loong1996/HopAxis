package control

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (f *directSite) edit(t *testing.T, mode string) planEdit {
	t.Helper()
	cur, e := current(f.db)
	settlementCheck(t, e)
	p, e := read[commercePlan](f.db, "SELECT body FROM commerce_plans WHERE id=?", f.plan)
	settlementCheck(t, e)
	p.Binding = ""
	return planEdit{Key: identity.Random(), Mode: mode, Revision: cur.Revision, Plan: p}
}
func (f *directSite) planAPI() string { return "/commerce/plans/" + f.plan + "/" }
func (f *directSite) previewPlan(t *testing.T, in *planEdit) editPreview {
	t.Helper()
	v := accessRead[editPreview](t, inventoryPost(t, f.admin, f.planAPI()+"preview", *in, 200))
	if v.Proof == "" || v.Next.Revision != max(1, in.Plan.Revision)+1 {
		t.Fatal("incorrect preview")
	}
	in.Preview, in.Confirm, in.Ports, in.Impact = v.Proof, true, v.Ports, v.Impact
	return v
}
func (f *directSite) publishPlan(t *testing.T, in planEdit) planBatchSummary {
	t.Helper()
	summary := accessRead[planBatchSummary](t, inventoryPost(t, f.admin, f.planAPI()+"apply", in, 200))
	if summary.Version != max(1, in.Plan.Revision)+1 || summary.ID == "" {
		t.Fatal("incorrect edit receipt")
	}
	return summary
}
func (f *directSite) progress(t *testing.T, batch string) (planBatchSummary, []planReceipt) {
	t.Helper()
	raw, _ := f.admin.call(t, "GET "+f.planAPI()+"batches?batch="+batch, "", 200)
	s := accessRead[struct {
		Batch planBatchSummary
		Items []planReceipt
	}](t, raw)
	return s.Batch, s.Items
}
func (f *directSite) intervene(t *testing.T, batch string, row planReceipt, action string) {
	t.Helper()
	path := f.planAPI() + "batches/" + batch + "/"
	in := syncRequest{Account: row.Item.Account, Key: identity.Random(), Revision: row.Revision, Action: action}
	result := accessRead[struct {
		Preview string
		Ports   bool
	}](t, inventoryPost(t, f.admin, path+"preview", in, 200))
	in.Confirm, in.Preview, in.Ports = true, result.Preview, result.Ports
	inventoryPost(t, f.admin, path+"apply", in, 200)
	inventoryPost(t, f.admin, path+"apply", in, 200)
}
func (f *directSite) snapshotOf(t *testing.T, sid string) spec.Service {
	t.Helper()
	cur, e := current(f.db)
	settlementCheck(t, e)
	for _, v := range cur.Catalog.Services {
		if v.ID == sid {
			return v
		}
	}
	t.Fatal("no service")
	return spec.Service{}
}
func TestCommercePlanFutureAndSync(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 1)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	sid, expires, stamp := f.sub(t)
	initial := f.snapshotOf(t, sid)
	// Simulate a deployed, legacy subscription with no effective-resource key.
	_, e := f.db.Exec("DELETE FROM kv WHERE k=?", "commerce-effective/"+sid)
	settlementCheck(t, e)
	next := f.edit(t, "future")
	next.Plan.Limits.QuotaBytes = 3000
	next.Plan.Price = 130
	v := f.previewPlan(t, &next)
	if len(v.Items) != 1 || v.Items[0].State != "retained" || v.Items[0].Prior.Limits.QuotaBytes != 1000 || len(v.Items[0].Before) != 1 {
		t.Fatal("incomplete preview")
	}
	corrupt := next
	corrupt.Plan.Price = 900
	inventoryPost(t, f.admin, f.planAPI()+"apply", corrupt, 409)
	receipt := f.publishPlan(t, next)
	if f.publishPlan(t, next).ID != receipt.ID || receipt.Retained != 1 || receipt.Queued != 0 {
		t.Fatal("edit replay changed receipt")
	}
	if f.snapshotOf(t, sid).Limits.QuotaBytes != 1000 {
		t.Fatal("future-only rewrote old customer")
	}
	old := inventoryPurchase(f.user, f.plan, stamp)
	inventoryPost(t, f.alice, "/portal/action", old, 409)
	old.PlanVersion = &receipt.Version
	purchase := accessRead[commerceOrder](t, inventoryPost(t, f.alice, "/portal/action", old, 200))
	if purchase.Charged != 130 {
		t.Fatal("renewal did not use quoted price")
	}
	f.finish(t)
	sid2, expires2, stamp2 := f.sub(t)
	if sid2 != sid || expires2 != expires+86400 || stamp2 == stamp || f.snapshotOf(t, sid).Limits.QuotaBytes != 1000 {
		t.Fatal("renewal lost old contract")
	}
	next = f.edit(t, "sync")
	next.Plan.Limits.QuotaBytes = 4000
	next.Plan.Up = 9
	v = f.previewPlan(t, &next)
	if !v.Impact || len(v.Items) != 1 || v.Items[0].State != "queued" || v.Items[0].Prior.Version != 1 || v.Items[0].Prior.Limits.QuotaBytes != 1000 {
		t.Fatalf("wrong preview %+v", v.Items)
	}
	next.Impact = false
	inventoryPost(t, f.admin, f.planAPI()+"apply", next, 400)
	next.Impact = true
	receipt = f.publishPlan(t, next)
	if receipt.Queued != 1 {
		t.Fatal("missing sync queue")
	}
	settlementCheck(t, f.processPlanQueue())
	_, rows := f.progress(t, receipt.ID)
	if rows[0].Item.State != "pending" {
		t.Fatalf("wanted pending, got %+v", rows[0])
	}
	f.finish(t)
	settlementCheck(t, f.processPlanQueue())
	complete, rows := f.progress(t, receipt.ID)
	after := f.snapshotOf(t, sid)
	if complete.Completed != 1 || after.Limits.QuotaBytes != 4000 || after.UpMbps != 9 || after.Port != initial.Port || after.Limits.ExpiresAt != renewalExpiry(expires2) {
		t.Fatal("sync modified expiry or port")
	}
	f.expect(t, 230, "SELECT SUM(charged) FROM commerce_orders WHERE state='completed'")
	f.intervene(t, receipt.ID, rows[0], "restore")
	settlementCheck(t, f.processPlanQueue())
	f.finish(t)
	settlementCheck(t, f.processPlanQueue())
	complete, _ = f.progress(t, receipt.ID)
	if complete.Restored != 1 || f.snapshotOf(t, sid).Limits.QuotaBytes != 1000 {
		t.Fatal("compensation did not restore old resource contract")
	}
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	f.expectPlan(t, 1, 0, 0)
}

func TestCommercePlanStoppedSale(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 1)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	svc, end, stamp := f.sub(t)
	in := f.edit(t, "future")
	in.Plan.Sales = &planSales{Renew: true}
	f.previewPlan(t, &in)
	b := f.publishPlan(t, in)
	stranger, _ := f.bob.call(t, "GET /portal/state", "", 200)
	if strings.Contains(string(stranger), f.plan) {
		t.Fatal("new customer saw retired offer")
	}
	forged := inventoryPurchase(f.sponsor, f.plan, "0")
	forged.PlanVersion = &b.Version
	inventoryPost(t, f.bob, "/portal/action", forged, 409)
	inventoryPost(t, f.bob, "/pay/preview", checkoutRequest{Kind: "alipay", Account: f.sponsor, Plan: f.plan, Version: "0", Request: identity.Random()}, 409)
	buyer, _ := f.alice.call(t, "GET /portal/state", "", 200)
	if !strings.Contains(string(buyer), `"renew":true`) || !strings.Contains(string(buyer), `"show":true`) {
		t.Fatal("renewal missing")
	}
	inventoryPost(t, f.admin, "/commerce/renewals", renewalSettings{Plan: f.plan, renewalRule: renewalRule{Auto: true}}, 200)
	book, e := loadRenewalBook(f.db)
	settlementCheck(t, e)
	inventoryPost(t, f.alice, "/portal/renewals", renewalCommand{Account: f.user, Plan: f.plan, Action: "enable", renewalQuote: renewalQuote{Version: book.Plans[f.plan].Version, Expires: end}}, 200)
	settlementCheck(t, f.commerceRenewDue(t.Context(), func() time.Time { return time.Unix(end-120, 0) }))
	f.finish(t)
	nowID, newEnd, currentStamp := f.sub(t)
	if nowID != svc || newEnd != end+86400 || currentStamp == stamp {
		t.Fatal("renewal-only automatic purchase failed")
	}
	renewal := inventoryPurchase(f.user, f.plan, currentStamp)
	renewal.PlanVersion = &b.Version
	alt := renewal
	alt.Key = identity.Random()
	inventoryRace(t, "/portal/action", [2]webClient{f.alice, f.alice}, [2]any{renewal, alt})
	f.finish(t)
	nowID, end, currentStamp = f.sub(t)
	if nowID != svc || end != newEnd+86400 {
		t.Fatal("concurrent renewals created two periods")
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		expired, e := in.Plan.permission(tx, f.user, svc, end, end)
		if e == nil && (expired.Allowed || expired.Show) {
			t.Fatal("expired renewal should be hidden")
		}
		return e
	}))
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "stop", Account: f.user, ID: f.plan, SubscriptionVersion: currentStamp, Key: identity.Random()}, 200)
	f.finish(t)
	_, _, stamp = f.sub(t)
	renewal = inventoryPurchase(f.user, f.plan, stamp)
	renewal.PlanVersion = &b.Version
	inventoryPost(t, f.alice, "/portal/action", renewal, 409)
}

func TestCommercePlanSelfRightsAndReconnect(t *testing.T) {
	f := newDirectSite(t, true)
	f.offerSelf(t, 1, 1)
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "gift", Account: f.user, ID: f.plan, Key: identity.Random(), SubscriptionVersion: "0"}, 200)
	f.finish(t)
	sid, until, version := f.sub(t)
	_, e := f.db.Exec("DELETE FROM kv WHERE k=?", "commerce-origin/"+sid)
	settlementCheck(t, e)
	in := f.edit(t, "sync")
	in.Plan.Sales = &planSales{Renew: true, New: false}
	in.Plan.Self.Grant.TargetPorts = "443"
	in.Plan.Self.Grant.Limit = 1
	v := f.previewPlan(t, &in)
	if len(v.Items) != 1 || v.Items[0].State != "queued" {
		t.Fatalf("self grant preflight %+v", v.Items)
	}
	batch := f.publishPlan(t, in)
	// A fresh worker resumes a durable queue with no in-memory preview.
	f.portalAuth = portalAuthRuntime{}
	settlementCheck(t, f.processPlanQueue())
	b, rows := f.progress(t, batch.ID)
	if b.Completed != 1 || rows[0].Order == "" {
		t.Fatalf("self grant sync failed %+v", rows)
	}
	id, newUntil, stamp := f.sub(t)
	if id != sid || stamp == version || newUntil != until {
		t.Fatal("self sync changed ownership")
	}
	state, e := selfLoad(f.db, f.user)
	settlementCheck(t, e)
	if state.Sources[sid].Grant.Limit != 1 {
		t.Fatal("grant not synchronized")
	}
	buy := inventoryPurchase(f.user, f.plan, stamp)
	buy.PlanVersion = &batch.Version
	inventoryPost(t, f.alice, "/portal/action", buy, 404)
	in = f.edit(t, "future")
	in.Plan.Sales.GiftRenew = true
	f.previewPlan(t, &in)
	grant := f.publishPlan(t, in)
	buy.PlanVersion = &grant.Version
	inventoryPost(t, f.alice, "/portal/action", buy, 200)
	f.finish(t)
	cur, e := current(f.db)
	settlementCheck(t, e)
	if slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool { return v.ID == sid }) {
		t.Fatal("created a placeholder for a self grant")
	}
}

func TestCommercePlanFailureRecovery(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 2)
	for _, customer := range []struct {
		c  webClient
		id string
	}{{f.alice, f.user}, {f.bob, f.sponsor}} {
		inventoryPost(t, customer.c, "/portal/action", inventoryPurchase(customer.id, f.plan, "0"), 200)
		f.finish(t)
	}
	next := f.edit(t, "sync")
	next.Plan.Limits.QuotaBytes = 7000
	preview := f.previewPlan(t, &next)
	if len(preview.Items) != 2 {
		t.Fatal("missing subscribers")
	}
	batch := f.publishPlan(t, next)
	settlementCheck(t, f.processPlanQueue())
	d, e := active(f.db)
	settlementCheck(t, e)
	if d.Job.ID == "" {
		t.Fatal("no deploying task")
	}
	d.Deadline = time.Now().Add(-time.Second)
	settlementCheck(t, persist.Save(f.db, "deployment", d))
	settlementCheck(t, f.commerceReconcile())
	_, rows := f.progress(t, batch.ID)
	if rows[0].Item.State != "pending" || !strings.Contains(rows[0].Item.Detail, "确认") {
		t.Fatal("optimistic failure")
	}
	f.finish(t)
	settlementCheck(t, f.processPlanQueue())
	f.finish(t)
	settlementCheck(t, f.processPlanQueue())
	b, rows := f.progress(t, batch.ID)
	if b.Completed != 1 || b.Failed != 1 || rows[0].Item.State != "failed" {
		t.Fatalf("wrong per-account outcome %+v %+v", b, rows)
	}
	if f.snapshotOf(t, rows[0].Item.Service).Limits.QuotaBytes != 1000 {
		t.Fatal("old grant lost")
	}
	f.intervene(t, batch.ID, rows[0], "retry")
	settlementCheck(t, f.processPlanQueue())
	f.finish(t)
	settlementCheck(t, f.processPlanQueue())
	b, rows = f.progress(t, batch.ID)
	if b.Completed != 2 || b.Failed != 0 || rows[0].Attempts != 2 {
		t.Fatalf("retry failed %+v", rows)
	}
	f.expectPlan(t, 2, 0, 0)
}
