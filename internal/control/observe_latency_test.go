package control

import (
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLatencySummaryCountsOnlyAttempts(t *testing.T) {
	now := time.Now()
	sample := func(minutes int, attempts, received int, average float64) probeSummary {
		return probeSummary{Created: now.Add(time.Duration(minutes) * time.Minute), Steps: []probeStep{{Node: "a", Target: "127.0.0.1:9001", Result: spec.ProbeResult{Attempts: attempts, Received: received, Average: average}}}}
	}
	h := latencyHistory{Minutes: 5, Series: []probeSummary{sample(-25, 3, 1, 6), sample(-20, 3, 3, 2), sample(-15, 0, 0, 0), sample(-10, 3, 0, 0), sample(-5, 3, 0, 0), sample(0, 3, 0, 0)}}
	h.summarize(now)
	if st := h.Segments[0]; st.Avg != 3 || st.Attempts != 15 || st.Received != 4 || !st.Alarm || st.Failures != 3 {
		t.Fatal(st)
	}
	h.Segments = nil
	h.summarize(now.Add(time.Hour))
	if h.Segments[0].Alarm {
		t.Fatal("stale alarm")
	}
	h.Segments = nil
	h.Series = append(h.Series, sample(5, 3, 1, 3))
	h.summarize(now.Add(5 * time.Minute))
	if h.Segments[0].Alarm {
		t.Fatal("recovery failed")
	}
}

func TestLatencyScheduleBindsToRevision(t *testing.T) {
	s, c := fixture(t)
	peer := join(t, s, "a")
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "s", TemplateID: "t", Port: 20001, Target: "127.0.0.1:21413"}}
	submit(t, s, c, 1)
	assignment, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id='a'")
	if e != nil {
		t.Fatal(e)
	}
	tick := func(probe *spec.ProbeResult) *spec.ProbeCommand {
		r, e := s.exchange(peer, spec.Report{Applied: assignment.Generation, Operation: assignment.Operation, Probe: probe, Status: spec.NodeStatus{ID: "a", Drivers: []string{"native"}, Resources: &spec.Resources{SampledAt: time.Now()}}})
		if e != nil {
			t.Fatal(e)
		}
		return r.Probe
	}
	tick(nil)
	schedule := func(body string) error {
		_, e := s.scheduleProbe(httptest.NewRequest("POST", "/", strings.NewReader(body)))
		return e
	}
	req := `{"service_id":"s","entry":"a","kind":"tcp","minutes":5,"revision":2}`
	if e := schedule(strings.Replace(req, "tcp", "tcp-chain-rate", 1)); e == nil {
		t.Fatal("allowed recurring bandwidth")
	}
	if e := schedule(req[:len(req)-1] + `,"target":"example.invalid:443"}`); e == nil {
		t.Fatal("allowed arbitrary endpoint")
	}
	if e := schedule(strings.Replace(req, "revision\":2", "revision\":1", 1)); e == nil {
		t.Fatal("stale schedule")
	}
	if e := schedule(req); e != nil {
		t.Fatal(e)
	}
	if e := s.runScheduled(time.Now()); e != nil {
		t.Fatal(e)
	}
	cmd := tick(nil)
	if cmd == nil || cmd.Endpoint != c.Services[0].Target {
		t.Fatal(cmd)
	}
	tick(&spec.ProbeResult{ID: cmd.ID, Status: "done", Attempts: 3, Received: 3, Average: 2})
	inspect := func() latencyHistory {
		data, e := s.observeLatency(httptest.NewRequest("GET", "/?service_id=s&entry=a&kind=tcp", nil))
		if e != nil {
			t.Fatal(e)
		}
		return data.(latencyHistory)
	}
	history := inspect()
	if history.Minutes != 5 || len(history.Series) != 1 || history.Segments[0].Received != 3 {
		t.Fatal(history)
	}
	payload, _ := json.Marshal(history)
	if strings.Contains(string(payload), "secret") {
		t.Fatal("secret in history")
	}
	c.Services[0].Target = "127.0.0.1:21414"
	submit(t, s, c, 2)
	assignment, e = read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id='a'")
	if e != nil {
		t.Fatal(e)
	}
	tick(nil)
	if e := s.runScheduled(time.Now().Add(time.Hour)); e != nil {
		t.Fatal(e)
	}
	if tick(nil) != nil || inspect().Minutes != 0 || len(inspect().Series) != 0 {
		t.Fatal("silently changed monitor target")
	}
}

func TestLatencySegmentQualityAndRecovery(t *testing.T) {
	now := time.Now()
	h := latencyHistory{Minutes: 5}
	add := func(offset, attempts, received int, ms float64) {
		h.Series = append(h.Series, probeSummary{Created: now.Add(time.Duration(offset) * time.Minute), Steps: []probeStep{
			{Node: "a", Target: "127.0.0.1:9001", Result: spec.ProbeResult{Attempts: attempts, Received: received, Average: ms}},
			{Node: "b", Target: "127.0.0.1:9002", Result: spec.ProbeResult{Attempts: 3, Received: 3, Average: 7}},
		}})
	}
	add(-55, 3, 3, 0)
	add(-50, 3, 3, 4)
	add(-45, 0, 0, 0)
	add(-40, 3, 3, 30)
	add(-20, 3, 3, 10)
	add(-15, 3, 0, 0)
	add(-10, 3, 0, 0)
	add(-5, 3, 0, 0)
	add(0, 3, 1, 5)
	h.summarize(now)
	a, b := h.Segments[0], h.Segments[1]
	if a.State != "partial" || *a.P95 != 30 || *a.Jitter != 4 || len(a.Events) != 2 || a.Events[0].State != "alarm" || a.Events[1].State != "recovered" || !a.Events[1].At.Equal(now) {
		t.Fatal(a)
	}
	if b.State != "ok" || *b.Jitter != 0 || *b.P95 != 7 || len(b.Events) != 0 {
		t.Fatal(b)
	}
	h.Series = h.Series[5:8]
	h.summarize(now)
	if x := h.Segments[0]; x.Jitter != nil || x.P95 != nil || !x.Alarm || x.State != "failed" {
		t.Fatal(x)
	}
	h.summarize(now.Add(time.Hour))
	if x := h.Segments[0]; x.State != "stale" || x.Alarm {
		t.Fatal(x)
	}
	add(30, 3, 3, 9)
	h.summarize(now.Add(30 * time.Minute))
	if x := h.Segments[0]; x.Jitter != nil || len(x.Events) != 1 || x.State != "ok" {
		t.Fatal(x)
	}
}

func TestLatencyP95NearestRank(t *testing.T) {
	h := latencyHistory{}
	now := time.Now()
	for i := 20; i > 0; i-- {
		h.Series = append(h.Series, probeSummary{Created: now.Add(-time.Duration(i) * time.Minute), Steps: []probeStep{{Node: "a", Result: spec.ProbeResult{Attempts: 3, Received: 3, Average: float64(i)}}}})
	}
	h.summarize(now)
	if s := h.Segments[0]; *s.P95 != 19 || *s.Jitter != 1 {
		t.Fatal(s)
	}
}
