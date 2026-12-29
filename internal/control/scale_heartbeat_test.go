package control

import (
	"crypto/x509"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestHeartbeatProjectionAndLegacyAssignment(t *testing.T) {
	s := scaleServer(t)
	c := spec.Catalog{Nodes: []spec.Node{
		{ID: "entry", Address: "192.0.2.1", Pool: "20000", Interfaces: []string{"eth0"}},
		{ID: "x", Address: "192.0.2.2", Pool: "20000"},
		{ID: "y", Address: "192.0.2.3", Pool: "20000"},
		{ID: "z", Address: "192.0.2.4", Pool: "20000"},
	}}
	base := submit(t, s, c, 0)
	peers := map[string]*x509.Certificate{}
	reports := map[string]spec.Report{}
	exchange := func(id string) spec.Reply {
		t.Helper()
		reply, err := s.exchange(peers[id], reports[id])
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	for _, n := range c.Nodes {
		peers[n.ID] = join(t, s, n.ID)
		reports[n.ID] = spec.Report{Status: spec.NodeStatus{ID: n.ID, Drivers: []string{"gost-relay", "exit-policy-v1", "dispatch-v1"}}}
		exchange(n.ID)
	}
	// Seed an excluded relay for the current period without relying on a
	// wall-clock fixture or making requests to external systems.
	rule := dispatchRule{Node: "x", Enabled: true, QuotaBytes: 100, Threshold: 90, Direction: "both", Cycle: "monthly", ResetDay: 1}
	start, _ := rule.window(time.Now())
	if err := persist.Save(s.db, dispatchKey, map[string]dispatchPolicy{"x": {Rule: rule, ExcludedSince: start}}); err != nil {
		t.Fatal(err)
	}
	c.Nodes[0].Interfaces = []string{"eth1"}
	c.Templates = []spec.Template{{ID: "exits", Driver: "gost", Protocol: "tcp", Allow: []string{"192.0.2.0/24"},
		Paths: []spec.Path{{Entry: "entry"}}, Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y", "z"}}}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "exits", Target: "198.51.100.1:443"}}
	j := submit(t, s, c, base.Revision)
	var blocked string
	for _, id := range j.Nodes {
		if id == "entry" {
			// Force a rebuild while the new snapshot is pinned but uncommitted.
			if s.inflight == nil || s.inflight.Next.Revision != j.Revision {
				t.Fatal("expected an indexed deployment")
			}
			s.heartbeat = nil
		}
		reply := exchange(id)
		a := reply.Target
		if a == nil || len(a.Listeners) != 1 {
			t.Fatalf("missing assignment for %s", id)
		}
		if id == "x" {
			blocked = a.Listeners[0].ID
		}
		if id == "entry" && (!slices.Equal(reply.Interfaces, []string{"eth0"}) || !slices.Equal(reply.BlockedRelays, []string{blocked})) {
			t.Fatal("pending rollout lost its exclusion or exposed uncommitted interfaces")
		}
		r := reports[id]
		r.Applied, r.Operation = a.Generation, a.Operation
		reports[id] = r
		exchange(id)
	}
	check := func() {
		t.Helper()
		r := exchange("entry")
		if r.Target != nil || !slices.Equal(r.Interfaces, []string{"eth1"}) || !slices.Equal(r.BlockedRelays, []string{blocked}) {
			t.Fatalf("stale heartbeat after commit: interfaces=%v blocked=%v", r.Interfaces, r.BlockedRelays)
		}
		r.Interfaces[0] = "mutated"
	}
	check()
	check() // A caller must not be able to mutate the cached slice.

	// Databases created before assignment headers were added keep only
	// the full payload. The first report rebuilds the header transactionally.
	if _, err := s.db.Exec("DELETE FROM kv WHERE k='assignment-head/entry'"); err != nil {
		t.Fatal(err)
	}
	s.heartbeat = nil
	check()
	r := reports["entry"]
	var head assignmentHead
	if err := persist.Load(s.db, "assignment-head/entry", &head); err != nil || !head.Dynamic ||
		head.Generation != r.Applied || head.Operation != r.Operation {
		t.Fatalf("missing or incorrect regenerated receipt header: %v", err)
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		a, dynamic, err := heartbeatAssignment(tx, "entry", r.Applied)
		if err == nil && (!dynamic || len(a.Listeners) != 0 || a.Generation != r.Applied || a.Operation != r.Operation) {
			t.Error("current receipt should only read the header")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r.Operation = "other"
	reports["entry"] = r
	exchange("entry")
	if st, err := status(s.db, "entry"); err != nil || !st.Diverged {
		t.Fatalf("operation mismatch was ignored: %v", err)
	}
	r.Applied, r.Operation = 0, ""
	reports["entry"] = r
	if a := exchange("entry").Target; a == nil || len(a.Listeners) != 1 || a.Operation != head.Operation {
		t.Fatal("outdated node did not receive its full assignment")
	}
}
