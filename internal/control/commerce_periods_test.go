package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func testPeriod(days int, price int64) commercePeriod {
	return commercePeriod{Days: days, Price: &price}
}

func TestCommercePeriodLimits(t *testing.T) {
	for _, p := range []commercePlan{
		{Days: 30, Periods: []commercePeriod{{Days: 1}}},
		{Days: 30, Periods: []commercePeriod{testPeriod(30, 1)}},
		{Days: 30, Periods: []commercePeriod{testPeriod(1, 1), testPeriod(1, 2)}},
		{Days: 30, Periods: []commercePeriod{testPeriod(0, 1)}},
		{Days: 30, Periods: []commercePeriod{testPeriod(3651, 1)}},
		{Days: 30, Periods: []commercePeriod{testPeriod(1, -1)}},
		{Days: 30, Periods: []commercePeriod{testPeriod(1, commerceMaxCents+1)}},
		{Days: 30, MaxQuantity: -1}, {Days: 30, MaxQuantity: 3651},
	} {
		if p.validatePeriods() == nil {
			t.Fatalf("accepted invalid periods %+v", p)
		}
	}
	p := commercePlan{Days: 30, Price: commerceMaxCents}
	if term, err := p.term(commerceSelection{}); err != nil || term.Quantity != 1 || term.Subtotal != commerceMaxCents || term.Days != 30 {
		t.Fatal(term, err)
	}
	selection := commerceSelection{PeriodDays: &p.Days, Quantity: new(2), UnitPrice: &p.Price}
	if _, err := p.term(selection); err == nil {
		t.Fatal("legacy plan allowed multiple periods")
	}
	p.MaxQuantity = 3650
	if _, err := p.term(selection); err == nil {
		t.Fatal("subtotal exceeded balance limit")
	}
}

func TestCommercePeriodPurchase(t *testing.T) {
	f := newSettlementSite(t)
	browser := testConsole(t, f.Server)
	admin := browser.login(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	plan := commercePlan{Name: "可选周期", Template: "tpl", Destination: "dest", Days: 30, Price: 1000, Public: true, Stock: 1,
		MaxQuantity: 4, Periods: []commercePeriod{testPeriod(1, 101), testPeriod(90, 2599), testPeriod(3650, 1)}}
	offer, err := json.Marshal(commerceCommand{Action: "offer", Revision: &cur.Revision, Plan: plan})
	settlementCheck(t, err)
	b, _ := admin.call(t, "POST /commerce/action", string(offer), 200)
	settlementCheck(t, json.Unmarshal(b, &plan))
	w := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(w, f.user))
	browser.cookie = w.Result().Cookies()[0]
	var coupon string
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		code, e := commerceMakeCode(tx, commerceCode{Kind: "discount", Amount: 5000, Remaining: 1, Expires: time.Now().Unix() + 600})
		if e == nil {
			coupon = code.(map[string]string)["code"]
		}
		return e
	}))
	cmd := map[string]any{"action": "purchase", "account": f.user, "id": plan.ID, "key": identity.Random(), "subscription_version": "0", "coupon": coupon}
	post := func(days, qty, price, status int) commerceOrder {
		t.Helper()
		cmd["period_days"], cmd["quantity"], cmd["unit_price"] = days, qty, price
		raw, err := json.Marshal(cmd)
		settlementCheck(t, err)
		body, _ := browser.call(t, "POST /portal/action", string(raw), status)
		var o commerceOrder
		if status == 200 {
			settlementCheck(t, json.Unmarshal(body, &o))
		}
		return o
	}
	post(1, 0, 101, 422)
	post(1, 5, 101, 422)
	post(1, -1, 101, 422)
	post(1, 3, 100, 409)
	post(7, 1, 101, 422)
	post(3650, 3, 1, 422)
	f.expect(t, 1, "SELECT remaining FROM commerce_codes")
	f.expect(t, 0, "SELECT count(*) FROM commerce_orders")
	// 303 fen less floor(303 * 50%) = 152. Rounding each unit would cost 153.
	first := post(1, 3, 101, 200)
	want := commerceTerm{PeriodDays: 1, Quantity: 3, UnitPrice: 101, Days: 3, Subtotal: 303}
	if first.Term == nil || *first.Term != want || first.Charged != 152 || first.Expires-first.Created != 3*86400 {
		t.Fatalf("unexpected purchase %+v, term %+v", first, first.Term)
	}
	post(1, 2, 101, 409)
	post(90, 3, 2599, 409)
	post(1, 3, 102, 409)
	post(1, 3, 101, 200)
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	replay := post(1, 3, 101, 200)
	if replay.ID != first.ID || replay.State != "completed" || replay.Term == nil || *replay.Term != want {
		t.Fatalf("bad replay %+v", replay)
	}
	f.expect(t, 0, "SELECT remaining FROM commerce_codes")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='order'")
	f.expect(t, commerceMaxCents-352, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 15, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	for _, client := range []struct {
		c    webClient
		path string
	}{{browser, "GET /portal/state"}, {admin, "GET /commerce/state"}} {
		raw, _ := client.c.call(t, client.path, "", 200)
		var state struct {
			Orders        []commerceOrder
			Subscriptions []struct{ Version string }
		}
		settlementCheck(t, json.Unmarshal(raw, &state))
		if len(state.Orders) != 1 || state.Orders[0].Term == nil || *state.Orders[0].Term != want || len(state.Subscriptions) != 1 {
			t.Fatal(string(raw))
		}
		cmd["subscription_version"] = state.Subscriptions[0].Version
	}
	// An active subscriber can extend at full stock. No second line is created.
	cmd["key"] = identity.Random()
	delete(cmd, "coupon")
	second := post(90, 2, 2599, 200)
	if second.Expires != first.Expires+180*86400 || second.Charged != 5198 {
		t.Fatal(second)
	}
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
	f.expect(t, second.Expires, "SELECT expires FROM commerce_subscriptions WHERE account=?", f.user)
	cmd["key"] = identity.Random()
	post(90, 2, 2599, 409)
}

func TestCommercePeriodRefund(t *testing.T) {
	f := newSettlementSite(t)
	buy := commercePurchase{Version: "0", Key: identity.Random(),
		commerceSelection: commerceSelection{PeriodDays: new(7), Quantity: new(3), UnitPrice: new(int64(300))}}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		p, err := commerceOffer(tx, commercePlan{Name: "按周", Template: "tpl", Destination: "dest", Public: true,
			Days: 30, Price: 1000, MaxQuantity: 3, Periods: []commercePeriod{testPeriod(7, 300)}})
		if err != nil {
			return err
		}
		buy.Plan = p.(commercePlan).ID
		code, err := commerceMakeCode(tx, commerceCode{Kind: "discount", Amount: 2000, Remaining: 1, Expires: time.Now().Unix() + 600})
		if err != nil {
			return err
		}
		buy.Coupon = code.(map[string]string)["code"]
		return nil
	}))
	purchase := func() commerceOrder {
		t.Helper()
		var order any
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			var err error
			order, err = commercePurchaseTx(tx, f.user, buy, "purchase")
			return err
		}))
		return order.(commerceOrder)
	}
	pending := purchase()
	if pending.Charged != 720 {
		t.Fatal(pending)
	}
	settlementCheck(t, f.cancel("admin", pending.ID))
	f.ack(t, "ix")
	for range 2 {
		settlementCheck(t, f.commerceReconcile())
	}
	if replay := purchase(); replay.State != "failed" || replay.Term == nil || *replay.Term != *pending.Term {
		t.Fatal("failed order was not replayed", replay)
	}
	f.expect(t, commerceMaxCents-200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 1, "SELECT remaining FROM commerce_codes")
	f.expect(t, 0, "SELECT count(*) FROM commerce_code_uses")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='refund' AND delta=720")
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions")
	f.expect(t, 0, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
}

func TestCommercePeriodLegacyReplay(t *testing.T) {
	f := newSettlementSite(t)
	buy := commercePurchase{Key: identity.Random(), Version: "0", Plan: f.plan}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		result, err := commercePurchaseTx(tx, f.user, buy, "purchase")
		if err != nil {
			return err
		}
		o := result.(commerceOrder)
		if o.Charged != 1000 || o.Expires-o.Created != 30*86400 {
			t.Fatal(o)
		}
		// Pre-upgrade orders have a legacy digest and no term snapshot.
		_, err = tx.Exec("DELETE FROM kv WHERE k=?", "commerce-term/"+o.ID)
		return err
	}))
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		result, err := commercePurchaseTx(tx, f.user, buy, "purchase")
		if err != nil {
			return err
		}
		if result.(commerceOrder).Term != nil {
			t.Fatal("invented a historical price")
		}
		return nil
	}))
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE digest=?", identity.Hash(f.plan+"/0/"))
}
