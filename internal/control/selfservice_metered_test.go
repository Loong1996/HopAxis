package control

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func selfMeteredFixture(t *testing.T) (*inventorySite, selfMeterProduct) {
	t.Helper()
	f, _ := productSite(t)
	cur, rec := selfCurrent(t, f)
	c := cur.Catalog
	c.Templates[0].Meter = true
	submit(t, f.Server, c, cur.Revision)
	cur, _ = selfCurrent(t, f)
	p := selfMeterProduct{Name: "自主按量", Public: true, Enabled: true, Stock: 1, Reserve: 2,
		Rate: meteredRate{Price: 100, Multiplier: 1500}, Direction: "upload", Grant: testCustomerGrant()}
	cmd := selfCommand{Action: "meter_offer", Account: f.user, Version: rec.Version, Revision: cur.Revision, Metered: &selfMeterRequest{Product: &p}}
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 403)
	created := inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	var result struct{ ID string }
	settlementCheck(t, json.Unmarshal(created, &result))
	if result.ID == "" {
		t.Fatal("no product")
	}
	p.ID = result.ID
	p.Version = 1
	return f, p
}

func selfClaimRequest(t *testing.T, f *inventorySite, p selfMeterProduct, account string) selfCommand {
	t.Helper()
	cur, e := current(f.db)
	settlementCheck(t, e)
	rec, e := selfLoad(f.db, account)
	settlementCheck(t, e)
	return selfCommand{Account: account, Action: "meter_claim", Version: rec.Version, Revision: cur.Revision, Key: identity.Random(),
		Metered: &selfMeterRequest{ID: p.ID, Version: p.Version, Rate: &p.Rate, Direction: p.Direction}}
}

func TestSelfServiceMeteredSettlement(t *testing.T) {
	f, p := selfMeteredFixture(t)
	f.adjust(t, f.user, 400-commerceMaxCents)
	f.expect(t, 200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	claim := selfClaimRequest(t, f, p, f.user)
	wrong := claim
	bad := p.Rate
	bad.Price = 1
	wrong.Metered = &selfMeterRequest{ID: p.ID, Version: 1, Rate: &bad, Direction: p.Direction}
	inventoryPost(t, f.alice, "/portal/selfservice", wrong, 409)
	claim.Preview = true
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 200)
	cur, _ := selfCurrent(t, f)
	if len(cur.Plan.SelfHolds) > 0 {
		t.Fatal("preview occupied a port")
	}
	claim.Preview = false
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 200)
	inventoryPost(t, f.bob, "/portal/selfservice", selfClaimRequest(t, f, p, f.sponsor), 409)
	cur, rec := selfCurrent(t, f)
	if len(cur.Plan.SelfHolds) != 1 || len(cur.Catalog.Services) > 0 {
		t.Fatal("reservation should not produce a listener")
	}
	var sid string
	for k := range rec.Sources {
		sid = k
	}
	first := productCreate(t, f, sid, 0)
	second := productCreate(t, f, sid, 0)
	cur, rec = selfCurrent(t, f)
	day := time.Now().UTC().Format(time.DateOnly)
	var listen map[string]string = map[string]string{}
	for _, l := range cur.Plan.Listeners {
		if l.Role == "entry" {
			listen[l.ServiceID] = l.ID
		}
	}
	bill := func(service string, rx, txBytes uint64) {
		b := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{
			{Day: day, Role: "entry", NodeID: "a", ServiceID: service, ListenerID: listen[service], RX: rx, TX: txBytes},
			{Day: day, Role: "transit", NodeID: "a", ServiceID: service, ListenerID: listen[service], RX: 1 << 30},
		}}
		for range 2 {
			settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", b) }))
		}
		settlementCheck(t, f.selfMeterScan(time.Now(), true))
	}
	bill(first, 1<<29, 1<<30)
	bill(second, 1<<29, 0)
	f.expect(t, 50, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	inventoryPost(t, f.alice, "/portal/selfservice", selfCommand{Action: "stop", ID: first, Account: f.user, Version: rec.Version, Revision: cur.Revision}, 200)
	productAck(t, f)
	bill(second, 1<<30, 1<<30)
	productAck(t, f)
	cur, rec = selfCurrent(t, f)
	for _, s := range cur.Catalog.Services {
		if !s.Disabled || !slices.Contains(s.Self.Stops, "balance") {
			t.Fatal("unpaid service open")
		}
	}
	book, e := selfBillingBook(f.db)
	settlementCheck(t, e)
	if book.Seats[sid].Due != 150 {
		t.Fatalf("wrong unpaid total %d", book.Seats[sid].Due)
	}
	if used, reserved := book.stock(p.ID); used != 1 || reserved != 0 {
		t.Fatal("paused seat released or counted per rule")
	}
	f.adjust(t, f.user, 200)
	settlementCheck(t, f.selfMeterScan(time.Now(), false))
	productAck(t, f)
	f.expect(t, 100, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	cur, rec = selfCurrent(t, f)
	for _, s := range cur.Catalog.Services {
		if (s.ID == first) != s.Disabled || slices.Contains(s.Self.Stops, "balance") {
			t.Fatal("top-up changed the customer's independent stop")
		}
	}
	p.Rate.Price = 500
	inventoryPost(t, f.admin, "/selfservice", selfCommand{Action: "meter_offer", Account: f.user, Version: rec.Version, Revision: cur.Revision, Metered: &selfMeterRequest{Product: &p}}, 200)
	for _, id := range []string{first, second} {
		cur, rec = selfCurrent(t, f)
		inventoryPost(t, f.alice, "/portal/selfservice", selfCommand{Action: "delete", Account: f.user, Version: rec.Version, Revision: cur.Revision, ID: id}, 200)
		productAck(t, f)
	}
	now := time.Now()
	settlementCheck(t, f.selfMeterScan(now, true))
	settlementCheck(t, f.selfMeterScan(now.Add(121*time.Second), true))
	book, e = selfBillingBook(f.db)
	settlementCheck(t, e)
	if book.Seats[sid].State != "closed" {
		t.Fatal("settled seat not reclaimed")
	}
	bill(first, 1<<29, 0)
	f.expect(t, 25, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 200, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	orders, e := meteredOrders(f.db, sid)
	settlementCheck(t, e)
	if orders[day].Paid != 375 || orders[day].Cost != 375 {
		t.Fatal("late report repriced or charged twice", orders[day])
	}
	body, _ := f.bob.call(t, "GET /portal/selfservice", "", 200)
	if strings.Contains(string(body), f.user) || strings.Contains(string(body), sid) {
		t.Fatal("cross-account usage leak")
	}
}

func TestSelfServiceMeteredSeatsConcurrent(t *testing.T) {
	f, p := selfMeteredFixture(t)
	a, b := selfClaimRequest(t, f, p, f.user), selfClaimRequest(t, f, p, f.sponsor)
	winner := inventoryRace(t, "/portal/selfservice", [2]webClient{f.alice, f.bob}, [2]any{a, b})
	book, e := selfBillingBook(f.db)
	settlementCheck(t, e)
	if used, reserved := book.stock(p.ID); reserved != 1 || used != 0 {
		t.Fatal("wrong number of reserved accounts")
	}
	settlementCheck(t, f.selfMeterScan(time.Now().Add(11*time.Minute), true))
	if winner == 0 {
		inventoryPost(t, f.bob, "/portal/selfservice", b, 200)
	} else {
		inventoryPost(t, f.alice, "/portal/selfservice", a, 200)
	}
}

// Replaying an old day after another customer acquires the same tuple must
// not charge the new owner, reset the prior tariff or create a second debit.
func TestSelfMeteredMultiDayReturnAndReassignment(t *testing.T) {
	f, p := selfMeteredFixture(t)
	f.adjust(t, f.user, 600-commerceMaxCents)
	f.expect(t, 400, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	claim := func() { inventoryPost(t, f.alice, "/portal/selfservice", selfClaimRequest(t, f, p, f.user), 200) }
	claim()
	_, rec := selfCurrent(t, f)
	var sid string
	for k := range rec.Sources {
		sid = k
	}
	original := productCreate(t, f, sid, 0)
	cur, _ := selfCurrent(t, f)
	first := cur.Plan.Routes[0].ListenerIDs[0]
	port := cur.Catalog.Services[0].Port
	at := time.Now().UTC()
	day := at.Format(time.DateOnly)
	next := at.AddDate(0, 0, 1)
	tomorrow := next.Format(time.DateOnly)
	sample := func(date, service, listener string, amount uint64) {
		t.Helper()
		b := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{Day: date, NodeID: "a", ServiceID: service, ListenerID: listener, Role: "entry", RX: amount, TX: 1 << 30}}}
		for range 2 {
			settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", b) }))
		}
	}
	sample(day, original, first, 1<<29)
	settlementCheck(t, f.selfMeterScan(at, true))
	f.expect(t, 325, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	key := rec.Sources[sid].handle(f.user)
	giveBack := func(want int) {
		cmd := selfCommandAt(t, f, "meter_return")
		cmd.Metered = &selfMeterRequest{ID: key}
		inventoryPost(t, f.alice, "/portal/selfservice", cmd, want)
	}
	giveBack(409)
	remove := selfCommandAt(t, f, "delete")
	remove.ID = original
	inventoryPost(t, f.alice, "/portal/selfservice", remove, 200)
	productAck(t, f)
	settlementCheck(t, f.selfMeterScan(at, true))
	settlementCheck(t, f.selfMeterScan(at.Add(121*time.Second), true))
	claim()
	giveBack(200)
	p.Rate.Price = 200
	edit := selfCommandAt(t, f, "meter_offer")
	edit.Metered = &selfMeterRequest{Product: &p}
	inventoryPost(t, f.admin, "/selfservice", edit, 200)
	p.Version++
	inventoryPost(t, f.bob, "/portal/selfservice", selfClaimRequest(t, f, p, f.sponsor), 200)
	bob, err := selfLoad(f.db, f.sponsor)
	settlementCheck(t, err)
	var other string
	for k := range bob.Sources {
		other = k
	}
	cur, _ = selfCurrent(t, f)
	create := selfCommand{Action: "create", Account: f.sponsor, Revision: cur.Revision, Version: bob.Version, Key: identity.Random(),
		Name: "同一端口重新分配", Source: bob.Sources[other].handle(f.sponsor), Template: selfHandle(f.sponsor, "t", "tpl"), Protocol: "tcp",
		Auto: true, DestinationMode: "custom", TargetHost: "45.244.171.3", TargetPort: 443}
	inventoryPost(t, f.bob, "/portal/selfservice", create, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	second := cur.Plan.Routes[0].ListenerIDs[0]
	current := cur.Catalog.Services[0]
	if current.Port != port || current.ID == original || first == second || other == sid {
		t.Fatal("incorrect reassignment")
	}
	sample(tomorrow, current.ID, second, 1<<29)
	sample(tomorrow, original, first, 1<<28)
	sample(day, original, first, 1<<29)
	for range 2 {
		settlementCheck(t, f.selfMeterScan(next, true))
	}
	old, err := meteredOrders(f.db, sid)
	settlementCheck(t, err)
	latest, err := meteredOrders(f.db, other)
	settlementCheck(t, err)
	if len(old) != 2 || old[day].Paid != 150 || old[tomorrow].Paid != 37 || len(latest) != 1 || latest[tomorrow].Paid != 150 {
		t.Fatal("incorrect original or current owner charges", old, latest)
	}
	f.expect(t, 213, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 50, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
}
