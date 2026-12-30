package control

import (
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
	"time"
)

func TestHealthPublicAdministration(t *testing.T) {
	v := stationFixtureAt(t)
	v.Policy.Policy.Public = spec.HealthPublicIDs()
	customerHealthTick(t, v.inventorySite, "a", &spec.HealthReport{Manifest: &v.Policy}, "")
	const resource = "/health-probes/public"
	read := func() publicView {
		t.Helper()
		raw, _ := v.admin.call(t, "GET "+resource+"?node=a", "", 200)
		var data publicView
		settlementCheck(t, json.Unmarshal(raw, &data))
		return data
	}
	push := func(in publicRequest, code int) []byte {
		t.Helper()
		return inventoryPost(t, v.admin, resource, in, code)
	}
	list := read()
	if list.Settings.Enabled || len(list.Permitted) != 12 {
		t.Fatal("unsafe defaults", list)
	}
	run := publicRequest{Node: "a", Action: "run", Confirm: true, Services: spec.HealthPublicIDs()}
	push(run, 403)
	update := publicRequest{Action: "settings", Settings: &publicSettings{Enabled: true, Cache: 1800}}
	push(update, 422)
	update.Confirm = true
	push(update, 200)
	run.Version = read().Settings.Version
	injected := run
	injected.Services = []string{"test.invalid"}
	push(injected, 403)
	run.Services = spec.HealthPublicIDs()
	push(run, 200)
	push(run, 429)
	var task *spec.HealthTask
	task = v.tick(t, nil)
	n := 0
	for task != nil && n < 25 {
		if task.Scope != "public" || task.Endpoint.Target != run.Services[n/2] || task.Family != 4+n%2*2 {
			t.Fatal("wrong public task", n)
		}
		r := &spec.HealthResult{ID: task.ID, HTTP: 200, State: "ok", Code: "public_reachable", Region: "HK"}
		task = v.tick(t, r)
		n++
	}
	if n != 24 || task != nil {
		t.Fatal("wrong number of family cases", n)
	}
	view := read()
	if len(view.Runs) != 1 || !view.Runs[0].Complete || len(view.Runs[0].Rows) != 24 {
		t.Fatal("incomplete history", len(view.Runs))
	}
	age := func(expire bool) {
		t.Helper()
		v.mu.Lock()
		defer v.mu.Unlock()
		h, e := publicResults(v.db, "a")
		settlementCheck(t, e)
		for i := range h.Runs {
			h.Runs[i].Created -= 20
			if expire {
				for j := range h.Runs[i].Rows {
					h.Runs[i].Rows[j].At = time.Now().Unix() - 3600
				}
			}
		}
		settlementCheck(t, persist.Save(v.db, publicHistoryKey("a"), h))
	}
	age(false)
	push(run, 200)
	view = read()
	if !view.Runs[0].Complete || !view.Runs[0].Rows[0].Cached || v.tick(t, nil) != nil {
		t.Fatal("cached entries dispatched")
	}
	age(true)
	run.Family = 6
	push(run, 200)
	task = v.tick(t, nil)
	if task == nil || task.Family != 6 {
		t.Fatal("stale cache remained active")
	}
	update.Version = run.Version
	update.Settings.Enabled = false
	push(update, 200)
	if v.tick(t, &spec.HealthResult{ID: task.ID, HTTP: 200, State: "ok", Code: "public_available"}) != nil {
		t.Fatal("switched off but continued testing")
	}
	view = read()
	if !view.Runs[0].Complete || view.Runs[0].Rows[0].Result.Code != "cancelled" {
		t.Fatal("late sample overwrote cancellation")
	}
	events, e := nodeProbeEvents(v.db, "a", 0)
	if e != nil || len(events) > 0 {
		t.Fatal("a public service produced a maintenance trigger")
	}
}
