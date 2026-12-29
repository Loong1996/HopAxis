package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestObserveTraceAuthorization(t *testing.T) {
	s, c := fixture(t)
	a, b := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "route", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "native", Protocol: "both", Allow: []string{"192.0.2.1"}}}
	c.Services = []spec.Service{{ID: "s", TemplateID: "route", Port: 10003, Target: "target.test:443"}}
	submit(t, s, c, 1)
	tick := func(id, address string, result *spec.ProbeResult) *spec.ProbeCommand {
		t.Helper()
		peer := a
		if id == "ix" {
			peer = b
		}
		x, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if e != nil {
			t.Fatal(e)
		}
		st := spec.NodeStatus{ID: id, Revision: x.Revision, Drivers: []string{"native"}, Resources: &spec.Resources{AppliedGeneration: x.Generation, Addresses: []string{address}, LinuxTools: &spec.LinuxTools{TraceEnabled: true, Traceroute: true, MTR: true}}}
		reply, e := s.exchange(peer, spec.Report{Applied: x.Generation, Operation: x.Operation, Status: st, Probe: result})
		if e != nil {
			t.Fatal(e)
		}
		return reply.Probe
	}
	tick("ix", "10.1.0.3", nil)
	tick("a", "10.1.0.1", nil)
	req := func(body string) *http.Request { return httptest.NewRequest("POST", "/", strings.NewReader(body)) }
	const input = `{"service_id":"s","entry":"a","hop":0,"kind":"traceroute"`
	const auth = input + `,"revision":2}`
	if _, e := s.observeAuthorize(req(auth)); e == nil {
		t.Fatal("unverified peer IP")
	}
	tick("ix", "10.1.0.2", nil)
	for _, bad := range []string{strings.Replace(auth, "0", "1", 1), strings.Replace(auth, "traceroute", "sh", 1), strings.Replace(auth, "2", "1", 1), input + `,"revision":2,"target":"127.0.0.1"}`, input + `,"revision":2,"args":["-n"]}`} {
		if _, e := s.observeAuthorize(req(bad)); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := s.observeStart(req(input + "}")); e == nil {
		t.Fatal("missing grant")
	}
	grant, e := s.observeAuthorize(req(auth))
	if e != nil {
		t.Fatal(e)
	}
	token := grant.(map[string]any)["grant"].(string)
	body := fmt.Sprintf(input+`,"grant":%q}`, token)
	if _, e = s.observeStart(req(strings.Replace(body, "traceroute", "mtr", 1))); e == nil {
		t.Fatal("wrong kind")
	}
	if _, e = s.observeStart(req(body)); e != nil {
		t.Fatal(e)
	}
	if tick("ix", "10.1.0.2", nil) != nil {
		t.Fatal("peer received command")
	}
	cmd := tick("a", "10.1.0.1", nil)
	if cmd == nil || cmd.Trace == nil || cmd.Trace.Node != "ix" || cmd.Endpoint != "10.1.0.2:20001" {
		t.Fatal(cmd)
	}
	tick("a", "10.1.0.1", &spec.ProbeResult{ID: cmd.ID, Status: "done", Output: " 1  10.1.0.2  1.0 ms"})
	out, e := s.observeTests(req(""))
	if e != nil || out.([]probeSummary)[0].Steps[0].Result.Output == "" {
		t.Fatal(e, out)
	}
	if x, e := s.observeTests(withPrincipal(req(""), principal{staff: &staffProfile{}})); e != nil || len(x.([]probeSummary)) != 0 {
		t.Fatal("staff visible", x, e)
	}
	cur, e := current(s.db)
	if e != nil {
		t.Fatal(e)
	}
	e = s.db.Update(func(tx *sql.Tx) error {
		in := probeInput{ServiceID: "s", Entry: "a", Kind: "traceroute"}
		if _, err := startTrace(tx, cur, in, token, time.Now()); err == nil {
			t.Fatal("grant reused")
		}
		cur.Plan.Listeners[0].WireGuard = "site"
		if _, err := resolveTrace(tx, cur, in); err == nil {
			t.Fatal("WG trace")
		}
		in.Kind = "ping"
		if _, err := makeRun(tx, cur, in, time.Now()); err == nil {
			t.Fatal("WG ping")
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
}
