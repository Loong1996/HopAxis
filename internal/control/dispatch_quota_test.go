package control

import (
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestDispatchQuotaWindows(t *testing.T) {
	for _, tc := range []struct{ cycle, at, start, end string }{
		{"monthly", "2028-02-29T07:59:59+08:00", "2028-01-31", "2028-02-29"},
		{"monthly", "2028-02-29T08:00:00+08:00", "2028-02-29", "2028-03-31"},
		{"monthly", "2027-03-02T00:00:00Z", "2027-02-28", "2027-03-31"},
		{"monthly", "2027-01-01T00:00:00Z", "2026-12-31", "2027-01-31"},
		{"weekly", "2027-01-03T23:59:59Z", "2026-12-28", "2027-01-04"},
		{"weekly", "2027-01-04T00:00:00Z", "2027-01-04", "2027-01-11"},
		{"daily", "2027-01-04T01:00:00+08:00", "2027-01-03", "2027-01-04"},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		start, end := (dispatchRule{ResetDay: 31, Cycle: tc.cycle}).window(at)
		if start != tc.start || end != tc.end {
			t.Errorf("%s: %s %s", tc.at, start, end)
		}
	}
}

func TestDispatchQuotaDirection(t *testing.T) {
	for direction, want := range map[string]uint64{"both": 11, "max": 7, "rx": 4, "tx": 7} {
		d := dispatchReport{dispatchRule: dispatchRule{QuotaBytes: 11, Threshold: 90, Direction: direction}}
		d.add(3, 1, false)
		d.add(1, 6, false)
		d.calculate()
		if d.Used != want || d.Limit != 10 || d.Gap {
			t.Fatal(d)
		}
	}
	d := dispatchReport{dispatchRule: dispatchRule{Direction: "both"}}
	d.add(math.MaxUint64, 1, false)
	d.calculate()
	if !d.Gap {
		t.Fatal("wrapped combined count")
	}
	d = dispatchReport{}
	d.add(math.MaxUint64, 0, false)
	d.add(1, 0, false)
	if !d.Gap {
		t.Fatal("wrapped interface count")
	}
}

func TestDispatchQuotaLifecycle(t *testing.T) {
	s, c := fixture(t)
	guest := testConsole(t, s)
	guest.call(t, "GET /dispatch-quota", "", 401)
	guest.call(t, "POST /dispatch-quota", "{}", 401)
	admin := guest.login(t)
	read := func() []dispatchReport {
		t.Helper()
		b, _ := admin.call(t, "GET /dispatch-quota", "", 200)
		var out []dispatchReport
		if err := json.Unmarshal(b, &out); err != nil || len(out) != 2 {
			t.Fatalf("bad output %s", b)
		}
		return out
	}
	post := func(rule dispatchRule, code int) dispatchRule {
		t.Helper()
		b, _ := json.Marshal(rule)
		out, _ := admin.call(t, "POST /dispatch-quota", string(b), code)
		if code == 200 {
			if err := json.Unmarshal(out, &rule); err != nil {
				t.Fatal(err)
			}
		}
		return rule
	}
	check := func(at string, want bool) {
		t.Helper()
		now, err := time.Parse(time.DateOnly, at)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := s.excludedNodes(s.db, now)
		if err != nil || ids["ix"] != want || ids["a"] {
			t.Fatalf("%s: %v %v", at, ids, err)
		}
	}
	save := func(id string, usage ...spec.Usage) {
		t.Helper()
		if err := s.db.Update(func(tx *sql.Tx) error {
			return saveBatch(tx, "ix", spec.Batch{ID: id, Usage: usage})
		}); err != nil {
			t.Fatal(err)
		}
	}
	host := func(day, iface string, rx, tx uint64, gap bool) spec.Usage {
		return spec.Usage{NodeID: "ix", Day: day, ListenerID: iface, Role: "host", RX: rx, TX: tx, Incomplete: gap}
	}
	first := "2027-01-15"
	save("firstbatch", host("2027-01-14", "wan", 300, 500, true), host(first, "wan", 35, 44, false),
		host("2027-03-16", "wan", 500, 500, false),
		spec.Usage{NodeID: "ix", Day: first, Role: "entry", RX: 500},
		spec.Usage{NodeID: "ix", Day: first, Role: "transit", TX: 600, Incomplete: true})
	check(first, false)
	out := read()
	if out[0].Enabled || out[1].Enabled || out[1].Node != "ix" {
		t.Fatal(out)
	}
	rule := dispatchRule{Node: "ix", Enabled: true, QuotaBytes: 100, Threshold: 80, Cycle: "monthly", ResetDay: 15, Direction: "both"}
	for _, mutate := range []func(*dispatchRule){
		func(r *dispatchRule) { r.Threshold = 101 }, func(r *dispatchRule) { r.Threshold = 0 },
		func(r *dispatchRule) { r.QuotaBytes = 0 }, func(r *dispatchRule) { r.QuotaBytes = 1 << 53 },
		func(r *dispatchRule) { r.ResetDay = 32 }, func(r *dispatchRule) { r.Cycle = "yearly" },
		func(r *dispatchRule) { r.Direction = "entry" },
	} {
		bad := rule
		mutate(&bad)
		post(bad, 422)
	}
	bad := rule
	bad.Node = "unknown"
	post(bad, 404)
	currentRule := post(rule, 200)
	post(rule, 409)
	check(first, false)
	sample := host(first, "lan", 0, 1, false)
	save("nextbatch", sample)
	save("nextbatch", sample)
	if err := s.db.Update(func(tx *sql.Tx) error {
		ids, err := s.excludedNodes(tx, time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC))
		if err == nil && !ids["ix"] {
			t.Error("exact threshold did not exclude")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	save("gapbatch", host(first, "wan", 0, 0, true))
	check("2027-02-14", true)
	check("2027-02-15", false)
	save("badbatch", host("2027-02-15", "wan", 100, 100, true), host("2027-02-15", "lan", 200, 20, false))
	check("2027-02-16", false)
	check("2027-03-15", false)
	check("2027-03-16", true)
	currentRule.Enabled = false
	post(currentRule, 200)
	check("2027-03-16", false)
	cur, err := current(s.db)
	if err != nil || cur.Revision != 1 || len(cur.Catalog.Nodes) != 2 {
		t.Fatal("catalog changed", err)
	}
	c.Nodes = c.Nodes[:1]
	submit(t, s, c, 1)
	submit(t, s, cur.Catalog, 2)
	if read()[1].Version != 0 {
		t.Fatal("recycled ID inherited a policy")
	}
}

func TestDispatchQuotaFixedPaths(t *testing.T) {
	plan := spec.Plan{Routes: []spec.Route{
		{Entry: "a", Via: []string{"ix"}, ListenerIDs: []string{"fixed"}},
		{Entry: "a", Exits: []spec.ExitBranch{{NodeID: "ix", ListenerID: "single"}}},
		{Entry: "a", Exits: []spec.ExitBranch{{NodeID: "ix", ListenerID: "branch"}, {NodeID: "alt", ListenerID: "other"}}},
		{Entry: "b", Exits: []spec.ExitBranch{{NodeID: "ix", ListenerID: "unrelated"}, {NodeID: "alt", ListenerID: "backup"}}},
	}}
	got := blockedForEntry("a", map[string]bool{"ix": true}, plan, plan)
	if !slices.Equal(got, []string{"branch"}) {
		t.Fatal("unexpected listener mask", got)
	}
}

func TestDispatchQuotaMeterError(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "ix")
	rule := dispatchRule{Node: "ix", Enabled: true, QuotaBytes: 5, Threshold: 100, Cycle: "daily", ResetDay: 1, Direction: "tx"}
	body, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	testConsole(t, s).login(t).call(t, "POST /dispatch-quota", string(body), 200)
	now := time.Now().UTC()
	report := spec.Report{Status: spec.NodeStatus{ID: "ix", MeterError: "unavailable"},
		Batch: &spec.Batch{ID: "host-report", Usage: []spec.Usage{{NodeID: "ix", Day: now.Format(time.DateOnly), Role: "host", ListenerID: "wan", TX: 5}}}}
	for _, want := range []bool{false, true} {
		if _, err := s.exchange(peer, report); err != nil {
			t.Fatal(err)
		}
		ids, err := s.excludedNodes(s.db, now)
		if err != nil || ids["ix"] != want {
			t.Fatal(ids, err)
		}
		report.Status.MeterError = ""
		report.Batch = nil
	}
}

func TestVendorDispatchLedger(t *testing.T) {
	s, c := fixture(t)
	admin := testConsole(t, s).login(t)
	c.Mappings = append(c.Mappings, spec.Mapping{ID: "supplier", Pool: "hk", Protocol: "both", Endpoint: "ix.example.net:19000", Target: "test.example.org:443", Confirmed: true})
	submit(t, s, c, 1)
	rule := dispatchRule{Node: "@hk", Enabled: true, QuotaBytes: 100, Threshold: 80, WarnThreshold: 70, StopThreshold: 95, Cycle: "monthly", ResetDay: 1, Direction: "both"}
	send := func(code int) { b, _ := json.Marshal(rule); admin.call(t, "POST /dispatch-quota", string(b), code) }
	rule.IncludeEntries = true
	send(422)
	rule.IncludeEntries = false
	send(200)
	now := time.Now().UTC()
	if err := s.db.Update(func(tx *sql.Tx) error {
		return saveBatch(tx, "a", spec.Batch{ID: "untrusted-pool", Usage: []spec.Usage{{NodeID: "a", ListenerID: "vendor/@hk", Day: now.Format(time.DateOnly), Role: "transit", RX: 300}}})
	}); err == nil {
		t.Fatal("unassigned vendor meter accepted")
	}
	for _, id := range []string{"a", "ix"} {
		err := s.db.Update(func(tx *sql.Tx) error {
			if err := hydrate(tx, &spec.Assignment{Listeners: []spec.Listener{{NodeID: id, Role: "entry", Protocol: "tcp", Native: &spec.NativeRoute{Branches: []spec.ExitBranch{{NodeID: "@hk", Mapping: "supplier"}}}}}}); err != nil {
				return err
			}
			return saveBatch(tx, id, spec.Batch{ID: "vendor-meter-" + id, Usage: []spec.Usage{
				{NodeID: id, Day: now.Format(time.DateOnly), Role: "host", ListenerID: "wan", RX: 300},
				{NodeID: id, Day: now.Format(time.DateOnly), Role: "transit", ListenerID: "vendor/@hk", RX: 30, TX: 18},
			}})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	b, _ := admin.call(t, "GET /dispatch-quota", "", 200)
	var out []dispatchReport
	if err := json.Unmarshal(b, &out); err != nil || len(out) != 3 || out[2].Node != "@hk" || out[2].Used != 96 || !out[2].Stopped || out[0].Used != 300 {
		t.Fatal(string(b), err)
	}
	alerts := map[string]string{}
	opsBillConditions(nil, spec.State{Catalog: c}, map[string]*dispatchReport{"@hk": &out[2]}, now, alerts)
	if alerts["host-traffic/@hk"] == "" {
		t.Fatal("provider quota alert missing")
	}
}
