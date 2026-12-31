package control

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIXIndependentTransportsAndRotatingNAT(t *testing.T) {
	now := time.Unix(100000, 0)
	link := &ixState{edge: planner.IXLink{From: "from", To: "to", Protocol: "both"}}
	for i, proto := range []string{"tcp4", "udp4", "tcp4", "udp4"} {
		if link.lane() != laneIndex(proto) {
			t.Fatalf("round %d starved %s", i, proto)
		}
		link.scheduleLane(link.lane(), "", now)
		now = now.Add(100 * time.Second)
	}
	var r ixRecord
	r.observe("tcp4", "from", "to", []string{"192.0.2.1", "192.0.2.1", "192.0.2.1"}, now)
	r.observe("udp4", "from", "to", []string{"192.0.2.2"}, now.Add(time.Second))
	r.observe("tcp4", "from", "to", []string{"192.0.2.3"}, now.Add(5*time.Minute))
	if len(r.TCP) != 2 || len(r.UDP) != 1 || len(r.Peer) != 3 {
		t.Fatal(r)
	}
	r.expire(now.Add(ixOverlap), "both")
	if !slices.Equal(r.Peer, []string{"192.0.2.2", "192.0.2.3"}) {
		t.Fatal(r)
	}
	for i := range 32 {
		r.observe("tcp4", "from", "to", []string{fmt.Sprintf("192.0.2.%d", 20+i)}, now.Add(ixOverlap+time.Duration(i)*time.Second))
	}
	if len(r.TCP) != spec.MaxIXPeers || len(r.UDP) != 1 {
		t.Fatal(r)
	}
	r.observe("tcp4", "replacement", "to", []string{"192.0.2.9"}, now.Add(2*ixOverlap))
	if !slices.Equal(r.Peer, []string{"192.0.2.9"}) || len(r.UDP) > 0 {
		t.Fatal("inherited old identity", r)
	}
}
func TestIXRecheckOnReconnectAndDenial(t *testing.T) {
	var s Server
	now := time.Now()
	state := &ixState{edge: planner.IXLink{From: "a", To: "b", Protocol: "tcp"}}
	s.ix.byNode = map[string][]*ixState{"a": {state}, "b": {state}}
	s.ix.contacts = map[string]ixContact{}
	st := spec.NodeStatus{ID: "a", Version: "v2.8.0"}
	s.ixContactStatus(st, now)
	state.probeAt = now.Add(time.Hour)
	s.ixContactStatus(st, now.Add(8*time.Second))
	if state.probeAt.IsZero() {
		t.Fatal("every heartbeat retriggered")
	}
	s.ixContactStatus(st, now.Add(40*time.Second))
	if !state.probeAt.IsZero() {
		t.Fatal("reconnect did not recheck")
	}
	state.probeAt = now.Add(time.Hour)
	listener := &flowListener{Node: "b", Role: "transit", from: []string{"a"}}
	s.ixRecheck("a", now.Add(time.Minute), listener, "tcp")
	if state.probeAt.IsZero() {
		t.Fatal("entry denial incorrectly rechecked")
	}
	s.ixRecheck("b", now.Add(time.Minute), listener, "tcp")
	if !state.probeAt.IsZero() {
		t.Fatal("receiver denial did not recheck")
	}
}
func TestIXManualIsScoped(t *testing.T) {
	s, err := Open(Options{DataDir: t.TempDir(), Password: "testing-credential-2026", Version: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := spec.Catalog{Nodes: []spec.Node{{ID: "a", Address: "192.0.2.3"}, {ID: "b", Address: "192.0.2.5", Pool: "18081-18088", IXProbePort: 18086}}, Templates: []spec.Template{{ID: "a", Driver: "native", Protocol: "both", Allow: []string{"0.0.0.0/0"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"b"}}}}}}
	submit(t, s, c, 0)
	edge := ixLinkFor(t, c, "b")
	web := testConsole(t, s)
	web.call(t, "POST /ix-sources/check", "{}", 401)
	admin := web.login(t)
	admin.call(t, "POST /ix-sources/check", `{"key":"bad","revision":0}`, 409)
	admin.call(t, "POST /ix-sources/check", `{"key":"bad","revision":1}`, 404)
	req := fmt.Sprintf(`{"key":%q,"revision":1}`, edge.Key)
	admin.call(t, "POST /ix-sources/check", req, 200)
	admin.call(t, "POST /ix-sources/check", req, 429)
}
