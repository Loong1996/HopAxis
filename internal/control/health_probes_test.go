package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func healthViewForTest(t *testing.T, web webClient, node string) healthDetail {
	t.Helper()
	raw, _ := web.call(t, "GET /health-probes?node="+node, "", 200)
	var out healthDetail
	settlementCheck(t, json.Unmarshal(raw, &out))
	return out
}
func healthWriteForTest(t *testing.T, web webClient, cmd healthRequest, code int) healthDetail {
	t.Helper()
	row, e := json.Marshal(cmd)
	settlementCheck(t, e)
	raw, _ := web.call(t, "POST /health-probes", string(row), code)
	var out healthDetail
	if code == 200 {
		settlementCheck(t, json.Unmarshal(raw, &out))
	}
	return out
}
func TestHealthServiceWorkflow(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	guest.call(t, "GET /health-probes?node=a", "", 401)
	admin := guest.login(t)
	peer := join(t, s, "a")
	ep := spec.HealthEndpoint{Kind: "tcping", Target: "45.244.171.3:8443"}
	m := spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Checks: []spec.HealthEndpoint{ep}}}
	unsupported := healthViewForTest(t, admin, "a")
	if unsupported.Supported {
		t.Fatal("legacy node reports capability")
	}
	check := healthCheckSpec{Alias: "Example", Endpoint: ep, Interval: 15, TimeoutMS: 500, Failures: 2, Recoveries: 2}
	save := healthRequest{Node: "a", Action: "save", Version: unsupported.Version, Check: &check}
	healthWriteForTest(t, admin, save, 409)
	tick := func(in *spec.HealthReport) *spec.HealthCommand {
		t.Helper()
		reply, e := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.HealthFeature}}, HealthChecks: in})
		settlementCheck(t, e)
		if !slices.Contains(reply.Features, spec.HealthFeature) {
			t.Fatal("missing negotiation")
		}
		return reply.HealthChecks
	}
	if reply := tick(&spec.HealthReport{Manifest: &m}); reply == nil || reply.Known != m.Fingerprint() {
		t.Fatal("no manifest acknowledgement")
	}
	if tick(nil) != nil {
		t.Fatal("unexpected heartbeat payload")
	}
	save.Version = healthViewForTest(t, admin, "a").Version
	check.Endpoint.Target = "45.244.171.4:8443"
	healthWriteForTest(t, admin, save, 403)
	check.Endpoint = ep
	detail := healthWriteForTest(t, admin, save, 200)
	healthWriteForTest(t, admin, save, 409)
	id := detail.Checks[0].ID
	command := tick(nil)
	if command == nil || command.Task == nil || command.Task.Endpoint != ep {
		t.Fatal("missing authorized task")
	}
	old := command.Task.ID
	if tick(nil).Task.ID != old {
		t.Fatal("task replay changed id")
	}
	complete := func(id, state, code string) {
		t.Helper()
		tick(&spec.HealthReport{Result: &spec.HealthResult{ID: id, State: state, Code: code, LatencyMS: 22}})
	}
	complete("unknown", "failed", "timeout")
	complete(old, "failed", "refused")
	complete(old, "failed", "refused")
	if c := healthViewForTest(t, admin, "a").Checks[0]; len(c.History) != 1 || c.Alert {
		t.Fatal("unknown or duplicate sample", c)
	}
	due := func() string {
		t.Helper()
		s.mu.Lock()
		e := s.db.Update(func(tx *sql.Tx) error {
			b, e := readHealth(tx, "a")
			if e != nil {
				return e
			}
			b.Checks[0].Next = time.Now().Unix() - 1
			return b.save(tx, s, "a")
		})
		s.mu.Unlock()
		settlementCheck(t, e)
		r := tick(nil)
		if r == nil || r.Task == nil {
			t.Fatal("next sample was not dispatched")
		}
		return r.Task.ID
	}
	complete(due(), "failed", "refused")
	if c := healthViewForTest(t, admin, "a").Checks[0]; !c.Alert || c.History[1].Transition != "alert" {
		t.Fatal(c)
	}
	var alerts map[string]string
	settlementCheck(t, persist.Load(s.db, healthAlertsKey, &alerts))
	if len(alerts) != 1 {
		t.Fatal("missing notice")
	}
	complete(due(), "ok", "reachable")
	complete(due(), "ok", "reachable")
	var recovered map[string]string
	settlementCheck(t, persist.Load(s.db, healthAlertsKey, &recovered))
	if len(recovered) != 0 {
		t.Fatal("unresolved notice")
	}
	events, e := healthProbeEvents(s.db, "a", time.Now().Unix()-60)
	settlementCheck(t, e)
	if len(events) != 4 || events[3].Transition != "recovered" || events[3].State != "ok" {
		t.Fatal(events)
	}
	action := func(which string) healthDetail {
		t.Helper()
		return healthWriteForTest(t, admin, healthRequest{Action: which, Node: "a", ID: id, Version: healthViewForTest(t, admin, "a").Version}, 200)
	}
	action("retest")
	complete(tick(nil).Task.ID, "failed", "refused")
	events, e = healthProbeEvents(s.db, "a", 0)
	settlementCheck(t, e)
	if len(events) != 4 {
		t.Fatal("manual recheck leaked to automation")
	}
	action("pause")
	if tick(nil) != nil {
		t.Fatal("paused test dispatched")
	}
	events, e = healthProbeEvents(s.db, "a", 0)
	settlementCheck(t, e)
	if len(events) != 1 || events[0].State != "paused" {
		t.Fatal(events)
	}
	action("resume")
	current := tick(nil)
	if current == nil || current.Task.ID == old {
		t.Fatal("resume did not rotate task id")
	}
	complete(old, "ok", "reachable")
	s.mu.Lock()
	s.health.set("a", 0)
	s.mu.Unlock()
	s.healthTick(current.Task.Expires + 1)
	v := healthViewForTest(t, admin, "a")
	if len(v.Checks[0].History) != 1 || v.Checks[0].History[0].Code != "no_report" {
		t.Fatal("late sample or missing timeout", v)
	}
	tick(&spec.HealthReport{Manifest: &spec.HealthManifest{State: "disabled"}})
	v = healthViewForTest(t, admin, "a")
	if v.Checks[0].Enabled {
		t.Fatal("local revocation not honored")
	}
	action("delete")
	if len(healthViewForTest(t, admin, "a").Checks) != 0 {
		t.Fatal("delete did not clear check")
	}
	// The in-memory hints must not make a rolled back approval active.
	s.mu.Lock()
	intentionally := errors.New("rollback")
	e = s.db.Update(func(tx *sql.Tx) error {
		b, e := readHealth(tx, "a")
		if e != nil {
			return e
		}
		b.Manifest = m
		b.Checks = append(b.Checks, healthCheck{Enabled: true, healthCheckSpec: check})
		if e = b.save(tx, s, "a"); e != nil {
			return e
		}
		return intentionally
	})
	s.mu.Unlock()
	if !errors.Is(e, intentionally) || tick(nil) != nil {
		t.Fatal("uncommitted authorization leaked")
	}
	_, e = s.registration("a", true)
	settlementCheck(t, e)
	b, e := readHealth(s.db, "a")
	settlementCheck(t, e)
	if b.Manifest.State != "" {
		t.Fatal("revoked identity retained independent permissions")
	}
}
