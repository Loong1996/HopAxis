package control

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIXRemovingLastObservationRetainsNumericAddress(t *testing.T) {
	s, c := fixture(t)
	from, to := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "udp", Allow: []string{"192.0.2.42"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}}}
	submit(t, s, c, 1)
	e := ixLinkFor(t, c, "ix")
	record := ixRecord{From: "a", To: "ix"}
	record.observe("tcp4", identity.Fingerprint(from), identity.Fingerprint(to), []string{"198.51.100.4"}, time.Now())
	persistRecord := func() {
		if err := s.db.Update(func(tx *sql.Tx) error { return applyIX(tx, "ix", ixBook{e.Key: record}) }); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	persistRecord()
	record.expire(time.Now(), "udp")
	persistRecord()
	book, err := ixLoad(s.db)
	if _, ok := book[e.Key]; err != nil || ok {
		t.Fatal("old protocol's grant survived", err, book)
	}
	cur, err := current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	c.Services = []spec.Service{{ID: "x", TemplateID: "t", Target: "192.0.2.3:8889", Port: 20000}}
	plan, err := planner.Build(c, cur.Plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range plan.Listeners {
		if l.NodeID == "ix" {
			if !slices.Equal(l.Allow, []string{"10.1.0.1/32"}) {
				t.Fatal("incorrect narrowing", l.Allow)
			}
			return
		}
	}
	t.Fatal("missing transit")
}

func TestFlowReverseListenerScope(t *testing.T) {
	cur := snapshot{Plan: spec.Plan{Listeners: []spec.Listener{
		{ID: "entry", NodeID: "a", Strategy: "reverse", Tunnel: &spec.Tunnel{RelayID: "back"}},
		{ID: "exit", NodeID: "b", Strategy: "reverse-exit"},
		{ID: "back", NodeID: "a", Strategy: "reverse-accept"},
		{ID: "unrelated", NodeID: "a", Strategy: "reverse-accept"},
	}, Routes: []spec.Route{{Entry: "a", ServiceID: "s", ListenerIDs: []string{"entry", "exit"}}}}}
	_, rows, err := selectedPath(cur, "s", "a")
	if err != nil || len(rows) != 3 || rows[2].ID != "back" {
		t.Fatal(rows, err)
	}
}
