package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func fixture(t *testing.T) (*Server, spec.Catalog) {
	t.Helper()
	s, e := Open(Options{DataDir: t.TempDir(), Password: "testing-credential-2026", Version: "v2.0.0"})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	if "Test"+os.Getenv("HOPAXIS_RUNTIME_TEST") == t.Name() && !s.db.External() {
		t.Fatal("fixture did not open the requested external database")
	}
	c := spec.Catalog{Nodes: []spec.Node{{ID: "a", Address: "10.1.0.1"}, {ID: "ix", Address: "10.1.0.2", Pool: "20001-20003"}}}
	j := submit(t, s, c, 0)
	if j.Status != "succeeded" {
		t.Fatal(j)
	}
	return s, c
}
func submit(t *testing.T, s *Server, c spec.Catalog, rev int64) spec.Job {
	t.Helper()
	p, e := s.preview("admin", rev, c, nil)
	if e != nil {
		t.Fatal(e)
	}
	j, e := s.apply("admin", p.ID)
	if e != nil {
		t.Fatal(e)
	}
	return j
}
func join(t *testing.T, s *Server, id string) *x509.Certificate {
	t.Helper()
	reg, e := s.registration(id, false)
	if e != nil {
		t.Fatal(e)
	}
	csr, _, e := identity.CSR(id, "")
	if e != nil {
		t.Fatal(e)
	}
	req := spec.Enrollment{ID: id, CSR: csr, Token: reg["token"].(string)}
	cert, e := s.enroll(req)
	if e != nil {
		t.Fatal(e)
	}
	peer, e := parse(cert)
	if e != nil {
		t.Fatal(e)
	}
	req.CSR, _, _ = identity.CSR(id, "")
	if _, err := s.enroll(req); err == nil {
		t.Fatal("token replay by another key")
	}
	if _, e = s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "gost-relay"}}}); e != nil {
		t.Fatal(e)
	}
	return peer
}

func TestCommittedVersionAndConcurrency(t *testing.T) {
	s, c := fixture(t)
	var previews []spec.Preview
	for i := range 100 {
		catalog := c
		catalog.Nodes = append(append([]spec.Node{}, c.Nodes...), spec.Node{ID: "x", Address: "x.example.com", UpMbps: i})
		p, e := s.preview("admin", 1, catalog, nil)
		if e != nil {
			t.Fatal(e)
		}
		previews = append(previews, p)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for _, p := range previews {
		wg.Go(func() {
			j, e := s.apply("admin", p.ID)
			if e == nil {
				wins.Add(1)
				again, e := s.apply("admin", p.ID)
				if e != nil || again.ID != j.ID {
					t.Errorf("retry not idempotent %v", e)
				}
			} else {
				var status *fail
				if !errors.As(e, &status) || status.code != 409 {
					t.Errorf("unexpected %v", e)
				}
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("concurrent winners %d", wins.Load())
	}
}

func TestCancelAndCompensateUnknown(t *testing.T) {
	s, c := fixture(t)
	peers := map[string]*x509.Certificate{"a": join(t, s, "a"), "ix": join(t, s, "ix")}
	c.Templates = []spec.Template{{ID: "t", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "gost", Allow: []string{"192.0.2.12"}, Protocol: "both"}}
	c.Services = []spec.Service{{ID: "test", TemplateID: "t", Port: 1000, Target: "target.test:443"}}
	j := submit(t, s, c, 1)
	if j.Nodes[0] != "ix" {
		t.Fatal(j)
	}
	ops := map[int64]map[string]string{}
	ack := func(id string, gen int64) *spec.Assignment {
		t.Helper()
		r, err := s.exchange(peers[id], spec.Report{Applied: gen, Operation: ops[gen][id], Status: spec.NodeStatus{ID: id, Drivers: []string{"gost-relay"}}})
		if err != nil {
			t.Fatal(err)
		}
		if r.Target != nil {
			g := r.Target.Generation
			if ops[g] == nil {
				ops[g] = map[string]string{}
			}
			ops[g][id] = r.Target.Operation
		}
		return r.Target
	}
	if ack("a", 0) != nil {
		t.Fatal("entry sent before relay")
	}
	target := ack("ix", 0)
	if target == nil || target.Listeners[0].Tunnel.Key == "" {
		t.Fatal("missing relay key")
	}
	ack("ix", target.Generation)
	inbound := ack("a", 0)
	if inbound == nil || inbound.Listeners[0].Tunnel.Key != "" {
		t.Fatal("private key escaped")
	}
	if err := s.cancel("admin", j.ID); err != nil {
		t.Fatal(err)
	}
	// A's lost receipt cannot cause a premature commit.
	u := ack("a", inbound.Generation)
	if u == nil || len(u.Listeners) != 0 || u.Generation <= inbound.Generation {
		t.Fatal("old version not restored")
	}
	ack("a", u.Generation)
	v := ack("ix", target.Generation)
	if v == nil || len(v.Listeners) > 0 {
		t.Fatal("relay not reverted")
	}
	ack("ix", v.Generation)
	st, e := s.state("", true)
	if e != nil || st.Revision != 1 || st.Jobs[0].Status != "failed" {
		t.Fatal(e, st.Jobs)
	}
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), target.Listeners[0].Tunnel.Password) {
		t.Fatal("secrets in state")
	}
}
func TestReplayAndRevocation(t *testing.T) {
	s, c := fixture(t)
	p := join(t, s, "a")
	u := spec.Usage{NodeID: "a", Role: "entry", ServiceID: "svc", Day: time.Now().UTC().Format(time.DateOnly), ListenerID: "listener", RX: 12345}
	b := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{u}}
	r := spec.Report{Status: spec.NodeStatus{ID: "a"}, Batch: &b}
	for range 3 {
		reply, e := s.exchange(p, r)
		if e != nil || reply.Ack != b.ID {
			t.Fatal(reply, e)
		}
	}
	b.Usage[0].RX++
	if _, e := s.exchange(p, r); e == nil {
		t.Fatal("batch conflict accepted")
	}
	state, e := s.state("", false)
	if e != nil || len(state.Usage) != 1 || state.Usage[0].RX != u.RX {
		t.Fatal(e, state.Usage)
	}
	if _, e := s.registration("a", true); e != nil {
		t.Fatal(e)
	}
	if _, e = s.exchange(p, r); e == nil {
		t.Fatal("revoked key accepted")
	}
	next := join(t, s, "a")
	c.Nodes = c.Nodes[1:]
	submit(t, s, c, 1)
	if _, e := s.exchange(next, r); e == nil {
		t.Fatal("deleted node retained credentials")
	}
}
func TestOfflineBackupChecks(t *testing.T) {
	s, _ := fixture(t)
	if _, e := Open(s.options); e == nil {
		t.Fatal("opened two writers")
	}
	dir := t.TempDir()
	broken := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(broken, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if Restore(broken, t.TempDir()) == nil {
		t.Fatal("invalid db restored")
	}
	if Restore(broken, dir) == nil {
		t.Fatal("restored over nonempty folder")
	}
	if _, e := read[snapshot](s.db, "SELECT body FROM versions WHERE revision=100"); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("missing record")
	}
}
