package control

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func batchVoucher(f *inventorySite, count int) voucherRequest {
	return voucherRequest{Key: identity.Random(), Name: "December", Kind: "subscription", Plan: f.plan, PlanVersion: 1, PeriodDays: 1, Quantity: 1, Uses: 1, Count: count, Expires: time.Now().Add(time.Hour).Unix()}
}
func voucherIssue(t *testing.T, site *inventorySite, req voucherRequest) voucherReceipt {
	t.Helper()
	return accessRead[voucherReceipt](t, inventoryPost(t, site.admin, "/commerce/codes/issue", req, 200))
}
func voucherRedeem(account, code string) commerceCommand {
	return commerceCommand{Action: "redeem", Key: identity.Random(), Coupon: code, Account: account, SubscriptionVersion: "0"}
}
func voucherGet(t *testing.T, f *inventorySite, raw string) commerceCode {
	t.Helper()
	var found commerceCode
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		var e error
		found, _, e = findVoucher(tx, raw)
		return e
	}))
	return found
}

func TestCommerceVoucherBatch(t *testing.T) {
	f := newInventorySite(t)
	f.offer(t, "sold", 3)
	in := batchVoucher(f, 500)
	in.Quantity = 2
	first := voucherIssue(t, f, in)
	if first.Replayed || len(first.Codes) != 500 || first.Count != 500 || first.Policy.Term.Days != 2 || first.Policy.Term.Subtotal != 0 {
		t.Fatal("wrong batch")
	}
	if replay := voucherIssue(t, f, in); !replay.Replayed || replay.Policy.Batch != first.Policy.Batch || len(replay.Codes) != 0 {
		t.Fatal("reissued a secret")
	}
	duplicates := map[string]bool{}
	for _, raw := range first.Codes {
		if raw == "" || duplicates[raw] || !commerceKey.MatchString(raw) {
			t.Fatal("bad code")
		}
		duplicates[raw] = true
	}
	seen := map[string]bool{}
	next := ""
	for n := 0; n < 6; n++ {
		raw, _ := f.admin.call(t, "GET /commerce/codes?kind=subscription&state=active&batch="+first.Policy.Batch+"&before="+next, "", 200)
		page := accessRead[struct {
			Items  []voucherItem
			Before string
		}](t, raw)
		if len(page.Items) != 100 || strings.Contains(string(raw), first.Codes[0]) || strings.Contains(string(raw), identity.Hash(first.Codes[0])) {
			t.Fatal("invalid or leaking batch view")
		}
		for _, item := range page.Items {
			if seen[item.ID] || item.Policy.Batch != first.Policy.Batch || item.State != "active" || item.Kind != "subscription" {
				t.Fatal("incorrect filtering")
			}
			seen[item.ID] = true
		}
		next = page.Before
		if next == "" {
			break
		}
	}
	if len(seen) != 500 || next != "" {
		t.Fatal("unstable seek pagination")
	}
	in.Count = 1
	inventoryPost(t, f.admin, "/commerce/codes/issue", in, 409)
	in.Key = identity.Random()
	in.Count = 501
	inventoryPost(t, f.admin, "/commerce/codes/issue", in, 422)
	in.Count = 2
	in.Codes = []string{"FirstUnique2026", first.Codes[0]}
	inventoryPost(t, f.admin, "/commerce/codes/issue", in, 409)
	cnt := f.observedNumber(t, "SELECT count(*) FROM commerce_codes")
	if cnt != 500 {
		t.Fatal("partial batch committed")
	}
	in.Codes[1] = in.Codes[0]
	inventoryPost(t, f.admin, "/commerce/codes/issue", in, 422)
	in.Codes[1] = "=badformula123456"
	inventoryPost(t, f.admin, "/commerce/codes/issue", in, 422)
	in.Codes[1] = "-badformula123456"
	inventoryPost(t, f.admin, "/commerce/codes/issue", in, 422)
	in.Codes[1] = "SecondUnique2026"
	in.Starts = time.Now().Add(time.Minute).Unix()
	scheduled := voucherIssue(t, f, in)
	inventoryPost(t, f.alice, "/portal/action", voucherRedeem(f.user, scheduled.Codes[0]), 409)
	id := voucherGet(t, f, scheduled.Codes[0]).ID
	revoke := map[string]any{"ids": []string{id}, "key": identity.Random(), "confirm": true}
	inventoryPost(t, f.admin, "/commerce/codes/revoke", revoke, 200)
	inventoryPost(t, f.admin, "/commerce/codes/revoke", revoke, 200)
	revoke["ids"] = []string{voucherGet(t, f, scheduled.Codes[1]).ID}
	inventoryPost(t, f.admin, "/commerce/codes/revoke", revoke, 409)
	raw, _ := f.admin.call(t, "GET /commerce/codes?state=revoked&batch="+scheduled.Policy.Batch, "", 200)
	if !strings.Contains(string(raw), id) || strings.Contains(string(raw), scheduled.Codes[0]) {
		t.Fatal("revocation status")
	}
	if (commerceCode{Remaining: 1, Expires: 10}).status(voucherPolicy{}, 10) != "expired" {
		t.Fatal("inclusive cutoff")
	}
	t.Log("500 unique vouchers, five pages, secret replay withheld, custom collision rolled back, revocation durable")
}

func TestCommerceVoucherConcurrentUseAndCompensation(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 1)
	in := batchVoucher(f.inventorySite, 2)
	in.PeriodDays = 0
	in.Quantity = 0
	in.Days = 4
	issued := voucherIssue(t, f.inventorySite, in)
	a, b := voucherRedeem(f.user, issued.Codes[0]), voucherRedeem(f.sponsor, issued.Codes[0])
	req := map[string]any{"account": f.user, "coupon": a.Coupon}
	inventoryPost(t, f.bob, "/portal/codes/preview", req, 401)
	p := accessRead[voucherPreview](t, inventoryPost(t, f.alice, "/portal/codes/preview", req, 200))
	if p.Days != 4 || p.Version != "0" || p.Renewal {
		t.Fatal("invalid checkout preview")
	}
	winner := inventoryRace(t, "/portal/action", [2]webClient{f.alice, f.bob}, [2]any{a, b})
	f.expectPlan(t, 0, 1, 0)
	f.expire(t, "ix")
	f.ack(t, "ix")
	settlementCheck(t, f.commerceReconcile())
	f.expectPlan(t, 0, 0, 1)
	if voucherGet(t, f.inventorySite, a.Coupon).Remaining != 1 {
		t.Fatal("failed provisioning retained use")
	}
	if winner == 0 {
		result := accessRead[commerceOrder](t, inventoryPost(t, f.alice, "/portal/action", a, 200))
		if result.State != "failed" {
			t.Fatal("failed request was resubmitted")
		}
	}
	a.Key = identity.Random()
	order := accessRead[commerceOrder](t, inventoryPost(t, f.alice, "/portal/action", a, 200))
	if order.Kind != "redeem" || order.Charged != 0 || order.Term.Days != 4 {
		t.Fatal("wrong redemption")
	}
	f.finish(t)
	id, expires, stamp := f.sub(t)
	if id == "" || stamp == "0" || expires != order.Expires {
		t.Fatal("missing subscription")
	}
	a.Key = identity.Random()
	replay := accessRead[commerceOrder](t, inventoryPost(t, f.alice, "/portal/action", a, 200))
	if replay.State != "completed" || replay.ID != order.ID {
		t.Fatal("repeated redemption duplicated grant")
	}
	b.Key = identity.Random()
	inventoryPost(t, f.bob, "/portal/action", b, 409)
	b.Coupon = issued.Codes[1]
	inventoryPost(t, f.bob, "/portal/action", b, 409)
	if voucherGet(t, f.inventorySite, b.Coupon).Remaining != 1 {
		t.Fatal("stock rejection consumed a code")
	}
	a.Coupon = b.Coupon
	inventoryPost(t, f.alice, "/portal/action", a, 409)
	a.SubscriptionVersion = stamp
	inventoryPost(t, f.alice, "/portal/action", a, 200)
	f.finish(t)
	after, end, _ := f.sub(t)
	if after != id || end != expires+4*86400 {
		t.Fatal("renewal moved the subscription or failed to extend it")
	}
	f.expectPlan(t, 1, 0, 0)
	var origin string
	settlementCheck(t, persist.Load(f.db, "commerce-origin/"+id, &origin))
	if origin != "redeem" {
		t.Fatal("missing original entitlement kind")
	}
}

func TestCommerceVoucherGatesAndCredit(t *testing.T) {
	f := newDirectSite(t, true)
	f.offerSelf(t, 2, 1)
	cloud := f.inventorySite
	in := batchVoucher(cloud, 1)
	in.PeriodDays = 0
	in.Quantity = 0
	in.Days = 31
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		plan, err := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", f.plan)
		if err != nil {
			return err
		}
		plan.Public = false
		plan.Sales = &planSales{Store: true, New: true, Renew: true}
		_, err = tx.Exec("UPDATE commerce_plans SET body=? WHERE id=?", []byte(accessJSON(plan)), plan.ID)
		return err
	}))
	voucher := voucherIssue(t, cloud, in).Codes[0]
	redemption := voucherRedeem(f.user, voucher)
	inventoryPost(t, f.alice, "/portal/action", redemption, 404)
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "grant", Account: f.user, ID: f.plan, Enabled: true}, 200)
	inventoryPost(t, f.alice, "/portal/action", redemption, 200)
	f.finish(t)
	id, _, ver := f.sub(t)
	if !strings.HasPrefix(id, "sg-") {
		t.Fatal("incorrect entitlement type")
	}
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, ver), 404)
	for index, kind := range []string{"credit", "discount"} {
		in = voucherRequest{Name: "Series " + fmt.Sprint(index), Kind: kind, Key: identity.Random(), Amount: 50, Count: 1, Uses: 2, Expires: time.Now().Add(time.Hour).Unix(), Starts: time.Now().Add(time.Minute).Unix()}
		issued := voucherIssue(t, cloud, in)
		if kind == "credit" {
			inventoryPost(t, f.alice, "/portal/action", voucherRedeem(f.user, issued.Codes[0]), 409)
		} else {
			settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
				if _, e := commerceUseCode(tx, f.user, issued.Codes[0], "discount", identity.Random()); e == nil {
					t.Fatal("scheduled discount accepted")
				}
				return nil
			}))
		}
	}
	in.Kind = "credit"
	in.Key = identity.Random()
	in.Starts = 0
	credit := voucherIssue(t, cloud, in).Codes[0]
	for range 2 {
		inventoryPost(t, f.alice, "/portal/action", voucherRedeem(f.user, credit), 200)
	}
	if voucherGet(t, cloud, credit).Remaining != 1 {
		t.Fatal("credit duplicated")
	}
}
