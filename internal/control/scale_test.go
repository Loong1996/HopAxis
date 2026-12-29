package control

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Run only the controller's synchronous paths. A private SQLite role avoids
// inheriting external database settings. No workers, ports or drivers start.
func scaleServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	db, err := persist.Open(dir, "scale", schema+observeSchema+moduleSchema())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &Server{db: db, options: Options{DataDir: dir, Password: identity.Random()},
		plans: map[string]preview{}, sessions: map[string]time.Time{}}
	if err := s.init(""); err != nil {
		t.Fatal(err)
	}
	return s
}

func scaleTimer(t *testing.T, label string) func() {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	return func() {
		elapsed := time.Since(start)
		runtime.ReadMemStats(&after)
		t.Logf("%s duration=%v alloc=%.2fMiB", label, elapsed, float64(after.TotalAlloc-before.TotalAlloc)/(1<<20))
	}
}

func TestScaleController(t *testing.T) {
	if os.Getenv("HOPAXIS_SCALE") != "1" {
		t.Skip("set HOPAXIS_SCALE=1 to run the large fleet test")
	}
	const nodes, perNode = 1000, 10
	s := scaleServer(t)
	var c spec.Catalog
	for i := range nodes {
		id := fmt.Sprintf("n%04d", i)
		c.Nodes = append(c.Nodes, spec.Node{ID: id, Address: id + ".test", Pool: "20000-20099", Interfaces: []string{"eth0"}})
		c.Templates = append(c.Templates, spec.Template{ID: id, Driver: "native", Protocol: "tcp", Meter: true,
			Allow: []string{"192.0.2.0/24"}, Paths: []spec.Path{{Entry: id}}})
	}
	base := submit(t, s, c, 0)
	overflow := c
	overflow.Nodes = append(slices.Clone(c.Nodes), spec.Node{ID: "extra", Address: "extra.test"})
	if _, err := s.preview("admin", base.Revision, overflow, nil); err == nil {
		t.Fatal("controller accepted 1001 nodes")
	}
	peers := map[string]*x509.Certificate{}
	reports := map[string]spec.Report{}
	for _, n := range c.Nodes {
		peers[n.ID] = join(t, s, n.ID)
		reports[n.ID] = spec.Report{Status: spec.NodeStatus{ID: n.ID, Drivers: []string{"native", "dispatch-v1"}}}
	}
	for i := range nodes * perNode {
		c.Services = append(c.Services, spec.Service{ID: fmt.Sprintf("s%05d", i), TemplateID: c.Nodes[i/perNode].ID,
			Target: fmt.Sprintf("198.51.100.1:%d", 10000+i)})
	}
	handler := s.Handler()
	token := identity.Random()
	s.sessions[identity.Hash(token)] = time.Now().Add(time.Hour)
	call := func(method, path string, input, result any) {
		t.Helper()
		var body bytes.Buffer
		if input != nil {
			if err := json.NewEncoder(&body).Encode(input); err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest(method, "/api/v2"+path, &body)
		r.AddCookie(&http.Cookie{Name: cookieName, Value: token})
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		stop := scaleTimer(t, path)
		handler.ServeHTTP(w, r)
		stop()
		if w.Code != 200 {
			t.Fatalf("%s: HTTP %d %.200s", path, w.Code, w.Body.String())
		}
		t.Logf("%s request=%dB response=%dB", path, r.ContentLength, w.Body.Len())
		if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
	heartbeat := func(id string) *spec.Assignment {
		t.Helper()
		reply, err := s.exchange(peers[id], reports[id])
		if err != nil || !slices.Equal(reply.Interfaces, []string{"eth0"}) {
			t.Fatalf("node %s: interfaces=%v err=%v", id, reply.Interfaces, err)
		}
		if b := reports[id].Batch; b != nil && reply.Ack != b.ID {
			t.Fatalf("node %s: missing usage acknowledgement", id)
		}
		return reply.Target
	}
	var p spec.Preview
	call("POST", "/plans", map[string]any{"revision": base.Revision, "catalog": c}, &p)
	if len(p.Plan.Routes) != len(c.Services) || len(p.Plan.Listeners) != len(c.Services) || len(p.Plan.Order) != nodes {
		t.Fatal("incomplete preview")
	}
	var applied struct{ Job spec.Job }
	call("POST", "/plans/"+p.ID+"/apply", nil, &applied)
	j := applied.Job
	if j.Status != "pending" || !slices.Equal(j.Nodes, p.Plan.Order) {
		t.Fatalf("apply: status=%s nodes=%d", j.Status, len(j.Nodes))
	}
	ack := func(id string, revision int64) {
		t.Helper()
		target := heartbeat(id)
		if target == nil || target.Revision != revision || len(target.Listeners) != perNode || target.Operation == "" {
			t.Fatalf("node %s: incomplete assignment", id)
		}
		for _, l := range target.Listeners {
			if l.NodeID != id {
				t.Fatalf("node %s received listener for %s", id, l.NodeID)
			}
		}
		r := reports[id]
		r.Applied, r.Operation, r.Status.Revision = target.Generation, target.Operation, target.Revision
		reports[id] = r
		if heartbeat(id) != nil {
			t.Fatalf("node %s: assignment repeated after acknowledgement", id)
		}
	}
	all := scaleTimer(t, "pull and acknowledge 1000 nodes")
	stop := scaleTimer(t, "pull and acknowledge first 10 nodes")
	for i, id := range j.Nodes {
		ack(id, j.Revision)
		if i == 9 {
			stop()
		}
	}
	all()
	stop = scaleTimer(t, "first heartbeat after commit")
	if heartbeat(j.Nodes[0]) != nil {
		t.Fatal("unexpected assignment after commit")
	}
	stop()
	latency := make([]time.Duration, nodes)
	stop = scaleTimer(t, "1000 steady heartbeats")
	for i, id := range j.Nodes {
		start := time.Now()
		if heartbeat(id) != nil {
			t.Fatalf("node %s: stale assignment", id)
		}
		latency[i] = time.Since(start)
	}
	stop()
	slices.Sort(latency)
	t.Logf("heartbeat p50=%v p95=%v p99=%v max=%v", latency[499], latency[949], latency[989], latency[999])

	day := time.Now().UTC().Format(time.DateOnly)
	for _, l := range p.Plan.Listeners {
		r := reports[l.NodeID]
		if r.Batch == nil {
			r.Batch = &spec.Batch{ID: identity.Random()}
		}
		r.Batch.Usage = append(r.Batch.Usage, spec.Usage{Day: day, Role: l.Role, NodeID: l.NodeID, ServiceID: l.ServiceID, ListenerID: l.ID, RX: 10, TX: 20})
		reports[l.NodeID] = r
	}
	stop = scaleTimer(t, "1000 heartbeats with 10000 usage rows")
	for _, id := range j.Nodes {
		if heartbeat(id) != nil {
			t.Fatalf("node %s: unexpected assignment on usage report", id)
		}
		r := reports[id]
		r.Batch = nil
		reports[id] = r
	}
	stop()
	var state spec.State
	call("GET", "/state", nil, &state)
	if state.Revision != j.Revision || len(state.Catalog.Services) != len(c.Services) || len(state.Plan.Listeners) != len(c.Services) ||
		len(state.Usage) != len(c.Services) || len(state.Nodes) != nodes || len(state.Jobs) != 2 || len(state.History) != 3 {
		t.Fatalf("incomplete state: rev=%d usage=%d nodes=%d jobs=%d history=%d", state.Revision, len(state.Usage), len(state.Nodes), len(state.Jobs), len(state.History))
	}
	if job := state.Jobs[0]; job.ID != j.ID || job.Status != "succeeded" || job.Completed != nodes || job.Error != "" || len(job.Changes) != 101 ||
		state.History[0].Revision != j.Revision || !slices.Equal(state.History[0].Changes, p.Plan.Changes) {
		t.Fatal("incomplete job or truncated version history")
	}
	for _, n := range state.Nodes {
		if n.Revision != j.Revision || !n.Online || n.Diverged || n.Error != "" {
			t.Fatalf("node %s not synchronized: revision=%d online=%v err=%s", n.ID, n.Revision, n.Online, n.Error)
		}
	}

	// A real subsequent deployment lets the history preview exercise a
	// populated previous plan and verify that only one node would change.
	c.Services[0].Target = "203.0.113.1:443"
	next := submit(t, s, c, j.Revision)
	if !slices.Equal(next.Nodes, []string{c.Nodes[0].ID}) {
		t.Fatalf("single change affected %d nodes", len(next.Nodes))
	}
	ack(next.Nodes[0], next.Revision)
	var rollback spec.Preview
	call("POST", fmt.Sprintf("/history/%d/preview", j.Revision), nil, &rollback)
	if !slices.Equal(rollback.Plan.Order, next.Nodes) || len(rollback.Plan.Changes) != 1 ||
		len(rollback.Plan.Routes) != len(c.Services) || rollback.Plan.Routes[0].Target != p.Plan.Routes[0].Target {
		t.Fatal("history preview failed to restore the previous target")
	}
}
