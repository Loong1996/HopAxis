package control

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestObserveAuthorizedWorkflow(t *testing.T) {
	s, c := fixture(t)
	a, b := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "test", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "native", Protocol: "both", Allow: []string{"192.0.2.1"}}}
	c.Services = []spec.Service{{ID: "hk", TemplateID: "test", Port: 10003, Target: "target.test:443"}}
	submit(t, s, c, 1)
	tick := func(id string, p *spec.ProbeResult) *spec.ProbeCommand {
		t.Helper()
		peer := a
		if id == "ix" {
			peer = b
		}
		a, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if e != nil {
			t.Fatal(e)
		}
		st := spec.NodeStatus{ID: id, Drivers: []string{"native"}, Resources: &spec.Resources{SampledAt: time.Now(), ProbePort: 31131}}
		reply, e := s.exchange(peer, spec.Report{Applied: a.Generation, Operation: a.Operation, Status: st, Probe: p})
		if e != nil {
			t.Fatal(e)
		}
		return reply.Probe
	}
	tick("ix", nil)
	tick("a", nil)
	start := func(in string) error {
		_, e := s.observeStart(httptest.NewRequest("POST", "/", strings.NewReader(in)))
		return e
	}
	if start(`{"kind":"tcp","service_id":"hk","entry":"a","target":"example.invalid:9"}`) == nil {
		t.Fatal("unknown target accepted")
	}
	if start(`{"kind":"tcp-rate","service_id":"hk","entry":"a","hop":1}`) == nil {
		t.Fatal("external speed target")
	}
	req := `{"kind":"udp-rate","service_id":"hk","entry":"a"}`
	if e := start(req); e != nil {
		t.Fatal(e)
	}
	if start(req) == nil {
		t.Fatal("overlap accepted")
	}
	if tick("a", nil) != nil {
		t.Fatal("dispatched before receiver ready")
	}
	recv := tick("ix", nil)
	if recv == nil || !recv.Receive || recv.Secret == "" {
		t.Fatal("receiver missing")
	}
	tick("a", &spec.ProbeResult{ID: recv.ID, Status: "ready"})
	if tick("a", nil) != nil {
		t.Fatal("accepted spoofed receiver report")
	}
	tick("ix", &spec.ProbeResult{ID: recv.ID, Status: "ready"})
	send := tick("a", nil)
	if send == nil || send.Secret != recv.Secret || send.Port != 31131 {
		t.Fatal("sender missing")
	}
	results := func() []probeSummary {
		out, e := s.observeTests(httptest.NewRequest("GET", "/", nil))
		if e != nil {
			t.Fatal(e)
		}
		data, _ := json.Marshal(out)
		if strings.Contains(string(data), recv.Secret) {
			t.Fatal("test secret exposed")
		}
		return out.([]probeSummary)
	}
	if results()[0].Finished {
		t.Fatal("premature success")
	}
	tick("ix", &spec.ProbeResult{ID: recv.ID, Status: "done", Upload: &spec.Throughput{Bytes: 123}})
	tick("a", &spec.ProbeResult{ID: send.ID, Status: "done", Download: &spec.Throughput{Bytes: 456}})
	if out := results()[0]; !out.Finished || out.Steps[1].Result.Download.Bytes != 456 {
		t.Fatal(out)
	}
	series, e := s.observeHistory(httptest.NewRequest("GET", "/?node=a", nil))
	if e != nil || len(series.([]recordPoint)) == 0 {
		t.Fatal(series, e)
	}
}
