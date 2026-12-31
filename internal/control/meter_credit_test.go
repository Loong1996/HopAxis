package control

import (
	"database/sql"
	"encoding/json"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestMeterCreditMath(t *testing.T) {
	for _, tc := range []struct {
		dir       string
		cap, used uint64
	}{
		{"upload", 4 << 20, 800},
		{"download", 4 << 20, 600},
		{"total", 4 << 20, 1400},
		{"total2", 2 << 20, 1400},
		{"max", (4 << 20) + 250, 1400},
	} {
		m := meterCredit{Direction: tc.dir, Rate: meteredRate{PriceMilli: 1024000, Multiplier: 1000}}
		days := map[string]meteredOrder{"one": {RX: 700, TX: 150, Paid: 1, Cost: 1}, "two": {RX: 100, TX: 450}}
		cap, used, gap, e := m.ceiling(days, 3)
		if e != nil || gap || cap != tc.cap || used != tc.used {
			t.Fatal(tc, cap, used, gap, e)
		}
	}
	m := meterCredit{Direction: "total2", Rate: meteredRate{PriceMilli: 333333, Unit: "GB", Multiplier: 1500}}
	amount, _, _, e := m.ceiling(nil, 12345)
	if e != nil {
		t.Fatal(e)
	}
	cost, _, _ := m.Rate.scaledAmount(amount, 0, 0, true)
	if cost > 12345 || cost < 12344 {
		t.Fatal(cost, amount)
	}
	m.Rate = meteredRate{PriceMilli: 1, Multiplier: 1}
	if c, _, _, e := m.ceiling(nil, commerceMaxCents); e != nil || c != spec.MaxMeterCredit {
		t.Fatal(c, e)
	}
	if _, _, _, e := m.ceiling(map[string]meteredOrder{"bad": {RX: math.MaxUint64, TX: 1}}, 1); e == nil {
		t.Fatal("overflow accepted")
	}
}

func assertReserved(t *testing.T, s *Server, id string, gross, held int64) {
	t.Helper()
	var balance int64
	settlementCheck(t, s.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", id).Scan(&balance))
	_, total, e := meterHolds(s.db, id)
	settlementCheck(t, e)
	if balance != gross || total != held {
		t.Fatalf("total/held %d/%d, want %d/%d", balance, total, gross, held)
	}
}

func TestMeterCreditAllocationAndReconciliation(t *testing.T) {
	s, c := fixture(t)
	c.Nodes[0].Pool = "20001-20003"
	c.Templates = []spec.Template{{ID: "m", Driver: "native", Meter: true, Protocol: "both", Allow: []string{"192.0.2.1"}, Paths: []spec.Path{{Entry: "a"}, {Entry: "ix"}}}}
	c.Services = []spec.Service{{ID: "line", Name: "metered", TemplateID: "m", Target: "example.test:443", Disabled: true}}
	submit(t, s, c, 1)
	reports := map[string]*spec.Report{}
	send := map[string]func() spec.Reply{}
	for _, node := range []string{"a", "ix"} {
		peer := join(t, s, node)
		r := &spec.Report{Status: spec.NodeStatus{ID: node, Drivers: []string{"native", "limits-v1", spec.SharedFeature}}}
		reports[node] = r
		send[node] = func() spec.Reply {
			out, e := s.exchange(peer, *r)
			settlementCheck(t, e)
			return out
		}
		send[node]()
	}
	var account string
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		var e error
		account, e = commerceCreate(tx, "meter-credit@local.test", []byte("x"), "")
		if e != nil {
			return e
		}
		return commerceCredit(tx, account, "test", "first", "CNY", 5)
	}))
	admin := testConsole(t, s).login(t)
	cmd := meteredCommand{Action: "grant", Key: identity.Random(), Service: "line", Account: account, Revision: 2, Rate: meteredRate{Price: 1024, Multiplier: 1000}, ReserveCents: 4}
	inventoryPost(t, admin, "/metered", cmd, 409)
	assertReserved(t, s, account, 5, 0)
	for id, r := range reports {
		r.Status.Drivers = append(r.Status.Drivers, spec.ContinuityFeature)
		send[id]()
	}
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error { _, e := meteredChange(tx, cmd); return e }))
	inventoryPost(t, admin, "/metered", cmd, 200)
	assertReserved(t, s, account, 5, 4)
	cmd.ReserveCents++
	inventoryPost(t, admin, "/metered", cmd, 409)
	if err := s.db.Update(func(tx *sql.Tx) error { return commerceMove(tx, account, "buy", "test", "other charge", -2) }); err == nil {
		t.Fatal("reservation spent elsewhere")
	}
	var grant string
	var listeners = map[string]string{}
	ack := func(on bool) {
		t.Helper()
		d, e := active(s.db)
		settlementCheck(t, e)
		if len(d.Job.Nodes) != 2 {
			t.Fatalf("expected two nodes: %+v", d.Job)
		}
		for _, node := range d.Job.Nodes {
			r := reports[node]
			a := send[node]().Target
			if a == nil || (len(a.Listeners) > 0) != on {
				t.Fatalf("assignment mismatch for %s: %+v", node, a)
			}
			if on {
				l := a.Listeners[0]
				if !l.UsesMeterCredit() || len(l.Shared) != 1 || l.Shared[0].Policy.QuotaBytes != spec.MaxMeterCredit {
					t.Fatal("missing credit")
				}
				listeners[node] = l.ID
				r.SharedUsage = []spec.SharedSample{{SharedLease: spec.SharedLease{ID: l.Shared[0].ID, Session: identity.Random()}}}
			}
			r.Applied, r.Operation, r.Status.Revision = a.Generation, a.Operation, a.Revision
			reply := send[node]()
			if len(reply.SharedLeases) != 0 {
				r.SharedUsage[0].SharedLease = reply.SharedLeases[0]
			}
		}
		settlementCheck(t, s.meteredReconcile())
	}
	ack(true)
	grants, e := meteredLoad(s.db)
	settlementCheck(t, e)
	grant = grants[0].ID
	if guardControllerTarget(s.db, "v2.5.1") == nil || guardNodeTarget(s.db, "ix", "v2.5.1", &maintenanceChecks{}) == nil {
		t.Fatal("rollback allowed")
	}
	for node, r := range reports {
		reply := send[node]()
		if len(reply.SharedLeases) != 0 {
			r.SharedUsage[0].SharedLease = reply.SharedLeases[0]
		}
		if r.SharedUsage[0].Cap[0] != 2<<20 {
			t.Fatal("wrong offline ceiling", node, r.SharedUsage)
		}
	}
	first := reports["a"]
	first.SharedUsage[0].Used[0] = 0
	first.SharedUsage[0].Demand[0] = true
	first.Batch = &spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{NodeID: "a", Role: "entry", ListenerID: listeners["a"], ServiceID: "line", Day: time.Now().UTC().Format(time.DateOnly), RX: 1 << 20, TX: 1 << 20}}}
	if reply := send["a"](); reply.Ack != first.Batch.ID {
		t.Fatal("missing sealed batch receipt")
	}
	settlementCheck(t, s.meteredReconcile())
	assertReserved(t, s, account, 5, 4)
	first.SharedUsage[0].Used[0] = 2 << 20
	for range 2 {
		reply := send["a"]()
		if reply.Ack != first.Batch.ID {
			t.Fatal("confirmation lost")
		}
		if len(reply.SharedLeases) > 0 {
			first.SharedUsage[0].SharedLease = reply.SharedLeases[0]
		}
		settlementCheck(t, s.meteredReconcile())
	}
	first.Batch = nil
	assertReserved(t, s, account, 3, 3)
	if first.SharedUsage[0].Cap[0] != 3<<20 {
		t.Fatal("increment after settlement", first.SharedUsage[0])
	}
	p, e := loadBudget(s.db, meterPoolID(grant))
	settlementCheck(t, e)
	_, authorized := p.totals()
	if p.CreditCap != 5<<20 || authorized[0] != 5<<20 {
		t.Fatal("unfunded allowance", authorized, p)
	}
	inventoryPost(t, admin, "/metered", meteredCommand{Action: "stop", ID: grant}, 200)
	settlementCheck(t, s.meteredReconcile())
	ack(false)
	assertReserved(t, s, account, 3, 3)
	for _, node := range []string{"a", "ix"} {
		sample := &reports[node].SharedUsage[0]
		sample.Closed = true
		sample.Cap = sample.Used
		reply := send[node]()
		if len(reply.SharedLeases) != 1 || !reply.SharedLeases[0].Release {
			t.Fatal("no return receipt", reply.SharedLeases)
		}
		settlementCheck(t, s.meteredReconcile())
		if node == "a" {
			assertReserved(t, s, account, 3, 3)
		}
	}
	assertReserved(t, s, account, 3, 0)
	settlementCheck(t, guardControllerTarget(s.db, "v2.5.1"))
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error { return commerceMove(tx, account, "buy", "test", "other charge", -3) }))
}

func TestMeterCreditSelfCustomerApproval(t *testing.T) {
	f, p := selfMeteredFixture(t)
	f.adjust(t, f.user, 400-commerceMaxCents)
	p.ReserveCents = 300
	offer := selfCommandAt(t, f, "meter_offer")
	offer.Metered = &selfMeterRequest{Product: &p}
	inventoryPost(t, f.admin, "/selfservice", offer, 200)
	p.Version++
	claim := selfClaimRequest(t, f, p, f.user)
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 409)
	claim.Metered.ReserveCents = p.ReserveCents
	claim.Preview = true
	raw := inventoryPost(t, f.alice, "/portal/selfservice", claim, 200)
	var out struct {
		Held int64 `json:"held_cents"`
	}
	if e := json.Unmarshal(raw, &out); e != nil || out.Held != 200 {
		t.Fatal("hold preview", out, e)
	}
	assertReserved(t, f.Server, f.user, 200, 0)
	claim.Preview = false
	for range 2 {
		inventoryPost(t, f.alice, "/portal/selfservice", claim, 200)
	}
	assertReserved(t, f.Server, f.user, 200, 200)
	for _, actor := range []string{f.user, "admin"} {
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			data, e := commerceState(tx, actor)
			if e != nil {
				return e
			}
			for _, row := range data["accounts"].([]map[string]any) {
				if row["id"] == f.user {
					if row["reserved_cents"] != int64(200) || row["available_cents"] != int64(0) || row["cents"] != int64(200) {
						t.Fatal("wrong available balance")
					}
				} else if row["reserved_cents"] != nil {
					t.Fatal("cross-account hold")
				}
			}
			return nil
		}))
	}
	cur, rec := selfCurrent(t, f)
	var sid string
	for id := range rec.Sources {
		sid = id
	}
	if cur.Plan.MeterPools[sid].Policy.Direction != "upload" {
		t.Fatal("incorrect direction")
	}
	cmd := selfCommandAt(t, f, "meter_return")
	cmd.Metered = &selfMeterRequest{ID: rec.source(sid).handle(f.user)}
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
	assertReserved(t, f.Server, f.user, 200, 0)
	claim = selfClaimRequest(t, f, p, f.user)
	claim.Metered.ReserveCents = p.ReserveCents
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 200)
	for _, id := range []string{"a", "ix"} {
		_, e := f.exchange(f.peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1", spec.SelfTargetFeature, spec.SharedFeature, spec.ContinuityFeature, "transport-v1", spec.RestartFeature}}})
		settlementCheck(t, e)
	}
	productCreate(t, f, sid, 0)
	cur, _ = selfCurrent(t, f)
	if len(cur.Plan.Listeners) == 0 || !cur.Plan.Listeners[0].UsesMeterCredit() {
		t.Fatal("self-service credit dropped")
	}
	assertReserved(t, f.Server, f.user, 200, 200)
}

func TestMeterCreditRoundingAndDelayedDays(t *testing.T) {
	for _, rate := range []meteredRate{{Price: 100, Multiplier: 1000}, {PriceMilli: 100000, Multiplier: 1000}, {PriceMilli: 1_000_000_000, Multiplier: 100000, Unit: "GB"}} {
		for _, direction := range []string{"total", "total2", "max"} {
			m := meterCredit{Direction: direction, Rate: rate}
			n, _, _, e := m.ceiling(nil, 1)
			if e != nil || n == 0 {
				t.Fatal(e, n)
			}
			cost, _, ok := rate.scaledAmount(n, 0, 0, direction == "total2")
			if !ok || cost != 1 {
				t.Fatal("credit cannot be consumed at the precise threshold", n, cost)
			}
			prev, _, _ := rate.scaledAmount(n-1, 0, 0, direction == "total2")
			if prev != 0 {
				t.Fatal("credit larger than the minimum", n)
			}
		}
	}
	// One half-cent each on three different days must neither authorize
	// an unpaid byte twice nor strand the customer's entire one-cent hold.
	m := meterCredit{Direction: "total", Rate: meteredRate{Price: 1 << 19, Multiplier: 1000}}
	days := map[string]meteredOrder{"a": {RX: 1024}, "b": {RX: 1024}, "c": {RX: 1024}}
	cap, used, _, e := m.ceiling(days, 1)
	if e != nil || cap-used != 1024 {
		t.Fatal(cap, used, e)
	}
	for i := uint64(0); i <= cap-used; i++ {
		x, _ := m.Rate.price(1024+i, 0)
		y, _ := m.Rate.price(1024+cap-used-i, 0)
		if x+y > 1 {
			t.Fatal("unfunded late settlement")
		}
	}
}

func TestMeterCreditUncertainReturnNeedsReview(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	const path = "/metered/release"
	user := ""
	day := time.Now().UTC().Format(time.DateOnly)
	g := meteredGrant{ID: identity.Random(), Name: "uncertain", State: "closed", Start: day, End: day, Stop: true,
		Rate: meteredRate{Price: 1024, Multiplier: 1000}, ReserveCents: 2, Entries: map[string]string{"a": "closed-entry"}, Service: "closed-line"}
	id := meterPoolID(g.ID)
	run := func(fn func(*sql.Tx) error) { t.Helper(); settlementCheck(t, s.db.Update(fn)) }
	run(func(tx *sql.Tx) error {
		var e error
		user, e = commerceCreate(tx, "uncertain@local.test", []byte("x"), "")
		if e != nil {
			return e
		}
		g.Account = user
		if e = commerceCredit(tx, user, "test", "open", "CNY", 4); e != nil {
			return e
		}
		w, e := meteredBalance(tx, user)
		if e != nil {
			return e
		}
		if _, e = g.credit("total").start(tx, w, new(spec.Plan), false); e != nil {
			return e
		}
		p, e := loadBudget(tx, id)
		if e != nil {
			return e
		}
		p.Members["a"] = budgetMember{Gap: true, Session: identity.Random(), Serial: 1, Used: [2]uint64{65536}, Held: [2]uint64{1 << 20}, Desired: [2]uint64{1 << 20}}
		if e = persist.Save(tx, sharedKey(id), p); e != nil {
			return e
		}
		return persist.Save(tx, meteredKey, []meteredGrant{g})
	})
	reviews := func() []meterReview {
		raw, _ := admin.call(t, "GET /metered", "", 200)
		var v struct {
			Reviews []meterReview `json:"credit_reviews"`
		}
		settlementCheck(t, json.Unmarshal(raw, &v))
		return v.Reviews
	}
	settlementCheck(t, s.meteredReconcile())
	if len(reviews()) != 0 {
		t.Fatal("active lease exposed a release control")
	}
	assertReserved(t, s, user, 4, 2)
	run(func(tx *sql.Tx) error {
		p, e := loadBudget(tx, id)
		if e != nil {
			return e
		}
		m := p.Members["a"]
		m.Closed = true
		m.Held = m.Used
		m.Desired = m.Used
		p.Members["a"] = m
		return persist.Save(tx, sharedKey(id), p)
	})
	settlementCheck(t, s.meteredReconcile())
	items := reviews()
	if len(items) != 1 || items[0].Recorded != 65536 || items[0].Metered != 0 || items[0].Held != 2 {
		t.Fatal(items)
	}
	cmd := map[string]any{"id": g.ID, "proof": items[0].Proof, "confirm": true, "password": "testing-credential-2026"}
	inventoryPost(t, guest, path, cmd, 401)
	cmd["confirm"] = false
	inventoryPost(t, admin, path, cmd, 403)
	cmd["confirm"] = true
	add := func(n uint64) {
		run(func(tx *sql.Tx) error {
			return saveBatch(tx, "a", spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{
				NodeID: "a", Day: day, Role: "entry", ServiceID: g.Service, ListenerID: g.Entries["a"], RX: n,
			}}})
		})
	}
	add(1024)
	inventoryPost(t, admin, path, cmd, 409)
	settlementCheck(t, s.meteredReconcile())
	inventoryPost(t, admin, path, cmd, 409)
	assertReserved(t, s, user, 4, 2)
	cmd["proof"] = reviews()[0].Proof
	inventoryPost(t, admin, path, cmd, 200)
	inventoryPost(t, admin, path, cmd, 409)
	if guardControllerTarget(s.db, "v2.5.1") == nil {
		t.Fatal("older controller can charge a waived grant")
	}
	if len(reviews()) != 0 {
		t.Fatal("completed review retained")
	}
	assertReserved(t, s, user, 4, 0)
	add(1 << 20)
	settlementCheck(t, s.meteredReconcile())
	assertReserved(t, s, user, 4, 0)
	var receipt meterReview
	settlementCheck(t, persist.Load(s.db, "meter-credit/v1/waiver/"+g.ID, &receipt))
	if receipt.Held != 2 || receipt.Metered != 1024 {
		t.Fatal("receipt", receipt)
	}
}

func TestMeterCreditConcurrentSpending(t *testing.T) {
	s, _ := fixture(t)
	var user string
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		var e error
		user, e = commerceCreate(tx, "race-credit@local.test", []byte("x"), "")
		if e != nil {
			return e
		}
		return commerceCredit(tx, user, "test", "initial", "CNY", 11)
	}))
	start, done := make(chan struct{}), make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func() {
			<-start
			done <- s.db.Update(func(tx *sql.Tx) error {
				w, e := meteredBalance(tx, user)
				if e != nil {
					return e
				}
				if i%2 == 0 {
					return commerceMove(tx, user, identity.Random(), "purchase", "local", -6)
				}
				c := meterCredit{Account: user, ID: identity.Random(), Target: 6, Rate: meteredRate{Price: 100, Multiplier: 1000}, Direction: "total"}
				_, e = c.start(tx, w, &spec.Plan{}, false)
				return e
			})
		}()
	}
	close(start)
	n := 0
	for range 6 {
		if e := <-done; e == nil {
			n++
		} else if p, ok := e.(*fail); !ok || p.code != 409 {
			t.Fatal("unexpected transaction failure", e)
		}
	}
	if n != 2 {
		t.Fatal("wrong number of reservations and purchases", n)
	}
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		w, e := meteredBalance(tx, user)
		if e != nil {
			return e
		}
		if w.held != w.balance || w.available("") != 0 || w.balance != 5 && w.balance != 11 {
			t.Fatalf("wrong committed funds: %+v", w)
		}
		return nil
	}))
}

func TestMeterCreditBlocksUnsettledMerge(t *testing.T) {
	src, dst, _, _, _, _ := prepareBusinessMerge(t)
	settlementCheck(t, persist.Save(src.db, meterHoldsPrefix+src.sponsor, map[string]int64{"closed-pending": 1}))
	raw, req := mergePlainInput(t, src.Server)
	result := callMerge(t, dst.admin, "preview", req, raw, 200)
	decideIdentity(&req, result)
	callMerge(t, dst.admin, "preview", req, raw, 409)
	dst.expect(t, 0, "SELECT count(*) FROM kv WHERE k LIKE 'merge/v1/%'")
}

// Split the same finite reservation over out-of-order UTC days and both
// directions. Every prior grant must remain funded after each settlement.
func TestMeterCreditBoundAcrossPartialSettlements(t *testing.T) {
	rng := rand.New(rand.NewPCG(8765, 4321))
	for _, direction := range []string{"upload", "download", "total", "total2", "max"} {
		for sample := range 100 {
			r := meteredRate{Multiplier: 1 + rng.Int64N(100000)}
			if sample%2 == 0 {
				r.Price = 1 + rng.Int64N(1000000)
			} else {
				r.PriceMilli = 1 + rng.Int64N(1_000_000_000)
				if sample%4 == 1 {
					r.Unit = "GB"
				}
			}
			m := meterCredit{Direction: direction, Rate: r}
			days := map[string]meteredOrder{}
			var carry int64
			held := 1 + rng.Int64N(90)
			var last uint64
			for step := range 24 {
				cap, used, gap, e := m.ceiling(days, held)
				if e != nil || gap || cap < last || cap < used || held > 0 && cap == used {
					t.Fatalf("%s case %d step %d: cap=%d old=%d used=%d held=%d rate=%+v error=%v", direction, sample, step, cap, last, used, held, r, e)
				}
				if cap == used {
					break
				}
				last = cap
				n := cap - used
				if step%4 != 3 {
					n = 1 + rng.Uint64N(n)
				}
				key := string('a' + rune(rng.IntN(6)))
				before := days[key]
				next := before
				switch direction {
				case "upload":
					next.RX += n
				case "download":
					next.TX += n
				default:
					rx := rng.Uint64N(n + 1)
					next.RX += rx
					next.TX += n - rx
				}
				cost, c, ok := r.nextCost(before, next, direction, carry)
				if !ok || cost < before.Paid || cost-before.Paid > held {
					t.Fatalf("unfunded %s at step %d", direction, step)
				}
				held -= cost - before.Paid
				carry = c
				next.Paid, next.Cost = cost, cost
				days[key] = next
				if step%6 == 5 {
					held += rng.Int64N(12)
				}
			}
		}
	}
}

func TestMeterCreditOpeningTimeoutReturnsFunds(t *testing.T) {
	f := newMeteredStockSite(t)
	_, err := f.exchange(f.peers["a"], spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", "limits-v1", spec.SharedFeature, spec.ContinuityFeature}}})
	settlementCheck(t, err)
	cmd := grantStock(f.configure(t), f.sponsor, "line-a")
	cmd.ReserveCents = 100
	inventoryPost(t, f.admin, "/metered", cmd, 200)
	assertReserved(t, f.Server, f.sponsor, 200, 100)
	f.expire(t, "a")
	assertReserved(t, f.Server, f.sponsor, 200, 100)
	f.ack(t, "a")
	settlementCheck(t, f.meteredReconcile())
	assertReserved(t, f.Server, f.sponsor, 200, 0)
	inventoryPost(t, f.admin, "/metered", cmd, 200)
	assertReserved(t, f.Server, f.sponsor, 200, 0)
	pools, e := meterPools(f.db)
	if e != nil || len(pools) != 0 {
		t.Fatal("failed deployment left an offline lease", e)
	}
}
