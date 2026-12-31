package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type routeFixture struct {
	s     *Server
	certs map[string]*x509.Certificate
	data  map[string]spec.Assignment
}

func diagnosticFixture(t *testing.T, proto string, legacy bool) *routeFixture {
	t.Helper()
	s, c := fixture(t)
	f := &routeFixture{s: s, certs: map[string]*x509.Certificate{"a": join(t, s, "a"), "ix": join(t, s, "ix")}, data: map[string]spec.Assignment{}}
	c.Templates = []spec.Template{{ID: "via", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "native", Protocol: proto, Allow: []string{"127.0.0.1"}}}
	c.Services = []spec.Service{{ID: "diag", TemplateID: "via", Port: 10004, Target: "127.0.0.1:7001"}}
	submit(t, s, c, 1)
	for _, id := range []string{"ix", "a"} {
		x, err := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if err != nil {
			t.Fatal(err)
		}
		f.data[id] = x
		f.beat(t, id, nil, legacy && id == "ix")
	}
	return f
}
func (f *routeFixture) beat(t *testing.T, id string, result *spec.ProbeResult, legacy bool) *spec.ProbeCommand {
	t.Helper()
	a := f.data[id]
	st := spec.NodeStatus{ID: id, Revision: a.Revision, Drivers: []string{"native"}, Resources: &spec.Resources{AppliedGeneration: a.Generation, Chain: true, Speed: true, ProbePort: 19001}}
	if !legacy {
		st.Drivers = append(st.Drivers, spec.RouteProbeFeature)
	}
	v, e := f.s.exchange(f.certs[id], spec.Report{Applied: a.Generation, Operation: a.Operation, Probe: result, Status: st})
	if e != nil {
		t.Fatal(e)
	}
	return v.Probe
}
func (f *routeFixture) start(t *testing.T) probeSummary {
	t.Helper()
	input := `{"service_id":"diag","entry":"a","revision":2,"kind":"diagnose"}`
	req := func(body string) error {
		_, e := f.s.observeStart(httptest.NewRequest("POST", "/", strings.NewReader(body)))
		return e
	}
	for _, v := range []string{strings.Replace(input, `"revision":2,`, "", 1), strings.Replace(input, `"revision":2`, `"revision":1`, 1), input[:len(input)-1] + `,"endpoint":"192.0.2.1:7000"}`, input[:len(input)-1] + `,"hop":1}`, input[:len(input)-1] + `,"load":{"seconds":1,"mbps":1}}`} {
		if req(v) == nil {
			t.Fatal("invalid request", v)
		}
	}
	value, err := f.s.observeStart(httptest.NewRequest("POST", "/", strings.NewReader(input)))
	if err != nil {
		t.Fatal(err)
	}
	if req(input) == nil {
		t.Fatal("started an overlapping task")
	}
	return value.(probeSummary)
}
func TestRouteProbeUDPOnlyLifecycle(t *testing.T) {
	f := diagnosticFixture(t, "udp", false)
	first := f.start(t)
	if len(first.Steps) != 3 || first.Finished {
		t.Fatal(first)
	}
	if f.beat(t, "a", nil, false) != nil {
		t.Fatal("sending before ready")
	}
	rx := f.beat(t, "ix", nil, false)
	if rx == nil || !rx.Receive || rx.Kind != spec.DatagramKind || rx.Port != 19001 || rx.Datagram == nil {
		t.Fatal("receiver missing")
	}
	f.beat(t, "ix", &spec.ProbeResult{ID: rx.ID, Status: "ready"}, false)
	tx := f.beat(t, "a", nil, false)
	if tx == nil || tx.Receive || tx.Secret != rx.Secret || tx.Datagram.NextListener != rx.ListenerID {
		t.Fatal("sender not tied to lane")
	}
	f.beat(t, "a", &spec.ProbeResult{ID: tx.ID, Status: "done", Datagram: &spec.DatagramMeasurement{Verdict: "reply", Sent: 8, Received: 6, RTT: 1.2, Jitter: .1}}, false)
	f.beat(t, "ix", &spec.ProbeResult{ID: rx.ID, Status: "done", Datagram: &spec.DatagramMeasurement{Verdict: "reply", Sent: 7, Received: 7, Jitter: .3}}, false)
	target := f.beat(t, "ix", nil, false)
	if target == nil || target.Datagram == nil || !target.Datagram.External || target.Secret != "" || target.Endpoint != "127.0.0.1:7001" {
		t.Fatal("expected terminal check")
	}
	f.beat(t, "ix", &spec.ProbeResult{ID: target.ID, Status: "done", Datagram: &spec.DatagramMeasurement{Verdict: "silent", Sent: 1}}, false)
	raw, err := f.s.observeTests(httptest.NewRequest("GET", "/?live="+first.ID, nil))
	if err != nil {
		t.Fatal(err)
	}
	history := raw.([]probeSummary)
	b, _ := json.Marshal(history)
	if len(history) != 1 || !history[0].Finished || !strings.Contains(string(b), "silent") || strings.Contains(string(b), rx.Secret) || strings.Contains(string(b), rx.Datagram.Operation) {
		t.Fatal("history or secret leakage")
	}
	if x, e := f.s.observeTests(withPrincipal(httptest.NewRequest("GET", "/", nil), principal{staff: &staffProfile{}})); e != nil || len(x.([]probeSummary)) != 0 {
		t.Fatal("staff saw diagnostic history")
	}
}
func TestRouteProbeFallbackAndRevocation(t *testing.T) {
	t.Run("old peer", func(t *testing.T) {
		f := diagnosticFixture(t, "both", true)
		v := f.start(t)
		if len(v.Steps) != 4 || v.Steps[2].Result.Status != "skipped" || v.Steps[3].Result.Status != "skipped" {
			t.Fatal(v)
		}
		for _, node := range []string{"a", "ix"} {
			cmd := f.beat(t, node, nil, node == "ix")
			if cmd == nil || cmd.Kind != "tcp" || cmd.Datagram != nil {
				t.Fatal("broken TCP fallback")
			}
			f.beat(t, node, &spec.ProbeResult{ID: cmd.ID, Status: "done", Attempts: 3, Received: 3}, node == "ix")
		}
		if f.beat(t, "ix", nil, true) != nil {
			t.Fatal("sent a UDP task to an older peer")
		}
	})
	t.Run("withdrawn", func(t *testing.T) {
		f := diagnosticFixture(t, "udp", false)
		f.start(t)
		if f.beat(t, "ix", nil, true) != nil || f.beat(t, "a", nil, false) != nil {
			t.Fatal("lost capability allowed a test")
		}
	})
	t.Run("tcp only", func(t *testing.T) {
		v := diagnosticFixture(t, "tcp", false).start(t)
		if len(v.Steps) != 2 || v.Steps[0].UDP != "" || v.Steps[1].UDP != "" {
			t.Fatal(v)
		}
	})
}
func TestRouteProbeRejectMalformed(t *testing.T) {
	c := spec.ProbeCommand{ID: "one", Kind: spec.DatagramKind, Datagram: &spec.DatagramBinding{External: true}}
	for _, v := range []spec.DatagramMeasurement{
		{Sent: 1, Received: 2, Verdict: "reply"}, {Sent: 1, Received: 1, Verdict: "silent"}, {Sent: 8, Received: 1, Verdict: "reply"}, {Sent: 1, RTT: 1, Verdict: "refused"}, {Sent: 1, Verdict: "bad"}, {Sent: 1, Received: 1, Jitter: 4, Verdict: "reply"},
	} {
		if validDiagnostic(c, spec.ProbeResult{ID: c.ID, Status: "done", Datagram: &v}) {
			t.Fatal(v)
		}
	}
}
func TestRouteProbeRotatingPeers(t *testing.T) {
	s, c := fixture(t)
	join(t, s, "a")
	join(t, s, "ix")
	src, dst := c.Nodes[0], c.Nodes[1]
	src.Address = "entry.example.test"
	key := planner.IXSourceKey(src, dst, dst.Address)
	a, _ := streamPeerID(s.db, src.ID)
	b, _ := streamPeerID(s.db, dst.ID)
	rec := ixRecord{From: src.ID, To: dst.ID, DNS: []string{"192.0.2.9"}}
	now := time.Now()
	rec.observe("udp4", a, b, []string{"192.0.2.7", "192.0.2.8"}, now)
	if err := persist.Save(s.db, ixBookKey, ixBook{key: rec}); err != nil {
		t.Fatal(err)
	}
	cur := snapshot{Plan: spec.Plan{IXSources: map[string][]string{key: {"192.0.2.9", "192.0.2.7", "192.0.2.8", "192.0.2.10"}}}}
	l := spec.Listener{ID: "x", NodeID: dst.ID, Role: "transit", Driver: "native", Protocol: "udp", Allow: []string{"192.0.2.7/32", "192.0.2.8/32", "192.0.2.9/32", "192.0.2.10/32"}}
	act := l
	act.Allow = []string{"192.0.2.7/32", "192.0.2.9/32", "192.0.2.10/32"}
	if e := s.db.Update(func(tx *sql.Tx) error {
		peers, e := measurementPeers(tx, cur, src, dst, l, act, dst.Address+":20001", true)
		if e != nil || !slices.Equal(peers, []string{"192.0.2.7", "192.0.2.9"}) {
			return fmt.Errorf("got %v, %v", peers, e)
		}
		src.EgressIP = "192.0.2.10"
		peers, e = measurementPeers(tx, cur, src, dst, l, act, dst.Address+":20001", true)
		if e != nil || !slices.Equal(peers, []string{"192.0.2.10"}) {
			return fmt.Errorf("fixed %v %v", peers, e)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
}
