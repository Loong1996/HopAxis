package control

import (
	"encoding/json"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Runs unchanged on all three supported stores. Exercise the production
// projections instead of issuing test-specific SQL against a remote driver.
func TestInventoryDatabaseLifecycle(t *testing.T) {
	f := inventoryFromSite(t, newSettlementSite(t))
	f.offer(t, "sold", 1)
	buy := inventoryPurchase(f.user, f.plan, "0")
	wallet := func() int64 {
		body, _ := f.alice.call(t, "GET /portal/state", "", 200)
		var data struct{ Accounts []struct{ Cents int64 } }
		if err := json.Unmarshal(body, &data); err != nil || len(data.Accounts) != 1 {
			t.Fatal("missing portal wallet")
		}
		return data.Accounts[0].Cents
	}
	before := wallet()
	inventoryPost(t, f.alice, "/portal/action", buy, 200)
	f.expectPlan(t, 0, 1, 0)
	if wallet() != before-100 {
		t.Fatal("wallet reservation")
	}
	f.expire(t, "ix")
	f.ack(t, "ix")
	f.expectPlan(t, 0, 0, 1)
	if wallet() != before {
		t.Fatal("refund")
	}
	buy.Key = identity.Random()
	inventoryPost(t, f.alice, "/portal/action", buy, 200)
	f.ack(t, "ix")
	f.ack(t, "a")
	f.expectPlan(t, 1, 0, 0)
	if wallet() != before-100 {
		t.Fatal("settlement")
	}
	for _, kind := range []string{"orders", "ledger"} {
		q := portalLedgerRequest{portalLedgerFilter: portalLedgerFilter{Account: f.user, Type: kind}}
		result := portalLedgerRead(t, f.alice, q, 200)
		if result.Summary == nil || len(result.Items) < 2 || result.Summary.Count != int64(len(result.Items)) {
			t.Fatalf("incomplete %s summary: %+v", kind, result.Summary)
		}
		if kind == "orders" && (result.Summary.Completed != 100 || result.Summary.Pending != 0) ||
			kind == "ledger" && result.Summary.Income-result.Summary.Expense != wallet() {
			t.Fatalf("incorrect %s accounting: %+v", kind, result.Summary)
		}
		q.Session, q.Cursor, q.Export = result.Session, result.First, true
		export := portalLedgerRead(t, f.alice, q, 200)
		if len(export.Items) != len(result.Items) {
			t.Fatal("redacted export omitted records")
		}
		portalLedgerRead(t, f.bob, q, 401)
	}
	add := commerceCommand{Action: "restock", ID: f.plan, Key: identity.Random(), Amount: 2, ExpectedStock: new(1)}
	for range 2 {
		inventoryPost(t, f.admin, "/commerce/action", add, 200)
	}
	f.expectPlan(t, 1, 0, 2)
}
