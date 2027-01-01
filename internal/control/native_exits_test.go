package control

import (
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNativeExitHealthOwnership(t *testing.T) {
	h := &heartbeatIndex{candidates: map[string][]spec.Route{}}
	h.indexFlowPlan(spec.Plan{Listeners: []spec.Listener{{ID: "x", NodeID: "ix", Role: "transit", Protocol: "both"}, {ID: "y", NodeID: "other", Role: "transit", Protocol: "both"}}})
	h.addRoute("a", []spec.ExitBranch{{NodeID: "ix", ListenerID: "x"}, {NodeID: "other", ListenerID: "y"}})
	now := time.Now()
	sender := spec.NodeStatus{ID: "ix", Exits: []spec.ExitStatus{{ListenerID: "x", State: spec.NativeTCPDown}, {ListenerID: "y", State: spec.NativeTCPDown}}}
	front := spec.NodeStatus{ID: "a"}
	h.nativeHealth(sender, now)
	if got := h.nativeHealth(front, now); !slices.Equal(got, []string{"x"}) {
		t.Fatal(got)
	}
	if got := h.nativeHealth(front, now.Add(time.Minute)); len(got) != 0 {
		t.Fatal("stale check", got)
	}
	h.nativeHealth(sender, now)
	h.nativeHealth(spec.NodeStatus{ID: "ix"}, now)
	if got := h.nativeHealth(front, now); len(got) != 0 {
		t.Fatal("recovery", got)
	}
	a := spec.Assignment{Listeners: []spec.Listener{{Native: &spec.NativeRoute{}}}}
	if canReplay24(a, []string{"native", "dispatch-v1"}) || !canReplay24(a, []string{"native", "dispatch-v1", spec.NativeExitFeature}) {
		t.Fatal("unsafe legacy replay")
	}
}

func TestNativeDispatchThresholds(t *testing.T) {
	s, c := fixture(t)
	rule := dispatchRule{Node: "ix", Enabled: true, QuotaBytes: 1000, Threshold: 90, WarnThreshold: 80, StopThreshold: 95, Direction: "tx", Cycle: "monthly", ResetDay: 1}
	admin := testConsole(t, s).login(t)
	post := func(rule dispatchRule, status int) {
		raw, _ := json.Marshal(rule)
		admin.call(t, "POST /dispatch-quota", string(raw), status)
	}
	invalid := rule
	invalid.WarnThreshold = 90
	post(invalid, 422)
	invalid = rule
	invalid.StopThreshold = 89
	post(invalid, 422)
	post(rule, 200)
	now := time.Now().UTC()
	add := func(id string, n uint64, gap bool) {
		settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
			return saveBatch(tx, "ix", spec.Batch{ID: id, Usage: []spec.Usage{{NodeID: "ix", Role: "host", Day: now.Format(time.DateOnly), ListenerID: "eth0", TX: n, Incomplete: gap}}})
		}))
	}
	check := func(at time.Time, warn, out, stop bool) {
		t.Helper()
		settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
			x, y, e := dispatchMasks(tx, at)
			if e != nil {
				return e
			}
			reports, e := entryBlocked(tx, at)
			if e != nil {
				return e
			}
			alerts := map[string]string{}
			opsBillConditions(nil, spec.State{Catalog: c}, reports, at, alerts)
			if (alerts["host-traffic/ix"] != "") != warn || x["ix"] != out || y["ix"] != stop {
				t.Fatalf("wrong masks %v %v alerts=%v", x, y, alerts)
			}
			return nil
		}))
	}
	add("under-budget", 799, false)
	check(now, false, false, false)
	add("at-warning", 1, false)
	check(now, true, false, false)
	add("exit-budget", 100, false)
	check(now, true, true, false)
	add("stop-budget", 50, false)
	check(now, true, true, true)
	add("late-gap", 25, true)
	check(now, false, true, true)
	check(now.AddDate(0, 2, 0), false, false, false)
}

func TestNativeAllExitsNotifications(t *testing.T) {
	var st spec.State
	st.Catalog.Templates = []spec.Template{{ID: "t", Driver: "native", Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y"}}}}
	st.Catalog.Services = []spec.Service{{ID: "one", TemplateID: "t"}, {ID: "two", TemplateID: "t"}}
	next := map[string]string{}
	reports := map[string]*dispatchReport{"x": {Excluded: true}}
	nativeQuotaAlerts(st, reports, next)
	if len(next) != 0 {
		t.Fatal("false alert", next)
	}
	reports["y"] = &dispatchReport{Excluded: true}
	nativeQuotaAlerts(st, reports, next)
	if len(next) != 1 || next["native-exhausted/t"] == "" {
		t.Fatal(next)
	}
}
