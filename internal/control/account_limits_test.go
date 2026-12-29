package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"math"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAccountLimitsHTTPAndMultiNodeQuota(t *testing.T) {
	s, c := fixture(t)
	c.Nodes[0].Pool = "20001-20003"
	c.Destinations = []spec.Destination{{ID: "d", Name: "internal", Target: "private.test:443"}}
	c.Templates = []spec.Template{
		{ID: "dual", Driver: "native", Meter: true, Allow: []string{"192.0.2.1"}, Protocol: "both", Paths: []spec.Path{{Entry: "a"}, {Entry: "ix"}}},
		{ID: "unmetered", Driver: "native", Allow: []string{"192.0.2.1"}, Protocol: "tcp", Paths: []spec.Path{{Entry: "ix"}}},
	}
	submit(t, s, c, 1)
	guest := testConsole(t, s)
	guest.call(t, "GET /account-limits", "", 401)
	guest.call(t, "POST /account-limits", "{}", 401)
	guest.call(t, "GET /portal/account-limits", "", 401)
	admin := guest.login(t)
	peers := map[string]*x509.Certificate{"a": join(t, s, "a"), "ix": join(t, s, "ix")}
	current := map[string]*spec.Report{}
	exchange := func(id string, batch *spec.Batch) spec.Reply {
		t.Helper()
		r := current[id]
		r.Batch = batch
		reply, e := s.exchange(peers[id], *r)
		if e != nil {
			t.Fatal(e)
		}
		if batch != nil && reply.Ack != batch.ID {
			t.Fatal("missing batch receipt")
		}
		return reply
	}
	for id := range peers {
		current[id] = &spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1"}}}
		exchange(id, nil)
	}
	var buyer, other, unmetered string
	err := s.db.Update(func(tx *sql.Tx) error {
		var e error
		if buyer, e = commerceCreate(tx, "alice@example.test", []byte("test"), ""); e != nil {
			return e
		}
		if other, e = commerceCreate(tx, "bob@example.test", []byte("other"), ""); e != nil {
			return e
		}
		if e = commerceCredit(tx, buyer, "test", "one", "CNY", 555); e != nil {
			return e
		}
		off, e := commerceOffer(tx, commercePlan{Name: "plain", Price: 100, Days: 1, Template: "unmetered", Destination: "d", Public: true})
		if e != nil {
			return e
		}
		unmetered = off.(commercePlan).ID
		paid, e := commerceOffer(tx, commercePlan{Name: "across", Price: 100, Days: 1, Template: "dual", Destination: "d", Public: true})
		if e != nil {
			return e
		}
		_, e = commercePurchaseTx(tx, buyer, commercePurchase{Plan: paid.(commercePlan).ID, Key: identity.Random(), Version: "0"}, "purchase")
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := map[string]spec.Listener{}
	d, e := active(s.db)
	if e != nil || len(d.Job.Nodes) != 2 {
		t.Fatal(d.Job, e)
	}
	for _, id := range d.Job.Nodes {
		target := exchange(id, nil).Target
		if target == nil || len(target.Listeners) != 1 {
			t.Fatal("missing subscription assignment", id)
		}
		lines[id] = target.Listeners[0]
		r := current[id]
		r.Operation, r.Applied = target.Operation, target.Generation
		exchange(id, nil)
	}
	if e = s.commerceReconcile(); e != nil {
		t.Fatal(e)
	}
	read := func() accountLimitSummary {
		t.Helper()
		b, _ := admin.call(t, "GET /account-limits", "", 200)
		var rows []accountLimitSummary
		if json.Unmarshal(b, &rows) != nil || len(rows) != 2 {
			t.Fatalf("unexpected reports %s", b)
		}
		for _, row := range rows {
			if row.Account == buyer {
				return row
			}
		}
		t.Fatal("missing buyer")
		return accountLimitSummary{}
	}
	post := func(rule accountLimitRule, status int) accountLimitRule {
		t.Helper()
		b, _ := json.Marshal(rule)
		out, _ := admin.call(t, "POST /account-limits", string(b), status)
		if status == 200 {
			if err := json.Unmarshal(out, &rule); err != nil {
				t.Fatal(err)
			}
		}
		return rule
	}
	rule := read().accountLimitRule
	rule.Enabled, rule.QuotaBytes, rule.MultiplierMilli, rule.Cycle = true, 90, 1500, "daily"
	post(rule, 409) // legacy Nodes must not silently accept a policy
	if read().Enabled {
		t.Fatal("failed edit published")
	}
	for id, r := range current {
		r.Status.Drivers = append(r.Status.Drivers, spec.AccountLimitFeature)
		exchange(id, nil)
	}
	saved := post(rule, 200)
	post(rule, 409)
	if e = s.db.Update(func(tx *sql.Tx) error {
		_, err := commercePurchaseTx(tx, buyer, commercePurchase{Plan: unmetered, Key: identity.Random(), Version: "0"}, "purchase")
		return err
	}); e == nil || !strings.Contains(e.Error(), "入口计量") {
		t.Fatal("unmetered purchase escaped policy", e)
	}
	for id, r := range current {
		reply := exchange(id, nil)
		if len(reply.AccountLimits) != 1 || !slices.Equal(reply.AccountLimits[0].Entries, []string{lines[id].ID}) || reply.Target != nil {
			t.Fatal("wrong node scope", reply)
		}
		r.AccountLimits = &spec.AccountReport{Pools: []spec.AccountSample{{Pool: reply.AccountLimits[0].Pool, Epoch: "one", Entries: 1, Bytes: 1 << 30}}}
		exchange(id, nil)
	}
	if row := read(); row.Pending || row.Missing != 2 || row.Confirmed != 2 || row.Used != 0 {
		t.Fatal("live counters charged or wrong acknowledgements", row)
	}
	now := time.Now().UTC()
	sample := func(id string, offset int, rx, tx uint64) spec.Usage {
		return spec.Usage{Day: now.AddDate(0, 0, offset).Format(time.DateOnly), Role: "entry", NodeID: id, ServiceID: lines[id].ServiceID, ListenerID: lines[id].ID, RX: rx, TX: tx}
	}
	wrong := sample("a", 0, 200, 300)
	wrong.ListenerID = lines["ix"].ID
	transit := sample("a", 0, 555, 500)
	transit.Role = "transit"
	one := &spec.Batch{ID: identity.Random(), Usage: []spec.Usage{sample("a", 0, 20, 20), sample("a", -1, 500, 500), wrong, transit}}
	for range 2 {
		if reply := exchange("a", one); reply.AccountLimits[0].Paused {
			t.Fatal("double counted batch")
		}
	}
	if row := read(); row.Used != 60 || row.Remaining != 30 || row.Missing != 1 {
		t.Fatal(row)
	}
	ix := sample("ix", 0, 10, 10)
	ix.Incomplete = true
	if reply := exchange("ix", &spec.Batch{ID: identity.Random(), Usage: []spec.Usage{ix}}); !reply.AccountLimits[0].Paused {
		t.Fatal("threshold did not pause")
	}
	if reply := exchange("a", nil); !reply.AccountLimits[0].Paused || reply.Target != nil {
		t.Fatal("peer did not receive pause")
	}
	if row := read(); !row.Paused || !row.Pending || !row.Gap || row.Used != 90 || row.Missing != 0 {
		t.Fatal(row)
	}
	for id, r := range current {
		r.AccountLimits.Pools[0].Paused = true
		exchange(id, nil)
	}
	if read().Pending {
		t.Fatal("new policy not acknowledged")
	}
	user := func(id string) webClient {
		w := httptest.NewRecorder()
		if err := s.commerceSession(w, id); err != nil {
			t.Fatal(err)
		}
		client := guest
		client.cookie = w.Result().Cookies()[0]
		return client
	}
	user(buyer).call(t, "GET /account-limits", "", 401)
	mine, _ := user(buyer).call(t, "GET /portal/account-limits", "", 200)
	theirs, _ := user(other).call(t, "GET /portal/account-limits?account="+buyer, "", 200)
	if !strings.Contains(string(mine), `"used":90`) || strings.Contains(string(theirs), buyer) {
		t.Fatal(string(mine), string(theirs))
	}
	for _, secret := range []string{"private.test", "@example.test", lines["ix"].ID, lines["a"].ServiceID, `"nodes"`, `"confirmed"`} {
		if strings.Contains(string(mine), secret) {
			t.Fatal("internal information in portal", secret)
		}
	}
	var balance int
	if e = s.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", buyer).Scan(&balance); e != nil || balance != 455 {
		t.Fatal("changed monetary balance", balance, e)
	}
	// Force a cold projection. The acknowledged replay is already in usage.
	s.mu.Lock()
	s.accountLimits = nil
	s.mu.Unlock()
	if !exchange("a", one).AccountLimits[0].Paused || read().Used != 90 {
		t.Fatal("lost quota on restart")
	}
	// The next day a late old sample is ignored even when received first.
	s.mu.Lock()
	e = s.db.Update(func(tx *sql.Tx) error {
		a, err := s.accountRuntime(tx, now.AddDate(0, 0, 1), deployment{}, one, true)
		if err != nil {
			return err
		}
		p := a.pools[buyer]
		if p.used() != 0 || p.instruction("a").Paused {
			t.Error("no UTC reset")
		}
		a.add(sample("ix", 0, 99, 99))
		if p.used() != 0 {
			t.Error("late report charged to wrong cycle")
		}
		return nil
	})
	s.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	saved.Enabled = false
	post(saved, 200)
	if reply := exchange("a", nil); len(reply.AccountLimits) != 0 || !slices.Contains(reply.Features, spec.AccountLimitFeature) {
		t.Fatal("missing explicit clear")
	}
}

func TestAccountLimitsRateAcrossNodes(t *testing.T) {
	p := accountPool{rule: accountLimitRule{Dynamic: &spec.DynamicLimit{TriggerSeconds: 4, TriggerMbps: 10, LimitMbps: 6, ReleaseSeconds: 6, ReleaseMbps: 3}},
		nodes: map[string]*accountFeedback{"a": {entries: []string{"s1", "s2"}}, "b": {entries: []string{"s3"}}}}
	now := time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC)
	report := func(node string, sec int, count uint64, cap uint64) bool {
		return p.observe(node, spec.AccountSample{Epoch: "e", Bytes: count, Entries: len(p.nodes[node].entries), BytesPerSecond: cap}, now.Add(time.Duration(sec)*time.Second))
	}
	const rate = 375000
	if report("a", 0, 0, 0) || report("b", 0, 0, 0) || report("a", 4, 2500000, 0) || !report("b", 4, 2500000, 0) {
		t.Fatal("two 5 Mbit/s entries did not trigger")
	}
	if p.cap() != rate || p.mbps != 10 {
		t.Fatal("shared cap", p.cap(), p.mbps)
	}
	if report("a", 6, 2500000, rate) || report("b", 6, 2500000, rate) || report("a", 14, 2500000, rate) {
		t.Fatal("recovered without complete samples")
	}
	if p.observe("b", spec.AccountSample{}, now.Add(14*time.Second)) {
		t.Fatal("recovered on missing data")
	}
	if report("a", 16, 2500000, rate) || report("b", 16, 2500000, rate) || report("a", 20, 2500000, rate) || report("b", 20, 2500000, rate) {
		t.Fatal("recovered before a clean release window")
	}
	if report("a", 22, 2500000, rate) || !report("b", 22, 2500000, rate) || p.cap() != 0 {
		t.Fatal("expected recovery after clean low interval")
	}
	if report("a", 24, 2500000, 0) || report("b", 24, 2500000, 0) || report("a", 50, 1<<30, 0) || report("b", 50, 1<<30, 0) || p.state.Limited {
		t.Fatal("offline backlog triggered shaping")
	}
	p.observe("b", spec.AccountSample{}, now.Add(51*time.Second))
	if report("a", 52, 2<<30, 0) || report("a", 55, 3<<30, 0) || report("b", 55, 1<<30, 0) || report("a", 59, 3<<30, 0) || report("b", 59, 1<<30, 0) {
		t.Fatal("traffic before a missing Node returned biased the new window")
	}
}

func TestAccountLimitsExactOwnershipAndHistory(t *testing.T) {
	s := scaleServer(t)
	err := s.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, "selfservice/u", selfRecord{Owned: map[string]bool{"ss-1": true}}); err != nil {
			return err
		}
		if err := persist.Save(tx, meteredKey, []meteredGrant{{ID: "g", Account: "u", Service: "m", State: "active", Entries: map[string]string{"x": "l2"}}}); err != nil {
			return err
		}
		snap := snapshot{Catalog: spec.Catalog{Services: []spec.Service{
			{ID: "ss-1", Owner: "selfservice-u"}, {ID: "ss-2", Owner: "selfservice-u"}, {ID: "m", Owner: "metered-g"}, {ID: "fake", Owner: "portal-u"},
		}}}
		for id, sid := range map[string]string{"l1": "ss-1", "l2": "m", "forged": "ss-2", "old": "m", "fake": "fake"} {
			snap.Plan.Listeners = append(snap.Plan.Listeners, spec.Listener{ID: id, NodeID: "x", ServiceID: sid, Role: "entry", Meter: true})
		}
		pool := &accountPool{rule: accountLimitRule{Account: "u", MultiplierMilli: 1500}, state: accountPoolState{Entries: map[string]accountEntry{}}, nodes: map[string]*accountFeedback{}, reported: map[string]bool{}, unsupported: map[string]bool{}}
		project := func(cur snapshot) (*accountLimitRuntime, error) {
			pool.nodes = map[string]*accountFeedback{}
			a := &accountLimitRuntime{day: "2028-02-29", pools: map[string]*accountPool{"u": pool}, byNode: map[string][]*accountPool{}, byEntry: map[string]*accountPool{}}
			return a, a.bind(tx, cur)
		}
		a, err := project(snap)
		if err != nil {
			return err
		}
		if !slices.Equal(pool.nodes["x"].entries, []string{"l1", "l2"}) {
			t.Fatal("invalid ownership", pool.nodes)
		}
		a.add(spec.Usage{Role: "entry", NodeID: "x", ServiceID: "m", ListenerID: "l2", Day: a.day, RX: 1})
		a, err = project(snapshot{})
		if err != nil {
			return err
		}
		a.add(spec.Usage{Role: "entry", NodeID: "x", ServiceID: "ss-1", ListenerID: "l1", Day: a.day, TX: 1})
		if pool.used() != 3 || len(a.byNode) != 0 {
			t.Fatal("removed entry lost history or rounded separately", pool.used())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAccountLimitsValidationAndRounding(t *testing.T) {
	rule := accountLimitRule{Account: "x", Enabled: true, QuotaBytes: 1, Direction: "total", MultiplierMilli: 1000, Cycle: "monthly", ResetDay: 31}
	if e := rule.validate(); e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*accountLimitRule){
		func(r *accountLimitRule) { r.MultiplierMilli = 0 }, func(r *accountLimitRule) { r.QuotaBytes = 0 },
		func(r *accountLimitRule) { r.Direction = "other" }, func(r *accountLimitRule) { r.Cycle = "yearly" },
		func(r *accountLimitRule) { r.Dynamic = &spec.DynamicLimit{Interface: "eth0"} },
	} {
		invalid := rule
		change(&invalid)
		if invalid.validate() == nil {
			t.Fatal("accepted", invalid)
		}
	}
	p := accountPool{rule: rule, rx: 4, tx: 6}
	for dir, want := range map[string]uint64{"max": 6, "upload": 4, "download": 6, "total": 10} {
		p.rule.Direction = dir
		if p.used() != want {
			t.Fatal(dir, p.used())
		}
	}
	p.rule.MultiplierMilli = 1000000
	p.rx, p.tx = math.MaxUint64, math.MaxUint64
	if p.used() != math.MaxUint64 {
		t.Fatal("wrapped usage")
	}
}
