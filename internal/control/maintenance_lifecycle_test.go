package control

import (
	"crypto/x509"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func lifecycleBeat(t *testing.T, s *Server, peer *x509.Certificate, version string, ack *spec.MaintenanceReceipt) spec.Reply {
	t.Helper()
	r := spec.Report{Status: spec.NodeStatus{ID: peer.Subject.CommonName, Drivers: []string{"native", "maint-v1", "updates-v1", spec.ManagementRelayFeature, spec.LifecycleFeature}, Version: version}, Maintenance: ack}
	reply, e := s.exchange(peer, r)
	if e != nil {
		t.Fatal(e)
	}
	return reply
}
func lifecyclePost(t *testing.T, c webClient, path string, q map[string]any, code int) []byte {
	t.Helper()
	q["password"] = "testing-credential-2026"
	q["confirm"] = true
	data, _ := c.call(t, "POST "+path, requestJSON(t, q), code)
	return data
}

func TestLifecycleWavesAndVersionGuard(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	a, b := join(t, s, "a"), join(t, s, "ix")
	c := testConsole(t, s).login(t)
	before, after := "v2.4.0", "v2.3.0"
	for _, peer := range []*x509.Certificate{a, b} {
		lifecycleBeat(t, s, peer, before, nil)
	}
	target := maintRequest{Action: "downgrade", Nodes: []string{"a", "ix"}, Version: after, Expected: map[string]maintenanceSelection{"a": {Current: before}, "ix": {Current: before}}}
	c.call(t, "POST /maintenance", requestJSON(t, target), 422)
	c.call(t, "POST /maintenance/waves", requestJSON(t, map[string]any{"request": target, "confirm": true}), 403)
	data := lifecyclePost(t, c, "/maintenance/waves", map[string]any{"request": target, "size": 1}, 200)
	var p wavePlan
	if json.Unmarshal(data, &p) != nil || p.Sent != 1 || p.Interval != 15 || p.Keys != nil {
		t.Fatal(string(data))
	}
	if e := s.readyToUpdate(s.db, 1); e == nil {
		t.Fatal("rolling update not fenced")
	}
	task := lifecycleBeat(t, s, a, before, nil).Maintenance
	if task == nil || task.Version != after || lifecycleBeat(t, s, b, before, nil).Maintenance != nil {
		t.Fatal("incorrect first wave")
	}
	lifecycleBeat(t, s, a, after, &spec.MaintenanceReceipt{ID: task.ID, Version: after})
	now := time.Now()
	for _, sec := range []int{0, 14, 16} {
		if e := s.advanceWave(now.Add(time.Duration(sec) * time.Second)); e != nil {
			t.Fatal(e)
		}
		task = lifecycleBeat(t, s, b, before, nil).Maintenance
		if (task != nil) != (sec == 16) {
			t.Fatal("incorrect interval", sec)
		}
	}
	lifecycleBeat(t, s, b, before, &spec.MaintenanceReceipt{ID: task.ID, Error: "故障"})
	if e := s.advanceWave(now.Add(17 * time.Second)); e != nil {
		t.Fatal(e)
	}
	if p, e := currentWave(s.db); e != nil || p.Status != "failed" || !strings.Contains(p.Detail, "ix") {
		t.Fatal(p, e)
	}
	target.Action = "upgrade"
	target.Version = "v2.5.0"
	target.Expected["a"] = maintenanceSelection{Current: after}
	data = lifecyclePost(t, c, "/maintenance/waves", map[string]any{"request": target}, 200)
	if json.Unmarshal(data, &p) != nil || p.Size != 5 {
		t.Fatal(string(data))
	}
	lifecyclePost(t, c, "/maintenance/waves/stop", map[string]any{"id": p.ID}, 200)
	if p, e := currentWave(s.db); e != nil || p.Status != "stopped" {
		t.Fatal(p, e)
	}
}
func TestLifecycleRemovalAndRecovery(t *testing.T) {
	s, catalog := fixture(t)
	a, b := join(t, s, "a"), join(t, s, "ix")
	lifecycleBeat(t, s, a, "v2.4.0", nil)
	c := testConsole(t, s).login(t)
	get := func(id string) removalView {
		raw, _ := c.call(t, "GET /maintenance/removal/"+id, "", 200)
		var v removalView
		if e := json.Unmarshal(raw, &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	catalog.EntryGroups = []spec.EntryGroup{{ID: "edge", Name: "edge", Nodes: []string{"a", "ix"}}}
	submit(t, s, catalog, 1)
	if v := get("a"); v.Action != "" || len(v.Dependencies) == 0 {
		t.Fatal(v)
	}
	catalog.EntryGroups = nil
	submit(t, s, catalog, 2)
	v := get("a")
	if v.Action != "cleanup" {
		t.Fatal(v)
	}
	q := map[string]any{"action": v.Action, "review": v.Review, "confirm_id": "a"}
	lifecyclePost(t, c, "/maintenance/removal/a", q, 200)
	task := lifecycleBeat(t, s, a, "v2.4.0", nil).Maintenance
	if task == nil || task.Recipient != identity.Fingerprint(a) || task.Action != "cleanup" {
		t.Fatal(task)
	}
	if get("a").Action != "" {
		t.Fatal("allowed removal before receipt")
	}
	lifecycleBeat(t, s, a, "v2.4.0", &spec.MaintenanceReceipt{ID: task.ID, Cleaned: true})
	v = get("a")
	if v.Action != "remove" {
		t.Fatal(v)
	}
	q["review"], q["action"] = v.Review, v.Action
	lifecyclePost(t, c, "/maintenance/removal/a", q, 200)
	if authorized(s.db, a) == nil {
		t.Fatal("old key accepted")
	}
	if _, e := s.db.Exec("UPDATE nodes SET status=?, token='', expires=0 WHERE id=?", []byte("{}"), "ix"); e != nil {
		t.Fatal(e)
	}
	v = get("ix")
	if v.Action != "offline" {
		t.Fatal(v)
	}
	q = map[string]any{"action": "offline", "review": v.Review, "confirm_id": "ix"}
	lifecyclePost(t, c, "/maintenance/removal/ix", q, 422)
	lifecyclePost(t, c, "/maintenance/removal/ix", map[string]any{"action": "offline", "review": v.Review, "confirm_id": "ix", "isolated": true}, 200)
	if authorized(s.db, b) == nil {
		t.Fatal("offline identity still active")
	}
}
func TestLifecycleShortRecovery(t *testing.T) {
	s, _ := fixture(t)
	old := join(t, s, "a")
	v, e := s.onboarding("a", nil)
	if e != nil {
		t.Fatal(e)
	}
	q := onboardingReview{Action: "replace", Review: v.Review, ConfirmID: "a", Revoke: true, Reuse: true, Minutes: 11}
	if _, e = s.onboarding("a", &q); e == nil || authorized(s.db, old) != nil {
		t.Fatal("invalid time replaced credential")
	}
	q.Minutes = 1
	v, e = s.onboarding("a", &q)
	if e != nil || v.Token == "" || v.ExpiresAt == nil || time.Until(*v.ExpiresAt) > time.Minute || authorized(s.db, old) == nil {
		t.Fatal("invalid replacement", e)
	}
	csr, _, _ := identity.CSR("a", "")
	request := spec.Enrollment{ID: "a", CSR: csr, Token: v.Token}
	if _, e = s.enroll(request); e != nil {
		t.Fatal(e)
	}
	request.CSR, _, _ = identity.CSR("a", "")
	if _, e = s.enroll(request); e == nil {
		t.Fatal("token replay")
	}
}
func TestLifecycleOrigin(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	lifecycleBeat(t, s, peer, "v2.4.0", nil)
	c := testConsole(t, s).login(t)
	addr := strings.TrimSuffix(c.base, "/api/v2")
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", addr+",http://unsafe,https://u:p@invalid")
	get := func() originView {
		raw, _ := c.call(t, "GET /maintenance/origin/a", "", 200)
		var v originView
		if e := json.Unmarshal(raw, &v); e != nil || len(v.Addresses) != 1 || v.Block != "" {
			t.Fatal(v, e)
		}
		return v
	}
	v := get()
	q := map[string]any{"review": v.Review, "address": "https://untrusted.invalid"}
	lifecyclePost(t, c, "/maintenance/origin/a", q, 422)
	q["address"] = addr
	lifecyclePost(t, c, "/maintenance/origin/a", q, 200)
	lifecyclePost(t, c, "/maintenance/origin/a", q, 409)
	reply := lifecycleBeat(t, s, peer, "v2.4.0", nil)
	if reply.ManagementRelay == nil || reply.ManagementRelay.Direct != addr {
		t.Fatal("no scoped assignment")
	}
	c.call(t, "POST /node/origin", "", 403)
	v = get()
	if guardControllerTarget(s.db, "v2.3.0") == nil || guardOriginRollback(s.db, "a", "v2.3.0") == nil {
		t.Fatal("legacy version accepted a key-bound direct grant")
	}
	if !v.CanRestore {
		t.Fatal(v)
	}
	lifecyclePost(t, c, "/maintenance/origin/a", map[string]any{"restore": true, "review": v.Review, "address": ""}, 200)
	startup := lifecycleBeat(t, s, peer, "v2.4.0", nil).ManagementRelay
	if startup.Direct != "" || guardOriginRollback(s.db, "a", "v2.3.0") == nil {
		t.Fatal("restore failed")
	}
	if _, e := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Version: "v2.4.0", Drivers: []string{spec.LifecycleFeature, spec.ManagementRelayFeature}}, ManagementRelay: &spec.ManagementRelayReport{Revision: startup.Revision}}); e != nil {
		t.Fatal(e)
	}
	if e := guardOriginRollback(s.db, "a", "v2.3.0"); e != nil {
		t.Fatal(e)
	}
}
func TestLifecycleHistoryApproval(t *testing.T) {
	s, guest, c, h := updateFixture(t)
	h.Version = "v2.4.0"
	s.options.Version = h.Version
	setTestHost(t, s, h, time.Now())
	guest.call(t, "POST /updates/history", `{"page":1}`, 401)
	raw, _ := c.call(t, "POST /updates/history", `{"page":1}`, 200)
	if !strings.Contains(string(raw), "v2.3.0") {
		t.Fatal(string(raw))
	}
	raw, _ = c.call(t, "GET /updates/compare?panel=v2.3.0&node=v2.3.0", "", 200)
	if !strings.Contains(string(raw), "v2.4.0") {
		t.Fatal(string(raw))
	}
	q := map[string]any{"current": "v2.4.0", "revision": 0, "version": "v2.3.0", "action": "downgrade"}
	raw, _ = c.call(t, "POST /updates/preview", requestJSON(t, q), 200)
	var v updateIntent
	if json.Unmarshal(raw, &v) != nil || v.Ticket == "" {
		t.Fatal(string(raw))
	}

	lifecyclePost(t, c, "/updates/apply", map[string]any{"ticket": v.Ticket}, 200)
	if _, e := os.Stat(filepath.Join(s.options.UpdateBridge, "request.json")); e != nil {
		t.Fatal(e)
	}
}
