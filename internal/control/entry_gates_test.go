package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
	"time"
)

func TestEntryGateQuotaAndAdjustment(t *testing.T) {
	s, c := fixture(t)
	c.Nodes[0].Pool = "20001-20004"
	c.EntryGroups = []spec.EntryGroup{{ID: "front", Name: "入口", Nodes: []string{"a", "ix"}}}
	c.Templates = []spec.Template{{ID: "path", Driver: "native", EntryGroup: "front", GroupPath: &spec.Path{}, Meter: true, Protocol: "tcp", Allow: []string{"192.0.2.0/24"}}}
	c.Services = []spec.Service{{ID: "live", TemplateID: "path", Target: "example.test:443"}, {ID: "userstop", TemplateID: "path", Target: "example.test:443", Disabled: true}}
	cert := map[string]*x509.Certificate{}
	reports := map[string]*spec.Report{}
	call := func(node string) spec.Reply {
		t.Helper()
		res, e := s.exchange(cert[node], *reports[node])
		if e != nil {
			t.Fatal(e)
		}
		return res
	}
	for _, n := range c.Nodes {
		cert[n.ID] = join(t, s, n.ID)
		reports[n.ID] = &spec.Report{Status: spec.NodeStatus{ID: n.ID, Interfaces: []string{"eth1", "eth2"}, Drivers: []string{"native", "dispatch-v1", spec.EntryGateFeature}}}
		call(n.ID)
	}
	j := submit(t, s, c, 1)
	for _, id := range j.Nodes {
		v := call(id).Target
		if v == nil || len(v.Listeners) != 1 {
			t.Fatal(v)
		}
		reports[id].Applied, reports[id].Operation, reports[id].Status.Revision = v.Generation, v.Operation, v.Revision
		call(id)
	}
	guest := testConsole(t, s)
	guest.call(t, "GET /entry-gates?id=front", "", 401)
	admin := guest.login(t)
	run := func(path string, cmd any, code int) []byte {
		t.Helper()
		data, _ := json.Marshal(cmd)
		buf, _ := admin.call(t, "POST "+path, string(data), code)
		return buf
	}
	inspect := func() groupOperation {
		t.Helper()
		b, _ := admin.call(t, "GET /entry-gates?id=front", "", 200)
		var g groupOperation
		if e := json.Unmarshal(b, &g); e != nil {
			t.Fatal(e)
		}
		if g.Services != 2 || g.Manual != 1 || len(g.Members) != 2 {
			t.Fatal(g)
		}
		return g
	}
	change := func(action string) {
		t.Helper()
		g := inspect()
		req := map[string]any{"action": action, "id": "front", "review": g.Review, "confirm": true}
		run("/entry-gates", req, 200)
		run("/entry-gates", req, 409)
	}
	ack := func(id string, stop, quota int) {
		t.Helper()
		g := call(id).EntryGate
		if g == nil || len(g.Stop) != stop || len(g.Quota) != quota {
			t.Fatalf("expected %d/%d got %#v", stop, quota, g)
		}
		reports[id].EntryGate = g.Digest()
		if call(id).EntryGate != nil {
			t.Fatal("same gate sent again")
		}
	}
	endpoints := func(n int) {
		t.Helper()
		status := 200
		if n == 0 {
			status = 404
		}
		b, _ := admin.call(t, "GET /services/live/endpoints", "", status)
		if n > 0 {
			var v struct{ Endpoints []any }
			if json.Unmarshal(b, &v) != nil || len(v.Endpoints) != n {
				t.Fatal(string(b))
			}
		}
	}
	// The stop reached a, but the administrator resumed the group before
	// the acknowledgement. Do not publish a until the clear is confirmed.
	change("stop")
	stopping := call("a").EntryGate
	if stopping == nil || len(stopping.Stop) != 1 {
		t.Fatal("initial stop not issued")
	}
	change("resume")
	endpoints(1)
	reports["a"].EntryGate = stopping.Digest()
	if clearing := call("a").EntryGate; clearing == nil || clearing.Digest() != "" {
		t.Fatal("missing correction after the late acknowledgement")
	}
	endpoints(1)
	reports["a"].EntryGate = ""
	call("a")
	endpoints(2)
	change("stop")
	endpoints(0)
	ack("a", 1, 0)
	ack("ix", 1, 0)
	if inspect().Members[0].Status != "confirmed" {
		t.Fatal(inspect())
	}
	// A rollback to an old state on the node must also invalidate the
	// controller's last confirmed receipt until the policy is restored.
	reports["a"].EntryGate = ""
	if call("a").EntryGate == nil || inspect().Members[0].Status != "pending" {
		t.Fatal("stale receipt reported as confirmed")
	}
	ack("a", 1, 0)
	const gb = 1000000000
	start := time.Now().UTC().Format(time.DateOnly)
	rule := dispatchRule{Node: "a", Interface: "eth1", IncludeEntries: true, Cycle: "daily", Direction: "both", Enabled: true, QuotaBytes: 700 * gb, Threshold: 100, ResetDay: 1}
	run("/dispatch-quota", rule, 200)
	post := func(batch string, n uint64) {
		t.Helper()
		err := s.db.Update(func(tx *sql.Tx) error {
			return saveBatch(tx, "a", spec.Batch{ID: batch, Usage: []spec.Usage{
				{Day: start, NodeID: "a", Role: "host", ListenerID: "eth1", RX: n}, {Day: start, NodeID: "a", Role: "host", ListenerID: "eth2", RX: 999 * gb},
				{Day: start, NodeID: "a", Role: "entry", ListenerID: "x", ServiceID: "live", TX: 2000},
			}})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	post("initial-one", 800*gb)
	ack("a", 1, 1)
	change("resume")
	ack("ix", 0, 0)
	ack("a", 0, 1)
	endpoints(1)
	cur, _ := current(s.db)
	if !cur.Catalog.Services[1].Disabled || len(cur.Plan.Routes) != 2 {
		t.Fatal("group overrode service")
	}
	cmd := map[string]any{"node": "a", "start": start, "version": 1, "raw": 800 * gb, "correct": 600 * gb, "reason": "match invoice", "key": "unique-test-00001", "confirm": true}
	run("/dispatch-quota/correct", cmd, 200)
	run("/dispatch-quota/correct", cmd, 200)
	post("late-test-01", 50*gb)
	post("late-test-01", 50*gb)
	ack("a", 0, 0)
	endpoints(2)
	d, _ := admin.call(t, "GET /dispatch-quota", "", 200)
	var rows []dispatchReport
	if json.Unmarshal(d, &rows) != nil || rows[0].Raw != 850*gb || rows[0].Used != 650*gb || rows[0].Excluded {
		t.Fatal(string(d))
	}
	t.Logf("raw %d corrected %d, 2 live endpoints, manual stop intact", rows[0].Raw, rows[0].Used)
	cmd["correct"] = 620 * gb
	run("/dispatch-quota/correct", cmd, 409)
}
