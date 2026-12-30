package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// All public-shaped IPs below are strings only. The provider transport is
// replaced by the fixed, in-process TLS handler. No DNS or external probe.
const recoveryOld = "45.244.170.1"
const recoveryNew = "45.244.170.2"

func TestAddressRecoveryCounters(t *testing.T) {
	p := addressPolicy{addressWatch: addressWatch{Config: "c", Rule: addressRule{Node: "a", Mode: "auto", Check: "ping", Failures: 3, Seconds: 120, Recoveries: 2, Daily: 1}}}
	in := func(now int64, state, kind string) bool {
		return p.ingest([]nodeProbeEvent{{Node: "a", ID: "ping", Config: "c", Kind: kind, EventID: time.Unix(now, 0).String(), State: state, At: now}}, now, 60)
	}
	if in(1000, "failed", "https") || p.Fail != 0 || in(1010, "failed", "ping") || in(1070, "failed", "ping") || in(1080, "failed", "ping") || in(1080, "failed", "ping") || p.Fail != 3 || !in(1130, "failed", "ping") || in(1190, "failed", "ping") {
		t.Fatal("single incident, dual threshold or URL guard")
	}
	in(1250, "ok", "ping")
	if !p.Incident {
		t.Fatal("premature recovery")
	}
	in(1310, "ok", "ping")
	if p.Incident {
		t.Fatal("no recovery")
	}
	p.Count = 1
	if in(1370, "failed", "ping") || in(1430, "failed", "ping") || in(1490, "failed", "ping") || p.Phase != "alert" {
		t.Fatal("daily maximum")
	}
	p.Request = "x"
	p.response(addressAnswer{RequestID: "x", Charged: true, State: "unchanged"}, 1500)
	if !p.pending() || !p.Charged || p.Phase != "unchanged" {
		t.Fatal("paid unchanged not frozen")
	}
	p.response(addressAnswer{RequestID: "y", State: "changed", Address: recoveryNew}, 1500)
	if p.Phase != "unknown" {
		t.Fatal("uncertain answer accepted")
	}
}

func TestAddressRecoveryIntegration(t *testing.T) {
	testAddressRecoveryIntegration(t, false)
}

func TestAddressRecoveryScopeWithdrawn(t *testing.T) {
	testAddressRecoveryIntegration(t, true)
}

func testAddressRecoveryIntegration(t *testing.T, revoke bool) {
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	const nodeID = "a"
	c.Nodes[0].Address = recoveryOld
	c.Nodes[0].PrimaryIPv4 = recoveryOld
	c.Nodes[0].EgressIP = "10.111.10.11"
	c.Nodes[0].Pool = "24567-24569"
	c.Nodes[0].ReachableFrom = map[string]string{"ix": "10.0.0.32"}
	c.Templates = []spec.Template{{ID: "tpl", Name: "edge", Driver: "native", Protocol: "tcp", Paths: []spec.Path{{Entry: nodeID}}, Allow: []string{"127.0.0.1"}}}
	c.Destinations = []spec.Destination{{ID: "d", Name: "fixed", Target: recoveryOld + ":443"}}
	submit(t, s, c, 1)
	peer := join(t, s, nodeID)
	now := time.Now().UTC().Truncate(time.Second)
	update := func(ip string, when time.Time) {
		t.Helper()
		_, err := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: nodeID, Drivers: []string{"native"}, Resources: &spec.Resources{SampledAt: when, Public: []string{ip}, Addresses: []string{ip}}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	update(recoveryOld, now)
	ep := spec.HealthEndpoint{Kind: "tcping", Target: "45.244.173.2:443"}
	check := healthCheck{healthCheckSpec: healthCheckSpec{ID: "inland", Alias: "domestic", Endpoint: ep, Interval: 60, TimeoutMS: 1000, Failures: 3, Recoveries: 2}, Enabled: true, Config: "cfg"}
	store := func() {
		b := healthBook{Version: 1, Manifest: spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Checks: []spec.HealthEndpoint{ep}}}, Checks: []healthCheck{check}}
		if err := persist.Save(s.db, healthKey(nodeID), b); err != nil {
			t.Fatal(err)
		}
	}
	store()
	grant := selfGrant{Templates: []selfOption{{"tpl", "ingress"}}, Destinations: []selfOption{{"d", "destination"}}, Enabled: true, First: 24567, Last: 24569, Limit: 2}
	g := selfRecord{Version: 1, Binding: selfBinding(c, grant), Grant: grant}
	if g.Binding == "" {
		t.Fatal("test setup")
	}
	if e := persist.Save(s.db, "selfservice/client", g); e != nil {
		t.Fatal(e)
	}
	const secret = "fixture-private-not-sent"
	requests := 0
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload addressOrder
		if e := json.NewDecoder(r.Body).Decode(&payload); e != nil || payload.Operation != "replace_public_ip" || payload.Previous != recoveryOld || payload.Instance != "fixture" || r.Header.Get("Authorization") != "Bearer "+secret || payload.RequestID != r.Header.Get("Idempotency-Key") {
			t.Error("provider scope")
		}
		requests++
		_ = json.NewEncoder(w).Encode(addressAnswer{RequestID: payload.RequestID, State: "changed", Address: recoveryNew, Charged: true})
	}))
	defer provider.Close()
	file := filepath.Join(t.TempDir(), "vendors.json")
	a := addressAdapter{Name: "lab", Instance: "fixture", Node: nodeID, URL: "https://provider.example.org/replace", Address: "45.244.170.5", MaxCost: "2 USD", MayReboot: true}
	raw, _ := json.Marshal([]addressAdapter{a})
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_RECOVERY_PROVIDERS", file)
	adapters, e := addressProviders()
	if e != nil {
		t.Fatal(e)
	}
	rule := addressRule{Node: nodeID, Mode: "auto", Check: "inland", Failures: 3, Seconds: 120, Recoveries: 2, Cooldown: 3600, Daily: 1, AutoSync: true}
	admin := testConsole(t, s).login(t)
	view := func() recoveryOverview {
		raw, _ := admin.call(t, "GET /address-recovery?node=a", "", 200)
		var v recoveryOverview
		if e := json.Unmarshal(raw, &v); e != nil || strings.Contains(string(raw), secret) {
			t.Fatal("unsafe view")
		}
		return v
	}
	v := view()
	if len(v.Checks) != 1 {
		t.Fatal(v)
	}
	command := addressAction{Action: "configure", Rule: rule, Confirm: nodeID, Review: v.Review, Token: secret}
	raw, _ = json.Marshal(command)
	admin.call(t, "POST /address-recovery", string(raw), 200)
	admin.call(t, "POST /address-recovery", string(raw), 409)
	book, e := recoveryPolicies(s.db)
	if e != nil || book[nodeID].Token == secret || book[nodeID].Token == "" {
		t.Fatal("credential not sealed")
	}
	base := time.Unix(book[nodeID].Latest+1, 0).UTC()
	send := func(ctx context.Context, a addressAdapter, token string, order addressOrder) addressAnswer {
		a.URL = provider.URL
		return requestAddress(ctx, provider.Client(), a, token, order)
	}
	tick := func(when time.Time) {
		t.Helper()
		if e := s.recoveryTick(t.Context(), when, adapters, send); e != nil {
			t.Fatal(e)
		}
	}
	for i := range 3 {
		when := base.Add(time.Duration(i) * time.Minute)
		check.History = append(check.History, healthSample{At: when.Unix(), EventID: when.String(), State: "failed"})
		store()
		tick(when)
		if requests != map[bool]int{true: 1}[i == 2] {
			t.Fatal("duplicate or early request", i, view().Status)
		}
	}
	tick(base.Add(121 * time.Second))
	if q := view().Status; q.Phase != "accepted" || !q.Charged {
		t.Fatal("not awaiting interface", q)
	}
	update(recoveryNew, base.Add(122*time.Second))
	if revoke {
		// The supplier has completed a billable change. Revoke its scope
		// after the observation and before the configuration transaction.
		observedAt := base.Add(123 * time.Second)
		saved, e := recoveryPolicies(s.db)
		if e != nil {
			t.Fatal(e)
		}
		pending := saved[nodeID]
		pending.Observed = recoveryNew
		pending.Phase = "observed"
		if e = persist.Save(s.db, addressGuardKey, saved); e != nil {
			t.Fatal(e)
		}
		t.Setenv("HOPAXIS_RECOVERY_PROVIDERS", "")
		if e = applyObservedAddress(s, nodeID, observedAt); e != nil {
			t.Fatal(e)
		}
		if v := view(); v.Status.Phase != "sync_failed" || v.IP != recoveryOld || !v.Status.Charged {
			t.Fatalf("must freeze after provider revocation: %+v", v)
		}
		t.Setenv("HOPAXIS_RECOVERY_PROVIDERS", file)
		tick(observedAt)
		if requests != 1 || view().Status.Phase != "sync_failed" {
			t.Fatal("reinstating a scope must not replay the billable operation")
		}
		retry := view()
		confirm := addressAction{Action: "sync", Rule: rule, Review: retry.Review, Version: retry.Status.Version, Confirm: nodeID, NewIP: recoveryNew}
		if e := s.db.Update(func(tx *sql.Tx) error {
			_, err := s.recoveryChange(tx, confirm, adapters, observedAt)
			return err
		}); e != nil {
			t.Fatal(e)
		}
	} else {
		tick(base.Add(123 * time.Second))
	}
	tick(base.Add(124 * time.Second))
	tick(base.Add(125 * time.Second))
	if q := view().Status; q.Phase != "synced" || q.Previous != recoveryNew {
		t.Fatal(q)
	}
	cur, e := current(s.db)
	if e != nil {
		t.Fatal(e)
	}
	link, e := selfLoad(s.db, "client")
	n, _ := getNode(cur.Catalog, nodeID)
	if e != nil || link.Binding == g.Binding || link.Binding != selfBinding(cur.Catalog, grant) || n.Address != recoveryNew || n.PrimaryIPv4 != recoveryNew || n.EgressIP != c.Nodes[0].EgressIP || n.ReachableFrom["ix"] != "10.0.0.32" || cur.Catalog.Destinations[0].Target != recoveryOld+":443" {
		t.Fatal("wrong scope", e, n)
	}
	if requests != 1 {
		t.Fatal(requests)
	}
	before := view().Status
	reloaded, e := recoveryPolicies(s.db)
	if e != nil {
		t.Fatal(e)
	}
	x := reloaded[nodeID]
	x.Incident = true
	x.Phase = "sending"
	x.Request = "unknown"
	if e = persist.Save(s.db, addressGuardKey, reloaded); e != nil {
		t.Fatal(e)
	}
	tick(base.Add(150 * time.Second))
	tick(base.Add(300 * time.Second))
	if q := view().Status; q.Phase != "unknown" || requests != 1 || !slices.Equal(q.History[:len(before.History)], before.History) {
		t.Fatal("unresolved replay")
	}
	t.Log("three failures across 120s, one TLS provider event, confirmed address synchronized and previous grant rebound; ambiguous restart froze further calls")
}
