package control

import (
	"encoding/json"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// The original v2.2.0 plan had no revision. Its first edit must still
// reject an old purchase or gift form that lacks a plan version entirely.
func TestCommercePlanVersionlessSafety(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 2)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	sid, _, stamp := f.sub(t)
	update := f.edit(t, "future")
	update.Plan.Revision = 0
	currentPlan, e := read[commercePlan](f.db, "SELECT body FROM commerce_plans WHERE id=?", f.plan)
	settlementCheck(t, e)
	currentPlan.Revision = 0
	raw, e := json.Marshal(currentPlan)
	settlementCheck(t, e)
	_, e = f.db.Exec("UPDATE commerce_plans SET body=? WHERE id=?", raw, f.plan)
	settlementCheck(t, e)
	_, e = f.db.Exec("DELETE FROM kv WHERE k=?", "commerce-effective/"+sid)
	settlementCheck(t, e)
	update.Plan.Price = 147
	update.Plan.Up = 13
	preview := accessRead[editPreview](t, inventoryPost(t, f.admin, f.planAPI()+"preview", update, 200))
	update.Preview, update.Confirm, update.Ports, update.Impact = preview.Proof, true, preview.Ports, preview.Impact
	applied := accessRead[planBatchSummary](t, inventoryPost(t, f.admin, f.planAPI()+"apply", update, 200))
	old := inventoryPurchase(f.user, f.plan, stamp)
	inventoryPost(t, f.alice, "/portal/action", old, 409)
	old.Action = "gift"
	inventoryPost(t, f.admin, "/commerce/action", old, 409)
	old.Action = "purchase"
	old.PlanVersion = &applied.Version
	now := accessRead[commerceOrder](t, inventoryPost(t, f.alice, "/portal/action", old, 200))
	if now.Charged != 147 || applied.Version != 2 {
		t.Fatal("new price did not require a fresh version", now.Charged, applied.Version)
	}
	f.finish(t)
	var effective commercePlan
	settlementCheck(t, persist.Load(f.db, "commerce-effective/"+sid, &effective))
	if effective.Up != currentPlan.Up || effective.contract().Version != 1 {
		t.Fatal("lost original resource version", effective.contract())
	}
}

// A partial legacy plan still labels old orders but has no authority to sell
// new subscriptions, even when the table row is public and enabled.
func TestCommercePlanLegacyLabel(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 2)
	p, err := read[commercePlan](f.db, "SELECT body FROM commerce_plans WHERE id=?", f.plan)
	settlementCheck(t, err)
	p.ID = ""
	p.Name = "Archived service"
	raw, err := json.Marshal(p)
	settlementCheck(t, err)
	_, err = f.db.Exec("UPDATE commerce_plans SET body=? WHERE id=?", raw, f.plan)
	settlementCheck(t, err)
	reply, _ := f.alice.call(t, "GET /portal/state", "", 200)
	data := accessRead[struct {
		Plans []struct {
			ID       string
			Body     commercePlan
			Valid    bool
			Purchase planPermission
		}
	}](t, reply)
	found := false
	for _, v := range data.Plans {
		if v.ID != f.plan {
			continue
		}
		found = true
		if v.Valid || v.Purchase.Allowed || v.Purchase.Show || v.Body.Name != p.Name || v.Body.Template != "" || v.Body.Destination != "" || v.Body.Binding != "" || v.Body.Public || v.Body.Self != nil {
			t.Fatal("legacy label exposed a purchasable product or internal resources")
		}
	}
	if !found {
		t.Fatal("lost historical plan label")
	}
	buy := inventoryPurchase(f.user, f.plan, "0")
	inventoryPost(t, f.alice, "/portal/action", buy, 404)
	buy.Action = "gift"
	inventoryPost(t, f.admin, "/commerce/action", buy, 404)
	online := checkoutRequest{Kind: "alipay", Account: f.user, Plan: f.plan, Version: "0", Request: buy.Key}
	inventoryPost(t, f.alice, "/pay/preview", online, 404)
	f.expect(t, 0, "SELECT count(*) FROM commerce_orders")
	f.expect(t, 0, "SELECT count(*) FROM pay_orders")
}

// Simulate a restored legacy display row containing another live product's
// data. Never let its still-valid embedded ID select the other offer.
func TestCommercePlanWrongRowIdentity(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 2)
	archived := f.plan
	f.offer(t, "active", 2)
	body, e := read[commercePlan](f.db, "SELECT body FROM commerce_plans WHERE id=?", f.plan)
	settlementCheck(t, e)
	raw, e := json.Marshal(body)
	settlementCheck(t, e)
	_, e = f.db.Exec("UPDATE commerce_plans SET body=? WHERE id=?", raw, archived)
	settlementCheck(t, e)
	buy := inventoryPurchase(f.user, archived, "0")
	inventoryPost(t, f.alice, "/portal/action", buy, 404)
	buy.Action = "gift"
	inventoryPost(t, f.admin, "/commerce/action", buy, 404)
	online := checkoutRequest{Kind: "alipay", Account: f.user, Plan: archived, Version: "0", Request: buy.Key}
	inventoryPost(t, f.alice, "/pay/preview", online, 404)
	f.expect(t, 0, "SELECT count(*) FROM commerce_orders")
	f.expect(t, 0, "SELECT count(*) FROM pay_orders")
	reply, _ := f.alice.call(t, "GET /portal/state", "", 200)
	var view struct {
		Plans []struct {
			ID       string
			Valid    bool
			Purchase planPermission
		}
	}
	settlementCheck(t, json.Unmarshal(reply, &view))
	seen := map[string]bool{}
	for _, pl := range view.Plans {
		if pl.ID == archived && (pl.Valid || pl.Purchase.Allowed || pl.Purchase.Show) {
			t.Fatal("cross-product offer visible")
		}
		if pl.ID == f.plan && (!pl.Valid || !pl.Purchase.Allowed) {
			t.Fatal("unrelated current offer lost")
		}
		seen[pl.ID] = true
	}
	if !seen[f.plan] || !seen[archived] {
		t.Fatal("missing row identity")
	}
}
