package control

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNodeSettingsDelivery(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	a, b := join(t, s, "a"), join(t, s, "ix")
	guest := testConsole(t, s)
	admin := guest.login(t)
	const path = "/node-settings/a"
	guest.call(t, "GET "+path, "", 401)
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	staff := loginStaff(t, guest, staffCredentials)
	staff.call(t, "GET "+path, "", 403)
	staff.call(t, "POST "+path, "{}", 403)
	admin.call(t, "POST "+path, `{"action":"reset","confirm":false}`, 403)
	admin.call(t, "POST "+path, `{"action":"save","value":{"env":{"PATH":"ignored"}}}`, 400)
	view := func() settingsView {
		t.Helper()
		body, _ := admin.call(t, "GET "+path, "", 200)
		var v settingsView
		if e := json.Unmarshal(body, &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	old := lifecycleBeat(t, s, a, "v2.10.0", nil)
	if view().Supported || old.Settings != nil || slices.Contains(old.Features, spec.NodeSettingsFeature) {
		t.Fatal("old controller wire")
	}
	lifecyclePost(t, admin, path, map[string]any{"action": "reset", "review": view().Review}, 409)
	beat := func(node string, ack *spec.NodeSettingsReceipt) spec.Reply {
		t.Helper()
		x := a
		if node == "ix" {
			x = b
		}
		r := spec.Report{Status: spec.NodeStatus{ID: node, Drivers: []string{"native", spec.NodeSettingsFeature}}, Settings: ack}
		out, e := s.exchange(x, r)
		if e != nil {
			t.Fatal(e)
		}
		if !slices.Contains(out.Features, spec.NodeSettingsFeature) {
			t.Fatal("missing negotiated capability")
		}
		return out
	}
	if beat("a", &spec.NodeSettingsReceipt{}).SettingsAck != "none" {
		t.Fatal("unconfigured node")
	}
	current := view()
	if !current.Supported || !current.Online || current.State != "default" {
		t.Fatal(current)
	}
	lifecyclePost(t, admin, path, map[string]any{"action": "save", "review": current.Review, "value": map[string]any{"probe_port": 9800}}, 422)
	if view().Revision != 0 {
		t.Fatal("invalid port mutated state")
	}
	payload := map[string]any{"action": "save", "review": current.Review, "value": map[string]any{"probe_port": 23456, "no_sources": true}}
	lifecyclePost(t, admin, path, payload, 200)
	lifecyclePost(t, admin, path, payload, 409)
	if v := view(); v.Revision != 1 || v.Confirmed != 0 || v.State != "pending" {
		t.Fatal(v)
	}
	if guardNodeTarget(s.db, "a", "v2.11.0", new(maintenanceChecks)) == nil || s.guardControllerTarget(s.db, "v2.11.0") == nil {
		t.Fatal("pending settings allowed downgrade")
	}
	if other := beat("ix", nil); other.Settings != nil {
		t.Fatal("cross node")
	}
	task := beat("a", nil).Settings
	if task == nil || task.Node != "a" || task.ID == "" || task.Revision != 1 || !task.Value.NoSources {
		t.Fatal(task)
	}
	if again := beat("a", nil).Settings; again == nil || again.ID != task.ID {
		t.Fatal("not retried")
	}
	ack := &spec.NodeSettingsReceipt{ID: task.ID, Revision: task.Revision, Code: "applied"}
	if reply := beat("a", ack); reply.Settings != nil || reply.SettingsAck != task.ID {
		t.Fatal("lost acknowledgement")
	}
	if v := view(); v.Confirmed != 1 || v.State != "applied" || !v.Applied.NoSources || *v.Applied.ProbePort != 23456 {
		t.Fatal(v)
	}
	s.mu.Lock()
	s.settingsCache = nil
	s.mu.Unlock()
	if reply := beat("a", ack); reply.Settings != nil || reply.SettingsAck != task.ID {
		t.Fatal("ack replay")
	}
	lifecyclePost(t, admin, path, map[string]any{"action": "reset", "review": view().Review}, 200)
	reset := beat("a", ack).Settings
	if reset == nil || reset.ID == task.ID || reset.Revision != 2 || reset.Value.ProbePort != nil {
		t.Fatal(reset)
	}
	beat("a", &spec.NodeSettingsReceipt{ID: reset.ID, Revision: 2, Code: "binding"})
	if v := view(); v.State != "rejected" || v.Confirmed != 1 || v.Message == "" || !v.Applied.NoSources {
		t.Fatal(v)
	}
	lifecyclePost(t, admin, path, map[string]any{"action": "withdraw", "review": view().Review}, 200)
	undo := beat("a", nil).Settings
	if undo == nil || undo.Revision != 3 || !undo.Value.NoSources {
		t.Fatal(undo)
	}
	if legacy := lifecycleBeat(t, s, a, "v2.10.0", nil); legacy.Settings != nil || legacy.SettingsAck != "" {
		t.Fatal("sent settings to legacy peer")
	}
}

func TestNodeSettingsRecovery(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	a := join(t, s, "a")
	admin := testConsole(t, s).login(t)
	const path = "/node-settings/a"
	view := func() settingsView {
		body, _ := admin.call(t, "GET "+path, "", 200)
		var v settingsView
		if e := json.Unmarshal(body, &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	beat := func(node string, ack *spec.NodeSettingsReceipt) spec.Reply {
		out, e := s.exchange(a, spec.Report{Status: spec.NodeStatus{ID: node, Drivers: []string{"native", spec.NodeSettingsFeature}}, Settings: ack})
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	if reply := beat("a", &spec.NodeSettingsReceipt{ID: "newer", Revision: 9, Code: "applied"}); reply.SettingsAck != "newer" || reply.Settings != nil {
		t.Fatal("controller backup mismatch was resent")
	}
	if v := view(); v.Revision != 9 || v.State != "rejected" || v.CanWithdraw {
		t.Fatal(v)
	}
	if guardNodeTarget(s.db, "a", "v2.11.0", new(maintenanceChecks)) == nil || s.guardControllerTarget(s.db, "v2.11.0") == nil {
		t.Fatal("older backup permitted rollback")
	}
	lifecyclePost(t, admin, path, map[string]any{"action": "reset", "review": view().Review}, 200)
	reset := beat("a", nil).Settings
	if reset == nil || reset.Revision != 10 || !reset.Value.Empty() {
		t.Fatal(reset)
	}
	beat("a", &spec.NodeSettingsReceipt{ID: reset.ID, Revision: reset.Revision, Code: "applied"})
	if e := s.guardControllerTarget(s.db, "v2.11.0"); e != nil {
		t.Fatal(e)
	}
	if e := guardNodeTarget(s.db, "a", "v2.11.0", new(maintenanceChecks)); e != nil {
		t.Fatal(e)
	}
	s.console.values.Store(&settingValues{groups: map[string]settingValue{"test": {storedSection: storedSection{Rows: []settingRow{{"foo": "bar"}}}}}})
	if e := s.guardControllerTarget(s.db, "v2.11.0"); e == nil {
		t.Fatal("stored controller configuration allowed rollback")
	}
	if e := s.guardControllerTarget(s.db, "v2.12.0"); e != nil {
		t.Fatal(e)
	}
	s.console.values.Store(&settingValues{groups: map[string]settingValue{"test": {storedSection: storedSection{Revision: 1}}}})
	if e := s.guardControllerTarget(s.db, "v2.11.0"); e != nil {
		t.Fatal(e)
	}
}

func TestNodeSettingsAPIKey(t *testing.T) {
	f := permissionSite(t)
	for _, scope := range []string{"read", "write"} {
		key, _ := permissionKey(t, f, scope)
		key.call(t, "GET /node-settings/a", "", 403)
		key.call(t, "POST /node-settings/a", "{}", 403)
	}
}
