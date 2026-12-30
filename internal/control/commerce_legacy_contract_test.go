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
