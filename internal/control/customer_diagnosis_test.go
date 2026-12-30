package control

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const customerTestsPath = "/portal/network-tests"

func customerHealthTick(t *testing.T, f *inventorySite, id string, report *spec.HealthReport, paused string) *spec.HealthTask {
	t.Helper()
	a, _, e := func() (spec.Assignment, bool, error) {
		var v spec.Assignment
		e := f.db.Update(func(tx *sql.Tx) error {
			var err error
			v, _, err = heartbeatAssignment(tx, id, healthNever)
			return err
		})
		return v, false, e
	}()
	settlementCheck(t, e)
	st := spec.NodeStatus{ID: id, Revision: a.Revision, Drivers: []string{"native", "limits-v1", spec.SharedFeature, spec.SelfTargetFeature, "transport-v1", spec.RestartFeature, spec.HealthFeature}}
	if paused != "" {
		st.Limits = &spec.LimitReport{Entries: []spec.LimitUsage{{ServiceID: paused, Paused: "quota"}}}
	}
	reply, e := f.exchange(f.peers[id], spec.Report{Applied: a.Generation, Operation: a.Operation, Status: st, HealthChecks: report})
	settlementCheck(t, e)
	if reply.HealthChecks == nil {
		return nil
	}
	return reply.HealthChecks.Task
}

func TestCustomerDiagnosisScopedLifecycle(t *testing.T) {
	f := selfBatchSite(t)
	// Only individually approved customer targets may be tested.
	g := testCustomerGrant()
	g.Addresses = []string{"45.244.171.3"}
	grant := selfCommandAt(t, f, "grant")
	grant.Grant = &g
	inventoryPost(t, f.admin, "/selfservice", grant, 200)
	id := productCreate(t, f, manualSelfSource, 21000)
	cur, _ := selfCurrent(t, f)
	manifest := spec.HealthManifest{State: "disabled"}
	for _, node := range []string{"a", "ix"} {
		customerHealthTick(t, f, node, &spec.HealthReport{Manifest: &manifest}, "")
	}
	query := "GET " + customerTestsPath + "?service=" + id + "&account="
	f.bob.call(t, query+f.user, "", 401)
	f.bob.call(t, query+f.sponsor, "", 403)
	f.alice.call(t, query+f.user+"&target=extra", "", 400)
	cmd := customerTestRequest{Action: "diagnose", Account: f.user, Service: id, Revision: cur.Revision, Key: identity.Random()}
	raw, _ := json.Marshal(cmd)
	f.alice.call(t, "POST "+customerTestsPath, strings.TrimSuffix(string(raw), "}")+`,"target":"extra"}`, 400)
	customerHealthTick(t, f, cur.Plan.Routes[0].Entry, nil, id)
	inventoryPost(t, f.alice, customerTestsPath, cmd, 409)
	customerHealthTick(t, f, cur.Plan.Routes[0].Entry, nil, "")
	run := func() diagnosisView {
		t.Helper()
		raw := inventoryPost(t, f.alice, customerTestsPath, cmd, 200)
		var v diagnosisView
		settlementCheck(t, json.Unmarshal(raw, &v))
		if v.ID == "" || len(v.Steps) < 2 {
			t.Fatal(v)
		}
		return v
	}
	initial := run()
	if run().ID != initial.ID {
		t.Fatal("duplicate request created another test")
	}
	another := cmd
	another.Key = identity.Random()
	inventoryPost(t, f.alice, customerTestsPath, another, 429)
	var requests int
	for _, node := range []string{"a", "ix"} {
		job := customerHealthTick(t, f, node, nil, "")
		for job != nil && requests < 12 {
			if job.Scope != "rule" || job.Binding == nil || job.Binding.Service != id {
				t.Fatal("wrong binding")
			}
			running := customerHealthTick(t, f, node, &spec.HealthReport{Result: &spec.HealthResult{ID: job.ID, State: "running"}}, "")
			if running == nil || running.ID != job.ID {
				t.Fatal("running test not resumed")
			}
			result := spec.HealthResult{ID: job.ID, State: "ok", Code: "listening"}
			if job.Binding.Role == "link" {
				result.Code = "reachable"
				result.LatencyMS = 21
			}
			if job.Binding.Role == "final" {
				result.State = "failed"
				result.Code = "refused"
				result.LatencyMS = 3
			}
			job = customerHealthTick(t, f, node, &spec.HealthReport{Result: &result}, "")
			requests++
		}
	}
	if requests < 2 {
		t.Fatal("missing actual task commands", requests, initial)
	}
	result := run()
	if result.Status != "failed" || result.Failed == 0 || result.Latency > 21 {
		t.Fatal(result)
	}
	history, _ := f.alice.call(t, query+f.user, "", 200)
	for _, secret := range []string{"45.244.171.", "10.1.", "listener_id", "node_id", "host", "operation", "template", "target_host", "sponsor", "policy"} {
		if strings.Contains(string(history), secret) {
			t.Fatal("secret in diagnostic", secret)
		}
	}
	ticket := func(valid bool) {
		t.Helper()
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			if _, e := ticketDiagnosis(tx, f.sponsor, result.ID); e == nil {
				t.Fatal("cross customer reference")
			}
			if _, e := ticketDiagnosisService(tx, f.user, result.ID, "ss-other"); e == nil {
				t.Fatal("cross rule reference")
			}
			if text, e := ticketDiagnosisService(tx, f.user, result.ID, id); (e == nil) != valid || valid && (!strings.Contains(text, "失败") || strings.Contains(text, "45.244.")) {
				t.Fatal(text, e)
			}
			return nil
		}))
	}
	ticket(true)
	update := selfCommandAt(t, f, "update")
	update.ID = id
	update.Name = "订单获权"
	update.Template = selfHandle(f.user, "t", "tpl")
	update.Protocol = "tcp"
	update.Port = 21000
	update.DestinationMode = "custom"
	update.TargetHost = "45.244.171.3"
	update.TargetPort = 8443
	inventoryPost(t, f.alice, "/portal/selfservice", update, 200)
	productAck(t, f)
	ticket(false)
	newHistory, _ := f.alice.call(t, query+f.user, "", 200)
	if strings.Contains(string(newHistory), result.ID) {
		t.Fatal("old generation revealed")
	}
	inventoryPost(t, f.alice, customerTestsPath, cmd, 409)
	disable := selfCommandAt(t, f, "disable")
	inventoryPost(t, f.admin, "/selfservice", disable, 200)
	f.alice.call(t, query+f.user, "", 403)
}

func TestCustomerDiagnosisAlternateEdges(t *testing.T) {
	ids := map[string]spec.Listener{
		"a": {ID: "a", NodeID: "one", Role: "entry", ServiceID: "s"},
		"t": {ID: "t", NodeID: "mid", Role: "transit"},
		"x": {ID: "x", NodeID: "one-exit", Role: "transit"},
		"y": {ID: "y", NodeID: "other-exit", Role: "transit"},
	}
	route := spec.Route{Entry: "one", ListenerIDs: []string{"a", "t", "x"}, Via: []string{"mid", "one-exit"}, Exits: []spec.ExitBranch{{ListenerID: "x", Endpoint: "one-exit"}, {ListenerID: "y", Endpoint: "other-exit"}}}
	paths := diagnosisPaths(route, ids)
	if len(paths) != 2 || paths[1].Via[1] != "other-exit" || route.Via[1] != "one-exit" {
		t.Fatal("shared prefix", paths)
	}
	route.Exits[1].ListenerIDs = []string{"a", "t", "y"}
	route.Exits[1].Via = []string{"fxp-first", "fxp-last"}
	paths = diagnosisPaths(route, ids)
	if len(paths) != 2 || paths[1].Via[0] != "fxp-first" {
		t.Fatal("complete alternate path", paths)
	}
	entry := ids["a"]
	entry.Stream = &spec.StreamLink{Branches: []spec.ExitBranch{{ListenerID: "x", Endpoint: "one-exit"}, {ListenerID: "y", Endpoint: "other-exit"}}}
	ids["a"] = entry
	paths = diagnosisPaths(spec.Route{ListenerIDs: []string{"a", "x"}, Via: []string{"one-exit"}}, ids)
	if len(paths) != 2 || paths[1].Via[0] != "other-exit" {
		t.Fatal("alternate Stream branches", paths)
	}
}
