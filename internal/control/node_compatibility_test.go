package control

import (
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNodeRollingCompatibility(t *testing.T) {
	s, _ := fixture(t)
	a, b := join(t, s, "a"), join(t, s, "ix")
	report := func(id string) spec.Report {
		return spec.Report{Status: spec.NodeStatus{ID: id, Version: "v2.2.2", Drivers: []string{"native", "maint-v1", "updates-v1", spec.EntryGateFeature}, Update: &spec.UpdateState{Previous: "v2.2.0"}}}
	}
	if _, err := s.exchange(a, report("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.exchange(b, report("ix")); err != nil {
		t.Fatal(err)
	}
	save := func(key string, v any) {
		t.Helper()
		if e := persist.Save(s.db, key, v); e != nil {
			t.Fatal(e)
		}
	}
	save(managedWGStore, wgConfig{Networks: map[string]*wgNetwork{"new": {Peers: map[string]wgNodeAck{"a": {State: "pending"}}}}})
	req := func(ids ...string) error { return s.queueMaintenance(maintRequest{Nodes: ids, Action: "rollback"}) }
	if err := req("ix", "a"); err == nil || !strings.Contains(err.Error(), "专网") {
		t.Fatal(err)
	}
	if reply, err := s.exchange(b, report("ix")); err != nil || reply.Maintenance != nil {
		t.Fatal("partial batch was queued", err)
	}
	if err := req("ix"); err != nil {
		t.Fatal(err)
	}
	save(powerBookKey, powerBook{"ix": {powerRule: powerRule{Enabled: true}}})
	if reply, err := s.exchange(b, report("ix")); err != nil || reply.Maintenance != nil {
		t.Fatal("new policy was ignored", err)
	}
	body, _ := testConsole(t, s).login(t).call(t, "GET /maintenance", "", 200)
	rows := accessRead[[]struct{ Node, Status string }](t, body)
	if len(rows) != 1 || rows[0].Node != "ix" || rows[0].Status != "failed" {
		t.Fatal("maintenance receipt did not show the rejected request", rows)
	}
	save(managedWGStore, wgConfig{})
	save(powerBookKey, powerBook{})
	save(entryState+"a", entryReceipt{Applied: "pending", Stop: []string{"entry1"}})
	if e := req("a"); e == nil || !strings.Contains(e.Error(), "入口") {
		t.Fatal("missing pending protection", e)
	}
	if v, e := readEntryVisibility(s.db); e != nil || v == nil || len(v.Applied) != 1 {
		t.Fatal("removed settings exposed a pending resume", v, e)
	}
	if _, e := s.exchange(a, report("a")); e != nil {
		t.Fatal(e)
	}
	if v, e := readEntryVisibility(s.db); e != nil || v != nil {
		t.Fatal("ack did not clear hold", v, e)
	}
	if e := req("a"); e != nil {
		t.Fatal("cleared node could not roll back", e)
	}
}

func TestControllerDowngradeAuthorization(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	guest.call(t, "GET /updates/compatibility", "", 401)
	admin := guest.login(t)
	if err := guardRollback(s.db, "v2.2.0"); err != nil {
		t.Fatal(err)
	}
	if e := persist.Save(s.db, botPolicyKey, botPolicy{Version: 1, Telegram: botChannel{Paused: true}}); e != nil {
		t.Fatal(e)
	}
	if err := guardRollback(s.db, "v2.2.0"); err == nil || !strings.Contains(err.Error(), "个人机器人") {
		t.Fatal(err)
	}
	if err := guardRollback(s.db, "v2.2.1"); err != nil {
		t.Fatal(err)
	}
	resp, _ := admin.call(t, "GET /updates/compatibility", "", 200)
	if !strings.Contains(string(resp), "个人机器人") {
		t.Fatal(string(resp))
	}
	apps := appDefaults("full")
	apps.Status["bots"] = "disabled"
	if e := persist.Save(s.db, appKey, apps); e != nil {
		t.Fatal(e)
	}
	if err := guardRollback(s.db, "v2.2.0"); err != nil {
		t.Fatal(err)
	}
	d := dispatchPolicy{Rule: dispatchRule{Node: "a", Version: 1, Enabled: true, Cycle: "daily", QuotaBytes: 10000, Threshold: 80, ResetDay: 1, Direction: "tx"}}
	now := time.Now().UTC()
	d.Adjustments = []dispatchAdjustment{{Period: now.Format(time.DateOnly), Direction: "tx", Correct: 50}}
	if !dispatchLegacyRisk(d, now) || dispatchLegacyRisk(d, now.AddDate(0, 0, 1)) {
		t.Fatal("correction period")
	}
	if e := persist.Save(s.db, dispatchKey, map[string]dispatchPolicy{"a": d}); e != nil {
		t.Fatal(e)
	}
	if e := guardRollback(s.db, "v2.2.0"); e == nil || !strings.Contains(e.Error(), "校正") {
		t.Fatal(e)
	}
}
