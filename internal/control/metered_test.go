package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestMeteredLateReportsAndUTC(t *testing.T) {
	s, _ := fixture(t)
	now := time.Now().UTC()
	day := func(offset int) string { return now.AddDate(0, 0, offset).Format(time.DateOnly) }
	g := meteredGrant{ID: identity.Random(), Name: "late", Service: "retired", State: "closed",
		Start: day(-60), End: day(-1), Rate: meteredRate{Price: 101, Multiplier: 1000},
		Entries: map[string]string{"a": "one", "ix": "two"}}
	run := func(fn func(*sql.Tx) error) {
		t.Helper()
		if err := s.db.Update(fn); err != nil {
			t.Fatal(err)
		}
	}
	run(func(tx *sql.Tx) error {
		var err error
		g.Account, err = commerceCreate(tx, "late@local.test", []byte("x"), "")
		if err != nil {
			return err
		}
		if err = commerceCredit(tx, g.Account, "test", "fund", "CNY", 200); err != nil {
			return err
		}
		return persist.Save(tx, meteredKey, []meteredGrant{g})
	})
	report := func(offset int, node, listener string, gap bool) {
		run(func(tx *sql.Tx) error {
			return saveBatch(tx, node, spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{
				Day: day(offset), NodeID: node, Role: "entry", ServiceID: g.Service, ListenerID: listener, RX: 1 << 29, Incomplete: gap,
			}}})
		})
	}
	check := func(since string, want int64) {
		t.Helper()
		if err := s.meteredScan(since); err != nil {
			t.Fatal(err)
		}
		var cents int64
		if err := s.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", g.Account).Scan(&cents); err != nil || cents != want {
			t.Fatalf("balance=%d want=%d err=%v", cents, want, err)
		}
	}
	report(-61, "a", "one", false)
	report(0, "a", "one", false)
	report(-40, "a", "two", false) // wrong node
	report(-40, "a", "one", false)
	report(-1, "ix", "two", false)
	report(-2, "ix", "two", true)
	check(day(-1), 150)
	check("", 100)
	report(-40, "ix", "two", false) // late second entry, round the combined bill once
	check("", 49)
	check("", 49)
	report(-40, "a", "one", false)
	check("", 49)
	orders, err := meteredOrders(s.db, g.ID)
	if err != nil || len(orders) != 3 || orders[day(-40)].Paid != 101 || orders[day(-40)].Cost != 151 || !orders[day(-2)].Gap {
		t.Fatal(orders, err)
	}
	// The fast scan does not see this old day, but must still settle debt.
	run(func(tx *sql.Tx) error { return commerceCredit(tx, g.Account, "test", "again", "CNY", 100) })
	check(day(-1), 99)
	check("", 99)
}

func TestMeteredLifecycle(t *testing.T) {
	s, c := fixture(t)
	peer := join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Allow: []string{"10.1.0.1"}, Meter: true, Protocol: "tcp", Paths: []spec.Path{{Entry: "ix"}}}}
	c.Services = []spec.Service{{ID: "line", Name: "我的专线", TemplateID: "t", Target: "private.example:443", Disabled: true}}
	submit(t, s, c, 1)
	var account, other string
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	run := func(fn func(*sql.Tx) error) { t.Helper(); check(s.db.Update(fn)) }
	run(func(tx *sql.Tx) error {
		var e error
		account, e = commerceCreate(tx, "first@local.test", []byte("x"), "")
		if e != nil {
			return e
		}
		other, e = commerceCreate(tx, "other@local.test", []byte("x"), "")
		if e != nil {
			return e
		}
		return commerceCredit(tx, account, "test", "payment", "CNY", 200)
	})
	client := testConsole(t, s)
	admin := client.login(t)
	client.call(t, "GET /metered", "", 401)
	admin.call(t, "GET /portal/metered", "", 401)
	cmd := meteredCommand{Action: "grant", Key: identity.Random(), Service: "line", Account: account, Revision: 2, Rate: meteredRate{Price: 100, Multiplier: 1500}}
	data, _ := json.Marshal(cmd)
	for range 2 {
		admin.call(t, "POST /metered", string(data), 200)
	}
	cmd.Account = other
	bad, _ := json.Marshal(cmd)
	admin.call(t, "POST /metered", string(bad), 409)
	var last spec.Assignment
	ack := func(want int) {
		t.Helper()
		n := spec.NodeStatus{ID: "ix", Drivers: []string{"native"}}
		r, e := s.exchange(peer, spec.Report{Status: n, Applied: last.Generation, Operation: last.Operation})
		check(e)
		if r.Target == nil || len(r.Target.Listeners) != want {
			t.Fatalf("assignment %+v want %d", r.Target, want)
		}
		last = *r.Target
		_, e = s.exchange(peer, spec.Report{Status: n, Applied: last.Generation, Operation: last.Operation})
		check(e)
		check(s.meteredReconcile())
	}
	ack(1)
	snapshot, e := current(s.db)
	check(e)
	if guardMetered(s.db, snapshot.Catalog, c) == nil {
		t.Fatal("rollback not protected")
	}
	grants, e := meteredLoad(s.db)
	check(e)
	if len(grants) != 1 || grants[0].State != "active" {
		t.Fatalf("grant %+v", grants)
	}
	g := grants[0]
	user := func(id string) webClient {
		w := httptest.NewRecorder()
		check(s.commerceSession(w, id))
		u := client
		u.cookie = w.Result().Cookies()[0]
		return u
	}
	a, b := user(account), user(other)
	a.call(t, "GET /metered", "", 401)
	mine, _ := a.call(t, "GET /portal/metered", "", 200)
	theirs, _ := b.call(t, "GET /portal/metered?account="+account, "", 200)
	if !strings.Contains(string(mine), g.ID) || strings.Contains(string(mine), "private.example") || strings.Contains(string(theirs), g.ID) {
		t.Fatal(string(mine), string(theirs))
	}
	day := time.Now().UTC().Format(time.DateOnly)
	sample := spec.Usage{Day: day, NodeID: "ix", Role: "entry", ServiceID: "line", ListenerID: last.Listeners[0].ID, RX: 1 << 29}
	report := func(samples ...spec.Usage) {
		batch := spec.Batch{ID: identity.Random(), Usage: samples}
		for range 2 {
			run(func(tx *sql.Tx) error { return saveBatch(tx, "ix", batch) })
			check(s.meteredReconcile())
		}
	}
	expect := func(balance, due int64, state string) {
		t.Helper()
		var cents int64
		check(s.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", account).Scan(&cents))
		grants, e := meteredLoad(s.db)
		check(e)
		if cents != balance || grants[0].Due != due || grants[0].State != state {
			t.Fatalf("balance %d grant %+v", cents, grants[0])
		}
	}
	expect(200, 0, "active")
	ignored := sample
	ignored.ListenerID = "previous"
	transit := sample
	transit.Role = "transit"
	report(ignored, transit, sample)
	expect(125, 0, "active")
	sample.RX, sample.TX = 0, 1<<29
	report(sample)
	expect(50, 0, "active")
	report(sample)
	expect(50, 75, "stopping")
	ack(0)
	expect(50, 75, "paused")
	run(func(tx *sql.Tx) error { return commerceCredit(tx, account, "test", "recharge", "CNY", 100) })
	check(s.meteredReconcile())
	expect(75, 0, "starting")
	ack(1)
	sample.Incomplete = true
	report(sample)
	expect(75, 0, "active")
	orders, e := meteredOrders(s.db, g.ID)
	check(e)
	if !orders[day].Gap || orders[day].Paid != 225 {
		t.Fatal(orders)
	}
	admin.call(t, "POST /metered", `{"action":"stop","id":"`+g.ID+`"}`, 200)
	check(s.meteredReconcile())
	ack(0)
	expect(75, 0, "closed")
}

func TestMeteredRateAndIsolation(t *testing.T) {
	rate := meteredRate{Price: 101, Multiplier: 1500}
	if v, ok := rate.price(1<<29, 1<<29); !ok || v != 151 {
		t.Fatal(v, ok)
	}
	if _, ok := rate.price(^uint64(0), ^uint64(0)); ok {
		t.Fatal("overflow accepted")
	}
	c := spec.Catalog{Templates: []spec.Template{{ID: "t", Meter: true}}}
	for _, s := range []spec.Service{{ID: "cs-1"}, {ID: "ss-1"}, {ID: "x", Owner: "selfservice-1"}, {ID: "x", Owner: "portal-1"}} {
		s.TemplateID = "t"
		if meteredEligible(c, s) {
			t.Fatal(s)
		}
	}
}
