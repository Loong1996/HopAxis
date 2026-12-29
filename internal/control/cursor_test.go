package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestRolloutCursorRollback(t *testing.T) {
	s, _ := fixture(t)
	c := spec.Catalog{}
	for i := range 5 {
		c.Nodes = append(c.Nodes, spec.Node{ID: fmt.Sprint("n", i), Address: fmt.Sprintf("192.0.2.%d", i+1)})
	}
	submit(t, s, c, 1)
	peers := map[string]*x509.Certificate{}
	paths := []spec.Path{}
	for _, row := range c.Nodes {
		peers[row.ID] = join(t, s, row.ID)
		paths = append(paths, spec.Path{Entry: row.ID})
	}
	c.Templates = []spec.Template{{ID: "tpl", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.12"}, Paths: paths}}
	c.Services = []spec.Service{{ID: "route", TemplateID: "tpl", Port: 23456, Target: "dest.example:443"}}
	j := submit(t, s, c, 2)
	if len(j.Nodes) != 5 || j.Status != "pending" {
		t.Fatal(j)
	}
	poll := func(id string, applied *spec.Assignment) *spec.Assignment {
		t.Helper()
		r := spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "dispatch-v1"}}}
		if applied != nil {
			r.Applied = applied.Generation
			r.Operation = applied.Operation
		}
		reply, e := s.exchange(peers[id], r)
		if e != nil {
			t.Fatal(e)
		}
		return reply.Target
	}
	// Initial progress stays immutable even as ACKs arrive.
	for i := range 3 {
		id := j.Nodes[i]
		sent := poll(id, nil)
		if sent == nil || sent.Generation != 2*j.Revision {
			t.Fatal("out of order", i)
		}
		poll(id, sent)
		s.inflight = nil // force a cold read every time
		progress, err := active(s.db)
		if err != nil || progress.Job.Completed != i+1 || progress.Next.Revision != j.Revision {
			t.Fatal(err, progress.Job)
		}
	}
	var initial deployment
	if err := persist.Load(s.db, "deployment", &initial); err != nil || initial.Job.Completed != 0 {
		t.Fatal("mutable payload", err)
	}
	lost := poll(j.Nodes[3], nil)
	if err := s.cancel("admin", j.ID); err != nil {
		t.Fatal(err)
	}
	for i := 3; i >= 0; i-- {
		id := j.Nodes[i]
		var last *spec.Assignment
		if i == 3 {
			last = lost
		}
		undo := poll(id, last)
		if undo == nil || len(undo.Listeners) != 0 || undo.Generation != j.Revision*2+1 {
			t.Fatal("invalid compensation", i, undo)
		}
		s.inflight = nil
		poll(id, undo)
	}
	if err := persist.Load(s.db, "deployment-progress", &initial); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("live cursor after rollback", err)
	}
	state, err := s.state("", true)
	if err != nil || state.Revision != 2 || state.Jobs[0].Status != "failed" {
		t.Fatal(err, state.Revision)
	}
	if poll(j.Nodes[4], nil) != nil {
		t.Fatal("unrelated node received assignment")
	}
	// A revoked and subsequently removed node cannot pass old state to a new machine.
	id := j.Nodes[0]
	if _, err = s.registration(id, true); err != nil {
		t.Fatal(err)
	}
	c.Services = nil
	c.Templates = nil
	saved := c.Nodes[0]
	c.Nodes = c.Nodes[1:]
	submit(t, s, c, 2)
	cur, err := current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	c.Nodes = append(c.Nodes, saved)
	submit(t, s, c, cur.Revision)
	peers[id] = join(t, s, id)
	if poll(id, nil) != nil {
		t.Fatal("recreated identity inherited assignment")
	}
}

func TestCursorGuardsAndLegacy(t *testing.T) {
	s, _ := fixture(t)
	d := deployment{Job: spec.Job{ID: "one", Revision: 2, Nodes: []string{"a", "ix"}, Status: "pending"}}
	if err := s.db.Update(func(tx *sql.Tx) error { return persist.Save(tx, "deployment", d) }); err != nil {
		t.Fatal(err)
	}
	if v, e := active(s.db); e != nil || v.Job.ID != "one" {
		t.Fatal("legacy", e)
	}
	if err := persist.Save(s.db, "deployment-progress", rolloutCursor{ID: "wrong", Revision: 2, Length: 2, Status: "pending"}); err != nil {
		t.Fatal(err)
	}
	if _, e := active(s.db); e == nil {
		t.Fatal("accepted mismatched progress")
	}
	job := spec.Job{Changes: make([]string, 123)}
	summary := jobSummary(job)
	raw, _ := json.Marshal(summary)
	if len(summary.Changes) != 101 || job.Changes[100] != "" || !strings.Contains(string(raw), "23 项") {
		t.Fatal("invalid summary")
	}
}
