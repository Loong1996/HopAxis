package control

import (
	"encoding/json"
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"strings"
	"testing"
	"time"
)

func checkRouteTelemetry(t *testing.T, s *Server, revision int64) {
	t.Helper()
	site := testConsole(t, s)
	path := "GET /route-health?service=web&entry=a"
	site.call(t, path, "", 401)
	admin := site.login(t)
	request := func(action string, revision int64, confirm bool, want int) {
		admin.call(t, "POST /route-health/watch", fmt.Sprintf(`{"service":"web","entry":"a","revision":%d,"action":%q,"confirm":%t}`, revision, action, confirm), want)
	}
	request("watch", revision-1, false, 409)
	request("capture", revision, false, 422)
	request("watch", revision, false, 200)
	accessAwait(t, "both live listeners with real post-policy upload and reply", func() bool {
		raw, _ := admin.call(t, path, "", 200)
		if strings.Contains(string(raw), "Ticket") || strings.Contains(string(raw), "FromKey") {
			t.Fatal("private data")
		}
		var view healthPath
		if err := json.Unmarshal(raw, &view); err != nil {
			t.Fatal(err)
		}
		if len(view.Hops) != 2 || len(view.Sources) != 1 {
			return false
		}
		for _, h := range view.Hops {
			if !h.Online || !h.Applied || len(h.Allowed) == 0 || len(h.Counters) != 1 || h.Counters[0].Up < 4 || h.Counters[0].Down < 4 || h.Counters[0].FirstUS == 0 {
				return false
			}
		}
		return true
	})
	request("capture", revision, true, 200)
	// The ticket is never part of readback, even for the initiator.
	first, _ := admin.call(t, path, "", 200)
	if strings.Contains(string(first), "ticket") || !strings.Contains(string(first), "capture_until") {
		t.Fatal("capture was not isolated")
	}
	other := site.login(t)
	body, _ := other.call(t, path, "", 200)
	if strings.Contains(string(body), "capture_until") {
		t.Fatal("cross-session capture leak")
	}
	request("stop", revision, false, 200)
}
func TestFlowWatchAlertsAndRecovery(t *testing.T) {
	start := time.Unix(5000, 0)
	w := &flowWatch{}
	v := spec.FlowRow{ID: "a", Epoch: 10, Network: "tcp"}
	state := spec.State{Plan: spec.Plan{Listeners: []spec.Listener{{NodeID: "edge", Role: "entry", ID: "a", Port: 18080}}}}
	s := &Server{}
	s.flows.nodes = map[string]*flowNode{"edge": {rows: map[string]*flowWatch{"a/tcp": w}}}
	for i := range 3 {
		v.Up += 20
		v.Opened++
		w.update(v, start.Add(time.Duration(15*i)*time.Second))
		if i < 2 && w.Issue != "" {
			t.Fatal("premature alert")
		}
	}
	if w.Issue != "oneway" {
		t.Fatal(w)
	}
	next := map[string]string{}
	s.flowAlertsFor(state, next, nil, "both")
	initial := noticeDiff(nil, next, "", "")
	if initial == nil || !strings.Contains(initial.Message, "无回传") || noticeDiff(next, next, "", "") != nil {
		t.Fatal("missing alert or duplicate", initial)
	}
	v.Down++
	w.update(v, start.Add(31*time.Second))
	s.flowAlertsFor(state, map[string]string{}, nil, "both")
	if w.Issue != "" || w.LastReply == 0 {
		t.Fatal("no recovery")
	}
	after := map[string]string{}
	s.flowAlertsFor(state, after, map[string]noticeState{"smtp": {Open: next}}, "both")
	if b := noticeDiff(next, after, "", ""); b == nil || !strings.Contains(b.Message, "已解除") {
		t.Fatal("missing recovery notice")
	}
	v.ACL = 3
	if !w.update(v, start.Add(time.Minute)) || w.update(v, start.Add(2*time.Minute)) {
		t.Fatal("repeated denial threshold")
	}
}
func TestFlowLeaseRejectsStalePeerAndRevocation(t *testing.T) {
	now := time.Now()
	s := &Server{sessions: map[string]time.Time{"owner": now.Add(time.Hour)}}
	s.heartbeat = &heartbeatIndex{flows: map[string]*flowListener{"one": {Node: "n", Role: "entry", Protocol: "tcp"}}}
	r := spec.Report{Applied: 1, Status: spec.NodeStatus{ID: "n", Drivers: []string{spec.RouteHealthFeature}}}
	s.flowExchange(r, &spec.Reply{}, "key", now)
	n := s.flows.nodes["n"]
	q := &flowLease{session: "owner", request: spec.FlowRequest{Ticket: "random", Until: now.Unix() + 45, Listeners: []string{"one"}}}
	n.focus = q
	r.Flows = &spec.FlowReport{Capture: &spec.FlowCapture{Ticket: "random", IP: "192.0.2.7", Network: "tcp", Listener: "other", At: now.Unix()}}
	s.flowExchange(r, &spec.Reply{}, "key", now)
	if q.sample != nil {
		t.Fatal("wrong listener")
	}
	r.Flows.Capture.Listener = "one"
	s.flowExchange(r, &spec.Reply{}, "key", now)
	if q.sample == nil {
		t.Fatal("grant ignored")
	}
	delete(s.sessions, "owner")
	s.flowExchange(r, &spec.Reply{}, "key", now)
	if n.focus != nil {
		t.Fatal("revoked session")
	}
	n.focus = q
	s.flowExchange(r, &spec.Reply{}, "new", now)
	if s.flows.nodes["n"].focus != nil {
		t.Fatal("rebound key")
	}
}
