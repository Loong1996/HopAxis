package control

import (
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func localExecutorClient(t *testing.T, s *Server, guest webClient, id string) webClient {
	t.Helper()
	reg, e := s.registration(id, false)
	if e != nil {
		t.Fatal(e)
	}
	csr, key, e := identity.CSR(id, "")
	if e != nil {
		t.Fatal(e)
	}
	cert, e := s.enroll(spec.Enrollment{ID: id, CSR: csr, Token: reg["token"].(string)})
	if e != nil {
		t.Fatal(e)
	}
	pair := identity.Pair{Key: key, Cert: cert}
	c, e := pair.TLS()
	if e != nil {
		t.Fatal(e)
	}
	tr := guest.http.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.Certificates = []tls.Certificate{c}
	t.Cleanup(tr.CloseIdleConnections)
	return webClient{base: guest.base, http: &http.Client{Transport: tr, Timeout: 5 * time.Second}}
}

func TestAddressRecoveryDelegatedNode(t *testing.T) {
	testAddressRecoveryDelegatedNode(t, false)
}
func testAddressRecoveryDelegatedNode(t *testing.T, browser bool) {
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	c.Nodes[0].Address = recoveryOld
	c.Nodes[0].PrimaryIPv4 = recoveryOld
	submit(t, s, c, 1)
	peer := join(t, s, "a")
	guest := testConsole(t, s)
	admin := guest.login(t)
	agent := localExecutorClient(t, s, guest, "ix")
	encode := func(v any) string {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	report := func(ip string, at time.Time) {
		_, err := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native"}, Resources: &spec.Resources{SampledAt: at, Public: []string{ip}, Addresses: []string{ip}}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	report(recoveryOld, now)
	agent.call(t, "POST /node/exchange", encode(spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{"native", hostguard.Recovery}}}), 200)
	ep := spec.HealthEndpoint{Kind: "ping", Target: "45.244.173.2"}
	check := healthCheck{healthCheckSpec: healthCheckSpec{ID: "inland", Alias: "test", Endpoint: ep, Interval: 60, TimeoutMS: 1000, Failures: 2, Recoveries: 2}, Enabled: true, Config: "local"}
	store := func() {
		b := healthBook{Version: 1, Manifest: spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Checks: []spec.HealthEndpoint{ep}}}, Checks: []healthCheck{check}}
		if e := persist.Save(s.db, healthKey("a"), b); e != nil {
			t.Fatal(e)
		}
	}
	store()
	a := addressAdapter{Name: "private", Instance: "owned", Node: "a", Executor: "ix", Permit: identity.Hash("per node grant"), MaxCost: "1"}
	file := filepath.Join(t.TempDir(), "preset.json")
	if e := os.WriteFile(file, []byte(encode([]addressAdapter{a})), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOPAXIS_RECOVERY_PROVIDERS", file)
	adapters, e := addressProviders()
	if e != nil {
		t.Fatal(e)
	}
	view := func() recoveryOverview {
		b, _ := admin.call(t, "GET /address-recovery?node=a", "", 200)
		var v recoveryOverview
		if json.Unmarshal(b, &v) != nil || strings.Contains(string(b), a.Permit) {
			t.Fatal("unsafe response")
		}
		return v
	}
	v := view()
	if !v.Ready || v.Executor != "ix" {
		t.Fatal(v)
	}
	if browser {
		guardBrowserFixture(t, s, admin)
		return
	}
	cmd := addressAction{Action: "configure", Rule: addressRule{Node: "a", Check: "inland", Executor: "ix", Failures: 2, Seconds: 30, Mode: "auto", AutoSync: true, Recoveries: 2, Cooldown: 300, Daily: 1}, Review: v.Review, Confirm: "a", Token: "cannot-upload"}
	admin.call(t, "POST /address-recovery", encode(cmd), 422)
	cmd.Token = ""
	admin.call(t, "POST /address-recovery", encode(cmd), 200)
	// Move the initial cursor back to inject two past, synthetic failures.
	book, _ := recoveryPolicies(s.db)
	book["a"].Latest = now.Unix() - 100
	if e = persist.Save(s.db, addressGuardKey, book); e != nil {
		t.Fatal(e)
	}
	for i := range 2 {
		check.History = append(check.History, healthSample{At: now.Unix() - 60 + 60*int64(i), EventID: identity.Random(), State: "failed"})
	}
	store()
	tick := func(offset int) {
		if err := s.recoveryTick(t.Context(), now.Add(time.Duration(offset)*time.Second), adapters, nil); err != nil {
			t.Fatal(err)
		}
	}
	tick(0)
	if got := view().Status; got.Phase != "queued" || got.Count != 1 {
		t.Fatal(got)
	}
	const path = "POST /node/address-recovery"
	q := hostguard.Poll{Node: "a", Permit: a.Permit}
	admin.call(t, path, encode(q), 403)
	agent.call(t, path, encode(hostguard.Poll{Node: "a", Permit: identity.Hash("wrong")}), 403)
	b, _ := agent.call(t, path, encode(q), 200)
	var claim hostguard.Claim
	if json.Unmarshal(b, &claim) != nil || claim.Order == nil || claim.Order.Previous != recoveryOld || claim.Executor != "ix" || claim.Node != "a" {
		t.Fatal(string(b))
	}
	b, _ = agent.call(t, path, encode(q), 200)
	if strings.Contains(string(b), claim.Order.RequestID) {
		t.Fatal("duplicate dispatch")
	}
	q.Result = &hostguard.Answer{State: "changed", RequestID: claim.Order.RequestID, Address: "127.0.0.1", Charged: true}
	agent.call(t, path, encode(q), 422)
	q.Result.Address = recoveryNew
	agent.call(t, path, encode(q), 200)
	received := view()
	agent.call(t, path, encode(q), 200)
	if v := view(); v.Status.Phase != "accepted" || !v.Status.Charged || v.IP != recoveryOld || v.Status.Version != received.Status.Version {
		t.Fatal(v)
	}
	tick(1)
	if v := view(); v.IP != recoveryOld || v.Status.Phase != "accepted" {
		t.Fatal(v)
	}
	report(recoveryNew, now.Add(2*time.Second))
	tick(3)
	tick(4)
	tick(5)
	if v := view(); v.IP != recoveryNew || v.Status.Phase != "synced" || v.Status.Rule.Mode != "off" {
		t.Fatal(v)
	}
	b, _ = admin.call(t, "GET /audit", "", 200)
	if !strings.Contains(string(b), "address_claimed") || !strings.Contains(string(b), "address_result_accepted") || strings.Contains(string(b), a.Permit) {
		t.Fatal("missing audit or permit leak")
	}
}

func TestAddressRecoveryLateReceipt(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	now := time.Now().UTC()
	a := addressAdapter{Name: "local", Node: "a", Executor: "ix", Instance: "lab", Permit: identity.Hash("consent"), MaxCost: "0"}
	raw, _ := json.Marshal([]addressAdapter{a})
	path := filepath.Join(t.TempDir(), "preset.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_RECOVERY_PROVIDERS", path)
	p := &addressPolicy{ExecutorKey: "test-key", Adapter: memberHash(a), ClaimedAt: now.Unix() - 65, addressWatch: addressWatch{Request: identity.Random(), Phase: "claimed", Previous: recoveryOld, Rule: addressRule{Node: "a", Executor: "ix", Mode: "auto", AutoSync: true}}}
	if err := persist.Save(s.db, addressGuardKey, addressBook{"a": p}); err != nil {
		t.Fatal(err)
	}
	if err := s.recoveryTick(t.Context(), now, nil, nil); err != nil {
		t.Fatal(err)
	}
	q := hostguard.Poll{Node: "a", Permit: a.Permit, Result: &hostguard.Answer{RequestID: p.Request, State: "changed", Charged: true, Address: recoveryNew}}
	for range 2 {
		if err := s.db.Update(func(tx *sql.Tx) error {
			_, err := claimAddress(tx, "ix", "test-key", q, now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	b, e := recoveryPolicies(s.db)
	if e != nil {
		t.Fatal(e)
	}
	x := b["a"]
	if x.Phase != "unknown" || !x.Charged || !x.Received || x.Replacement != recoveryNew || x.Observed != "" || len(x.History) != 2 {
		t.Fatal("late receipt lost or automatically applied", x)
	}
}

func TestAddressRecoveryPresetScope(t *testing.T) {
	a := addressAdapter{Instance: "lab", Node: "a", Executor: "ix", Name: "fixed", Permit: identity.Hash("local"), MaxCost: "0"}
	if !a.valid() {
		t.Fatal("expected private preset")
	}
	a.URL = "https://local.invalid/"
	if a.valid() {
		t.Fatal("executor cannot accept a caller URL")
	}
	a.URL = ""
	a.Address = "10.0.0.2"
	if a.valid() {
		t.Fatal("executor cannot accept a caller address")
	}
}
