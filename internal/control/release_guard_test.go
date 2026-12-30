package control

import (
	"crypto/x509"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestRestoreActiveRolloutAndRestart(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	dir := t.TempDir()
	s, err := Open(Options{DataDir: dir, Password: identity.Random()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			s.Close()
		}
	})
	restart := func(restore bool) {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if restore {
			src := filepath.Join(dir, "controller.db")
			dir = t.TempDir()
			if err := Restore(src, dir); err != nil {
				t.Fatal(err)
			}
		}
		s, err = Open(Options{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
	}
	c := spec.Catalog{Nodes: []spec.Node{
		{ID: "entry", Address: "192.0.2.1", Pool: "20000"},
		{ID: "x", Address: "192.0.2.2", Pool: "20000"},
		{ID: "y", Address: "192.0.2.3", Pool: "20000"},
		{ID: "z", Address: "192.0.2.4", Pool: "20000"},
	}}
	base := submit(t, s, c, 0)
	peers := map[string]*x509.Certificate{}
	reports := map[string]spec.Report{}
	poll := func(id string) spec.Reply {
		t.Helper()
		reply, err := s.exchange(peers[id], reports[id])
		if err != nil {
			t.Fatal(id, err)
		}
		return reply
	}
	ack := func(id string, a *spec.Assignment) {
		t.Helper()
		r := reports[id]
		r.Applied, r.Operation, r.Status.Revision = a.Generation, a.Operation, a.Revision
		reports[id] = r
		if poll(id).Target != nil {
			t.Fatalf("%s received a second assignment after ACK", id)
		}
	}
	for _, n := range c.Nodes {
		peers[n.ID] = join(t, s, n.ID)
		reports[n.ID] = spec.Report{Status: spec.NodeStatus{ID: n.ID, Drivers: []string{"gost-relay", "exit-policy-v1", "dispatch-v1"}}}
		poll(n.ID)
	}
	rule := dispatchRule{Node: "x", Enabled: true, QuotaBytes: 10, Threshold: 90, Direction: "tx", Cycle: "monthly", ResetDay: 1}
	start, _ := rule.window(time.Now())
	if err := persist.Save(s.db, dispatchKey, map[string]dispatchPolicy{"x": {Rule: rule, ExcludedSince: start}}); err != nil {
		t.Fatal(err)
	}
	c.Templates = []spec.Template{{ID: "group", Driver: "gost", Protocol: "tcp", Allow: []string{"192.0.2.0/24"},
		Paths: []spec.Path{{Entry: "entry"}}, Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y", "z"}}}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "group", Target: "198.51.100.1:443"}}
	j := submit(t, s, c, base.Revision)
	if !slices.Equal(j.Nodes, []string{"x", "y", "z", "entry"}) {
		t.Fatal(j.Nodes)
	}
	var blocked string
	for i, id := range j.Nodes {
		a := poll(id).Target
		if a == nil || len(a.Listeners) != 1 || a.Generation != 2*j.Revision {
			t.Fatalf("missing assignment for %s", id)
		}
		if i == 0 {
			blocked = a.Listeners[0].ID
		}
		if i == 1 {
			// A pre-index backup stores the latest progress in the snapshot
			// itself and contains no assignment headers.
			if err := s.db.Update(func(tx *sql.Tx) error {
				d, err := active(tx)
				if err != nil {
					return err
				}
				if err := persist.Save(tx, "deployment", d); err != nil {
					return err
				}
				_, err = tx.Exec("DELETE FROM kv WHERE k='deployment-progress' OR k LIKE 'assignment-head/%'")
				return err
			}); err != nil {
				t.Fatal(err)
			}
			restart(true)
		} else if i == 2 {
			restart(false)
			d, err := active(s.db)
			if err != nil || !d.indexed || d.Job.Completed != i || d.Job.ID != j.ID {
				t.Fatalf("cold cursor recovery: completed=%d indexed=%t err=%v", d.Job.Completed, d.indexed, err)
			}
		}
		if i > 0 {
			if poll(j.Nodes[i-1]).Target != nil {
				t.Fatal("duplicate ACK changed the current assignment")
			}
			if retry := poll(id).Target; retry == nil || retry.Operation != a.Operation {
				t.Fatal("lost in-flight operation", id)
			}
		}
		ack(id, a)
	}
	restart(false)
	state, err := s.state("", true)
	if err != nil || state.Revision != j.Revision || state.Jobs[0].Status != "succeeded" || state.Jobs[0].Completed != len(j.Nodes) {
		t.Fatalf("missing committed job after restart: revision=%d err=%v", state.Revision, err)
	}
	if r := poll("entry"); r.Target != nil || !slices.Equal(r.BlockedRelays, []string{blocked}) {
		t.Fatalf("lost relay exclusion after restart: %v", r.BlockedRelays)
	}
	// A persisted heartbeat is history, not proof that the exit reconnected.
	// Authenticate each affected exit before submitting the next deployment.
	for _, id := range c.Templates[0].Policy.Exits {
		st, err := status(s.db, id)
		if err != nil || !st.Enrolled || st.Online || st.LastSeen == nil {
			t.Fatalf("%s: expected retained history and an offline exit after restart: %v", id, err)
		}
		if poll(id).Target != nil {
			t.Fatalf("reconnected exit %s received the committed assignment again", id)
		}
	}
	// The Node applies the exclusion mask before replacing its listeners.
	// Old dynamic listeners can still serve connections until removal succeeds.
	empty := c
	empty.Services = nil
	remove := submit(t, s, empty, j.Revision)
	for _, id := range remove.Nodes {
		r := poll(id)
		if r.Target == nil || r.Target.Revision != remove.Revision || len(r.Target.Listeners) != 0 {
			t.Fatalf("missing listener removal for %s", id)
		}
		if id == "entry" && !slices.Equal(r.BlockedRelays, []string{blocked}) {
			t.Fatalf("lost relay exclusion during listener removal: %v", r.BlockedRelays)
		}
		ack(id, r.Target)
	}
	if r := poll("entry"); len(r.BlockedRelays) != 0 {
		t.Fatal("obsolete mask after removal")
	}

	// A newly introduced dynamic listener can also be running when the
	// operator cancels an unacknowledged change. Neither the committed
	// catalog nor the compensation payload contains dynamic candidates.
	retry := submit(t, s, c, remove.Revision)
	for _, id := range retry.Nodes {
		r := poll(id)
		if r.Target == nil {
			t.Fatalf("missing reissued assignment for %s", id)
		}
		if id == "entry" {
			report := reports[id]
			report.Applied, report.Operation = r.Target.Generation, r.Target.Operation
			reports[id] = report
			break
		}
		ack(id, r.Target)
	}
	if err := s.cancel("admin", retry.ID); err != nil {
		t.Fatal(err)
	}
	restart(false)
	r := poll("entry")
	if r.Target == nil || r.Target.Generation != 2*retry.Revision+1 || len(r.Target.Listeners) != 0 || !slices.Equal(r.BlockedRelays, []string{blocked}) {
		t.Fatalf("lost relay exclusion during compensation: %v", r.BlockedRelays)
	}
}
