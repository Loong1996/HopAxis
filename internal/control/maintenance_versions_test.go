package control

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Validate what was approved both before queuing and when the node replies.
// All versions, identities and statuses belong to this temporary controller.
func TestNodeVersionSelection(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	c := testConsole(t, s).login(t)
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "v2.2.0", Drivers: []string{"native", "maint-v1", "updates-v1"}, Update: &spec.UpdateState{}}}
	beat := func() spec.Reply {
		t.Helper()
		data, e := s.exchange(peer, r)
		if e != nil {
			t.Fatal(e)
		}
		return data
	}
	beat()
	send := func(status int, prior string) {
		t.Helper()
		cmd := maintRequest{Nodes: []string{"a"}, Action: "rollback", Expected: map[string]maintenanceSelection{"a": {Current: r.Status.Version, Previous: prior}}}
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		c.call(t, "POST /maintenance", string(raw), status)
	}
	send(409, "")
	r.Status.Update.Previous = "v2.1.9"
	r.Status.Update.Busy = true
	beat()
	send(409, "v2.1.9")
	r.Status.Update.Busy = false
	beat()
	send(409, "v2.1.8")
	st, err := s.state("", false)
	if err != nil || st.Nodes[0].Update != nil {
		t.Fatal("private supervisor metadata in public state", err)
	}
	send(200, "v2.1.9")
	task := beat().Maintenance
	if task == nil || task.Version != "v2.1.9" {
		t.Fatal("unbound rollback target", task)
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		_, err := required(tx, spec.Plan{}, spec.Plan{Order: []string{"a"}, Listeners: []spec.Listener{{ID: "p", NodeID: "a", Driver: "native"}}})
		if e, ok := err.(*fail); !ok || e.code != 409 {
			t.Fatal("deployment allowed during maintenance", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	status := func(want string) {
		t.Helper()
		raw, _ := c.call(t, "GET /maintenance", "", 200)
		var items []struct{ Status, Version string }
		if json.Unmarshal(raw, &items) != nil || len(items) == 0 || items[0].Status != want || items[0].Version != "v2.1.9" {
			t.Fatal("wrong maintenance state", string(raw))
		}
	}
	r.Maintenance = &spec.MaintenanceReceipt{ID: identity.Random(), Version: "v2.1.9"}
	if got := beat().MaintenanceAck; got != r.Maintenance.ID {
		t.Fatal("delayed receipt left in local queue")
	}
	status("pending")
	r.Maintenance.ID = task.ID
	beat() // claims requested release, heartbeat is still for the old process
	status("failed")
	r.Maintenance = nil
	send(200, "v2.1.9")
	task = beat().Maintenance
	r.Status.Version = "v2.1.9"
	r.Status.Update.Previous = "v2.2.0"
	r.Maintenance = &spec.MaintenanceReceipt{ID: task.ID, Version: r.Status.Version}
	beat()
	status("succeeded")
	r.Applied = 1000
	if !beat().Diverged {
		t.Fatal("expected divergent snapshot")
	}
	send(409, "v2.2.0")
}

func TestNodeExpiredMaintenanceCannotSucceed(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "v2.1.0", Drivers: []string{"maint-v1", "updates-v1"}}}
	if _, e := s.exchange(peer, report); e != nil {
		t.Fatal(e)
	}
	if err := s.queueMaintenance(maintRequest{Nodes: []string{"a"}, Action: "upgrade", Version: "v2.2.0"}); err != nil {
		t.Fatal(err)
	}
	job, err := s.exchange(peer, report)
	if err != nil || job.Maintenance == nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE maintenance SET expires=? WHERE id=?", time.Now().Unix()-1, job.Maintenance.ID); err != nil {
		t.Fatal(err)
	}
	report.Status.Version = "v2.2.0"
	report.Maintenance = &spec.MaintenanceReceipt{ID: job.Maintenance.ID, Version: report.Status.Version}
	reply, err := s.exchange(peer, report)
	if err != nil || reply.MaintenanceAck != job.Maintenance.ID {
		t.Fatal("node cannot discard obsolete result", err)
	}
	var n int
	if err = s.db.QueryRow("SELECT COUNT(*) FROM maintenance WHERE status='succeeded'").Scan(&n); err != nil || n != 0 {
		t.Fatal("late success", n, err)
	}
}
