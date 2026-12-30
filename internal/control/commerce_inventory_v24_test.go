package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func storeAt(t *testing.T, f *inventorySite) storeRequest {
	t.Helper()
	body, _ := f.admin.call(t, "GET /commerce/store", "", 200)
	catalog := accessRead[storeEditor](t, body)
	p := catalog.Store
	p.Plans = nil
	p.Metered = nil
	for _, row := range catalog.Plans {
		p.Plans = append(p.Plans, row.ID)
	}
	for _, row := range catalog.Metered {
		p.Metered = append(p.Metered, row.ID)
	}
	return storeRequest{identity.Random(), p}
}

func TestV24DowngradeGuard(t *testing.T) {
	f := newInventorySite(t)
	settlementCheck(t, inventoryPre24Rollback(f.db))
	cmd := storeAt(t, f)
	cmd.Store.MeteredClosed = true
	inventoryPost(t, f.admin, "/commerce/store", cmd, 200)
	if inventoryPre24Rollback(f.db) == nil {
		t.Fatal("unsafe downgrade with disabled metering")
	}
	cmd = storeAt(t, f)
	cmd.Store.MeteredClosed = false
	inventoryPost(t, f.admin, "/commerce/store", cmd, 200)
	settlementCheck(t, inventoryPre24Rollback(f.db))
	f.offer(t, "subscription", 1)
	if inventoryPre24Rollback(f.db) == nil {
		t.Fatal("unsafe downgrade would return sold stock")
	}
}

func TestV24PeriodPrecision(t *testing.T) {
	p := commercePlan{Days: 2, Price: 3}
	if n, e := p.periodPrice(commercePeriod{Days: 1, DiscountBPS: 10000}); e != nil || n != 2 {
		t.Fatal("half-fen rounding", n, e)
	}
	for _, n := range []int64{-1, 1, 10001} {
		if _, e := p.periodPrice(commercePeriod{Days: 1, DiscountBPS: n}); e == nil {
			t.Fatal("invalid or unbillable ratio", n)
		}
	}
	p.Price = commerceMaxCents
	p.Days = 1
	if _, e := p.periodPrice(commercePeriod{Days: 3650, DiscountBPS: 10000}); e == nil {
		t.Fatal("overflow price accepted")
	}
}

func TestV24Storefront(t *testing.T) {
	f, p := selfMeteredFixture(t)
	f.offer(t, "subscription", 1)
	listed := f.plan
	f.offer(t, "sold", 1)
	other := p
	other.ID = ""
	other.Version = 0
	other.Name = "备用按量"
	cmd := selfCommandAt(t, f, "meter_offer")
	cmd.Metered = &selfMeterRequest{Product: &other}
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	req := storeAt(t, f)
	if len(req.Store.Metered) != 2 {
		t.Fatal("missing metered listings")
	}
	slices.Reverse(req.Store.Metered)
	slices.Reverse(req.Store.Plans)
	bad := req
	bad.Store.Metered = []string{req.Store.Metered[0], req.Store.Metered[0]}
	inventoryPost(t, f.admin, "/commerce/store", bad, 409)
	inventoryPost(t, f.alice, "/commerce/store", req, 401)
	for range 2 {
		inventoryPost(t, f.admin, "/commerce/store", req, 200)
	}
	bad = req
	bad.Key = identity.Random()
	inventoryPost(t, f.admin, "/commerce/store", bad, 409)
	body, _ := f.alice.call(t, "GET /portal/state", "", 200)
	state := accessRead[struct{ Plans []storeItem }](t, body)
	if len(state.Plans) < 2 || state.Plans[0].ID != req.Store.Plans[0] {
		t.Fatalf("plan sort lost: %v", state.Plans)
	}
	self, _ := f.alice.call(t, "GET /portal/selfservice", "", 200)
	offers := accessRead[struct {
		Metered []struct{ Product selfMeterProduct }
	}](t, self)
	if len(offers.Metered) != 2 || offers.Metered[0].Product.ID != req.Store.Metered[0] {
		t.Fatal("offer sort lost")
	}
	req = storeAt(t, f)
	req.Store.Closed = true
	inventoryPost(t, f.admin, "/commerce/store", req, 200)
	buy := inventoryPurchase(f.user, listed, "0")
	inventoryPost(t, f.alice, "/portal/action", buy, 409)
	claim := selfClaimRequest(t, f, p, f.user)
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 409)
	body, _ = f.alice.call(t, "GET /portal/state", "", 200)
	if bytes.Contains(body, []byte(listed)) {
		t.Fatal("hidden sale leaked")
	}
	req = storeAt(t, f)
	req.Store.Closed = false
	req.Store.MeteredClosed = true
	inventoryPost(t, f.admin, "/commerce/store", req, 200)
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 409)
	inventoryPost(t, f.alice, "/portal/action", buy, 200)
}

func TestV24SubscriptionInventory(t *testing.T) {
	f := &directSite{inventorySite: newInventorySite(t)}
	f.offer(t, "subscription", 1)
	cmd := inventoryPurchase(f.user, f.plan, "0")
	cmd.commerceSelection = commerceSelection{PeriodDays: new(1), Quantity: new(3), UnitPrice: new(int64(100))}
	rival := inventoryPurchase(f.sponsor, f.plan, "0")
	winner := inventoryRace(t, "/portal/action", [2]webClient{f.alice, f.bob}, [2]any{cmd, rival})
	f.expectPlan(t, 0, 1, 0)
	f.expire(t, "ix")
	f.ack(t, "ix")
	f.finish(t)
	f.expectPlan(t, 0, 0, 1)
	if winner == 0 {
		cmd.Key = identity.Random()
	}
	for range 2 {
		inventoryPost(t, f.alice, "/portal/action", cmd, 200)
	}
	f.finish(t)
	f.expectPlan(t, 1, 0, 0)
	_, until, v := f.sub(t)
	cmd = inventoryPurchase(f.user, f.plan, v)
	inventoryPost(t, f.alice, "/portal/action", cmd, 200)
	f.expectPlan(t, 1, 0, 0)
	f.finish(t)
	_, after, stamp := f.sub(t)
	if after != until+86400 {
		t.Fatal("renewal did not extend")
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		p, e := salePlan(tx, f.plan)
		if e != nil {
			return e
		}
		// Simulate a late renewal at the exact expiry boundary.
		o := commerceOrder{ID: "late", Kind: "purchase", Plan: p.ID, Term: &commerceTerm{Quantity: 3}}
		if e = p.reserve(tx, o, after, after); e != nil {
			return e
		}
		o.State = "completed"
		return settleInventory(tx, o)
	}))
	f.expectPlan(t, 1, 0, 0)
	stop := commerceCommand{Action: "stop", Account: f.user, ID: f.plan, Key: identity.Random(), SubscriptionVersion: stamp}
	inventoryPost(t, f.admin, "/commerce/action", stop, 200)
	f.finish(t)
	f.expectPlan(t, 1, 0, 0)
	_, _, stamp = f.sub(t)
	archive := contractRequest{Key: identity.Random(), Account: f.user, Plan: f.plan, Version: stamp, Revision: 1, Confirm: true, Archive: true, Note: "停用后归档"}
	for range 2 {
		inventoryPost(t, f.admin, "/commerce/contract", archive, 200)
	}
	_, _, stamp = f.sub(t)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, stamp), 409)
	f.expectPlan(t, 1, 0, 0)
}

func TestV24ContractAndDiscount(t *testing.T) {
	site, p := productSiteWithQuota(t, 1000)
	f := &directSite{inventorySite: site}
	p.ID = ""
	p.Price = 101
	p.Days = 30
	p.Stock = 2
	p.Self.Reserve = 0
	p.Periods = []commercePeriod{{Days: 45, DiscountBPS: 9000, Price: new(int64(1))}, testPeriod(7, 22)}
	cur, _ := selfCurrent(t, site)
	p = accessRead[commercePlan](t, inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "offer", Plan: p, Revision: &cur.Revision}, 200))
	if *p.Periods[0].Price != 136 {
		t.Fatal("wrong derived price")
	}
	f.plan = p.ID
	sid, _ := productPurchase(t, site, f.user, f.alice)
	bob, _ := productPurchase(t, site, f.sponsor, f.bob)
	_, end, stamp := f.sub(t)
	in := contractRequest{Key: identity.Random(), Account: f.user, Plan: p.ID, Revision: 1, Version: stamp, Confirm: true, Extend: 2, Price: new(int64(80)), Quota: new(uint64(1500)), Limit: new(2), Reserve: new(1), Note: "客户合同"}
	bad := in
	bad.Extend = -1
	inventoryPost(t, f.admin, "/commerce/contract", bad, 422)
	bad = in
	bad.Archive = true
	bad.Extend = 0
	bad.Price = nil
	bad.Quota = nil
	bad.Reserve = nil
	bad.Limit = nil
	inventoryPost(t, f.admin, "/commerce/contract", bad, 409)
	for range 2 {
		inventoryPost(t, f.admin, "/commerce/contract", in, 200)
	}
	bad = in
	bad.Extend = 3
	inventoryPost(t, f.admin, "/commerce/contract", bad, 409)
	_, expires, next := f.sub(t)
	if expires != end+2*86400 || stamp == next {
		t.Fatal("duplicate extension")
	}
	cur, rec := selfCurrent(t, site)
	src := rec.Sources[sid]
	if src.Grant.Limit != 2 || src.Grant.Limits.QuotaBytes != 1500 || src.ReservedFirst == 0 || src.ReservedLast != src.ReservedFirst {
		t.Fatalf("wrong grant %+v", src)
	}
	other, e := selfLoad(f.db, f.sponsor)
	settlementCheck(t, e)
	if other.Sources[bob].Grant.Limits.QuotaBytes != 1000 {
		t.Fatal("other contract overwritten")
	}
	sync := f.edit(t, "sync")
	sync.Plan.Limits.QuotaBytes = 2000
	preview := f.previewPlan(t, &sync)
	if !slices.ContainsFunc(preview.Items, func(item editImpact) bool { return item.Service == sid && item.State == "retained" }) {
		t.Fatal("pinned contract not protected")
	}
	buy := inventoryPurchase(f.user, p.ID, next)
	buy.commerceSelection = commerceSelection{PeriodDays: new(45), UnitPrice: new(int64(136)), Quantity: new(1)}
	inventoryPost(t, f.alice, "/portal/action", buy, 409)
	buy.UnitPrice = new(int64(108))
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		online, price, e := onlinePlan(tx, f.user, commercePurchase{Plan: p.ID, Version: next, commerceSelection: buy.commerceSelection}, time.Now().UTC())
		if e == nil && (price != 108 || online.Term.UnitPrice != 108 || !online.Renewal) {
			t.Fatal("online quote diverges from contract")
		}
		return e
	}))
	order := accessRead[commerceOrder](t, inventoryPost(t, f.alice, "/portal/action", buy, 200))
	if order.Charged != 108 {
		t.Fatal("renewal discount")
	}
	_, _, next = f.sub(t)
	in = contractRequest{Key: identity.Random(), Account: f.user, Plan: p.ID, Revision: 1, Version: next, Confirm: true, Permanent: true, Note: "长期合同"}
	inventoryPost(t, f.admin, "/commerce/contract", in, 200)
	_, end, next = f.sub(t)
	if end != perpetualTerm {
		t.Fatal("not permanent")
	}
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, p.ID, next), 409)
	in.Permanent = false
	in.Key = identity.Random()
	in.Version = next
	in.Expires = time.Now().Unix() + 7200
	in.NoRenew = new(true)
	inventoryPost(t, f.admin, "/commerce/contract", in, 200)
	_, end, next = f.sub(t)
	if end != in.Expires {
		t.Fatal("wrong deadline")
	}
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, p.ID, next), 409)
	// Exercise expiry and clean-up at the exact deadline without wall-clock sleeps.
	in = contractRequest{Key: identity.Random(), Account: f.user, Plan: p.ID, Revision: 1, Version: next, Confirm: true, Archive: true, Note: "已到期"}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { _, e := applySubscription(tx, in, time.Unix(end, 0).UTC()); return e }))
	body, _ := f.alice.call(t, "GET /portal/state", "", 200)
	var state struct {
		Subscriptions []any
		Archive       map[string]string `json:"archive_versions"`
	}
	settlementCheck(t, json.Unmarshal(body, &state))
	if len(state.Subscriptions) != 0 || state.Archive[p.ID] == "" {
		t.Fatal("not archived")
	}
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, p.ID, state.Archive[p.ID]), 200)
}

func TestV24AutomaticContractRenewal(t *testing.T) {
	base, admin, user, cmd := renewalFixture(t)
	f := &directSite{inventorySite: &inventorySite{settlementSite: base, admin: admin, alice: user}}
	renewalPost(t, user, cmd, 200)
	_, _, stamp := f.sub(t)
	in := contractRequest{Key: identity.Random(), Account: f.user, Plan: f.plan, Revision: 1, Version: stamp, Confirm: true, Price: new(int64(234)), NoAuto: new(true), Note: "变更自动续订资格"}
	inventoryPost(t, admin, "/commerce/contract", in, 200)
	f.finish(t)
	book, e := loadRenewalBook(f.db)
	settlementCheck(t, e)
	if len(book.Choices) != 0 {
		t.Fatal("outdated debit mandate survived contract edit")
	}
	renewalPost(t, user, cmd, 409)
	_, _, stamp = f.sub(t)
	in.Key = identity.Random()
	in.Version = stamp
	in.NoAuto = new(false)
	inventoryPost(t, admin, "/commerce/contract", in, 200)
	f.finish(t)
	renewalPost(t, user, cmd, 409)
	_, _, cmd.SubscriptionVersion = f.sub(t)
	renewalPost(t, user, cmd, 200)
	now := func() time.Time { return time.Unix(cmd.Expires-7200, 0) }
	req := storeAt(t, f.inventorySite)
	req.Store.Closed = true
	inventoryPost(t, admin, "/commerce/store", req, 200)
	settlementCheck(t, f.commerceRenewDue(t.Context(), now))
	f.expect(t, 0, "SELECT count(*) FROM commerce_orders WHERE kind='renew'")
	req = storeAt(t, f.inventorySite)
	req.Store.Closed = false
	inventoryPost(t, admin, "/commerce/store", req, 200)
	for range 2 {
		settlementCheck(t, f.commerceRenewDue(t.Context(), now))
	}
	f.finish(t)
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='renew' AND charged=234 AND state='completed'")
}

func TestV24ContractRollback(t *testing.T) {
	f := &directSite{inventorySite: newInventorySite(t)}
	f.offer(t, "active", 1)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	sid, end, stamp := f.sub(t)
	in := contractRequest{Key: identity.Random(), Account: f.user, Plan: f.plan, Revision: 1, Version: stamp, Confirm: true, Expires: time.Now().Unix() + 120, Quota: new(uint64(2000)), Price: new(int64(77)), Note: "短期调整"}
	inventoryPost(t, f.admin, "/commerce/contract", in, 200)
	d, e := active(f.db)
	settlementCheck(t, e)
	if d.Deadline.Unix() != in.Expires {
		t.Fatal("deployment could exceed contract expiry")
	}
	d.Deadline = time.Now().Add(-time.Second)
	settlementCheck(t, persist.Save(f.db, "deployment", d))
	f.finish(t)
	_, after, v := f.sub(t)
	terms, e := loadIndividual(f.db, sid)
	settlementCheck(t, e)
	if after != end || v != stamp || terms.Price != nil || f.snapshotOf(t, sid).Limits.QuotaBytes != 1000 {
		t.Fatal("failed contract was applied")
	}
	replay := accessRead[commerceOrder](t, inventoryPost(t, f.admin, "/commerce/contract", in, 200))
	if replay.State != "failed" {
		t.Fatal("failed contract replayed")
	}
	in.Key = identity.Random()
	in.Expires = end + 7200
	inventoryPost(t, f.admin, "/commerce/contract", in, 200)
	f.finish(t)
	_, after, v = f.sub(t)
	if after != in.Expires || v == stamp || f.snapshotOf(t, sid).Limits.QuotaBytes != 2000 {
		t.Fatal("fixed contract missing")
	}
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
}
