package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSpeedConfigAndProgress(t *testing.T) {
	s, c := fixture(t)
	a, b := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "route", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "native", Protocol: "both", Allow: []string{"127.0.0.1"}}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "route", Port: 10003, Target: "127.0.0.1:7001"}}
	submit(t, s, c, 1)
	tick := func(id string, port int, legacy bool, result *spec.ProbeResult) *spec.ProbeCommand {
		t.Helper()
		assignment, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if e != nil {
			t.Fatal(e)
		}
		peer := a
		if id == "ix" {
			peer = b
		}
		st := spec.NodeStatus{ID: id, Revision: assignment.Revision, Drivers: []string{"native"}, Resources: &spec.Resources{Speed: !legacy, Chain: true, AppliedGeneration: assignment.Generation, ProbePort: port}}
		reply, e := s.exchange(peer, spec.Report{Status: st, Applied: assignment.Generation, Operation: assignment.Operation, Probe: result})
		if e != nil {
			t.Fatal(e)
		}
		if !slices.Contains(reply.Features, spec.SpeedFeature) {
			t.Fatal("speed not negotiated")
		}
		return reply.Probe
	}
	tick("ix", 30001, true, nil)
	tick("a", 0, false, nil)
	const input = `{"service_id":"svc","entry":"a","kind":"udp-chain-rate","revision":2,"load":{"mbps":4.8,"seconds":2}}`
	start := func(body string) error {
		_, err := s.observeStart(httptest.NewRequest("POST", "/", strings.NewReader(body)))
		return err
	}
	if start(input) == nil {
		t.Fatal("legacy node received a custom load")
	}
	tick("ix", 20001, false, nil)
	if start(input) == nil {
		t.Fatal("accepted occupied business port")
	}
	tick("ix", 30001, false, nil)
	for _, bad := range []string{
		strings.Replace(input, `"revision":2`, `"revision":1`, 1),
		strings.Replace(input, `"revision":2,`, "", 1),
		strings.Replace(input, `"load":`, `"exit":"ix","load":`, 1),
		strings.Replace(input, `"load":`, `"relay_path":1,"load":`, 1),
		strings.Replace(input, `"load":`, `"peer":"127.0.0.1","load":`, 1),
		strings.Replace(input, "udp-chain-rate", "tcp", 1),
		strings.Replace(input, "4.8", "50.1", 1),
	} {
		if start(bad) == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if err := start(input); err != nil {
		t.Fatal(err)
	}
	if tick("a", 0, false, nil) != nil {
		t.Fatal("sender before readiness")
	}
	receiver := tick("ix", 30001, false, nil)
	if receiver == nil || receiver.Speed == nil || receiver.Speed.Profile.Mbps != 4.8 || !receiver.Receive {
		t.Fatal(receiver)
	}
	tick("ix", 30001, false, &spec.ProbeResult{ID: receiver.ID, Status: "ready"})
	sender := tick("a", 0, false, nil)
	if sender == nil || sender.Speed.NextListener != receiver.ListenerID || sender.Secret != receiver.Secret {
		t.Fatal(sender)
	}
	get := func(id string, staff bool) probeSummary {
		t.Helper()
		req := httptest.NewRequest("GET", "/?live="+id, nil)
		if staff {
			req = withPrincipal(req, principal{staff: &staffProfile{}})
		}
		out, err := s.observeTests(req)
		if err != nil {
			t.Fatal(err)
		}
		rows := out.([]probeSummary)
		raw, _ := json.Marshal(rows)
		if len(rows) != 1 || strings.Contains(string(raw), receiver.Secret) || strings.Contains(string(raw), receiver.Speed.Operation) {
			t.Fatalf("unsafe snapshot %s", raw)
		}
		return rows[0]
	}
	pending := get("", false)
	if pending.Speed == nil || pending.Speed.Bytes != 1200000 || len(pending.Speed.Path) != 1 || pending.Speed.Path[0].ProbePort != 30001 || !pending.Speed.Live {
		t.Fatal(pending)
	}
	if len(get(pending.ID, true).Speed.Path) != 0 {
		t.Fatal("staff saw internal path")
	}
	v := &spec.Throughput{Bytes: 150000, Seconds: .25, Mbps: 4.8, Samples: []spec.SpeedSample{{Bytes: 150000, ElapsedUS: 250000}}}
	if tick("ix", 30001, false, &spec.ProbeResult{ID: receiver.ID, Status: "running", Upload: v}) == nil {
		t.Fatal("progress cancelled receiver")
	}
	if tick("a", 0, false, nil) == nil {
		t.Fatal("live receiver blocked sender")
	}
	running := get(pending.ID, false)
	if running.Finished || running.Steps[0].Result.Upload.Samples[0].Bytes != 150000 {
		t.Fatal(running)
	}
	if tick("ix", 30002, false, nil) != nil {
		t.Fatal("receiver port changed")
	}
	finished := get(pending.ID, false)
	if !finished.Finished || finished.Steps[0].Result.Status != "failed" || finished.Steps[0].Result.Upload.Bytes != 150000 || finished.Steps[1].Result.Status != "failed" {
		t.Fatal(finished)
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		in := probeInput{Kind: "tcp-rate", Entry: "a", ServiceID: "svc"}
		cur.Catalog.Nodes[1].NAT = []spec.PortMap{{Port: 25000, External: 30002}}
		if _, err := makeRun(tx, cur, in, time.Now()); err == nil {
			t.Fatal("NAT collision")
		}
		cur.Catalog.Nodes[1].NAT = nil
		cur.Catalog.Nodes[0].EgressIP = "127.0.0.2"
		if _, err := makeRun(tx, cur, in, time.Now()); err == nil {
			t.Fatal("non-authorized upstream IP")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSpeedRejectForgedSamples(t *testing.T) {
	c := spec.ProbeCommand{Speed: &spec.SpeedBinding{}, Kind: "udp-rate", Receive: true}
	v := spec.Throughput{Bytes: 600000, Seconds: .5, Mbps: 9.6, Samples: []spec.SpeedSample{{ElapsedUS: 250000, Bytes: 300000}, {ElapsedUS: 500000, Bytes: 600000}}}
	prev := spec.ProbeResult{Status: "running", Upload: &v}
	valid := func(result *spec.Throughput) bool {
		return validSpeedResult(c, prev, spec.ProbeResult{Status: "running", Upload: result})
	}
	if !valid(&v) {
		t.Fatal("valid retransmission refused")
	}
	for _, change := range []func(*spec.Throughput){
		func(x *spec.Throughput) { x.Mbps = 11 },
		func(x *spec.Throughput) { x.Samples[0].Bytes = 310000 },
		func(x *spec.Throughput) { x.Samples = x.Samples[:1] },
		func(x *spec.Throughput) { x.Samples = make([]spec.SpeedSample, spec.MaxSpeedSamples+1) },
		func(x *spec.Throughput) {
			x.Samples = append(x.Samples, spec.SpeedSample{ElapsedUS: 100, Bytes: 601200})
		},
		func(x *spec.Throughput) { x.Bytes = 1201200 },
		func(x *spec.Throughput) { x.Loss = 101 },
	} {
		test := v
		test.Samples = slices.Clone(v.Samples)
		change(&test)
		if valid(&test) {
			t.Fatal("forged samples accepted", test)
		}
	}
	if validSpeedResult(c, prev, spec.ProbeResult{Status: "running", Download: &v}) || validSpeedResult(c, prev, spec.ProbeResult{Status: "done", Upload: &v}) {
		t.Fatal("wrong direction or fabricated UDP loss")
	}
	c.Speed = nil
	if valid(&v) {
		t.Fatal("legacy progress")
	}
}

func TestSpeedDirectExitBinding(t *testing.T) {
	primary := spec.Tunnel{RelayID: "x", Endpoint: "127.0.0.1:21001"}
	alternate := spec.Tunnel{RelayID: "y", Endpoint: "127.0.0.1:21002"}
	ids := map[string]spec.Listener{
		"a": {ID: "a", NodeID: "entry", Role: "entry", ServiceID: "s", Strategy: "failover", Tunnel: &primary, Alternatives: []spec.Tunnel{alternate}},
		"x": {ID: "x", NodeID: "one", Role: "transit", Port: 21001},
		"y": {ID: "y", NodeID: "two", Role: "transit", Port: 22002},
	}
	r := spec.Route{Entry: "entry", ServiceID: "s", ListenerIDs: []string{"a", "x"}, Via: []string{primary.Endpoint}, Exits: []spec.ExitBranch{
		{NodeID: "one", ListenerID: "x", Endpoint: primary.Endpoint},
		{NodeID: "two", ListenerID: "y", Endpoint: alternate.Endpoint},
	}}
	selected, e := selectedSpeedRoute(r, speedInput{Exit: "two"}, ids)
	if e != nil || selected.ListenerIDs[1] != "y" || selected.Via[0] != alternate.Endpoint || r.ListenerIDs[1] != "x" || r.Via[0] != primary.Endpoint {
		t.Fatal("alternate exit selection changed original plan", selected, e)
	}
	n := spec.Node{ID: "two", Address: "127.0.0.2", ReachableFrom: map[string]string{"entry": "127.0.0.1"}, NAT: []spec.PortMap{{Port: 22002, External: 21002}}}
	if e := speedPort(snapshot{}, n, r.Entry, ids["y"], alternate.Endpoint, 31002); e != nil {
		t.Fatal(e)
	}
	for _, port := range []int{1023, 21002, 22002, 65536} {
		if speedPort(snapshot{}, n, r.Entry, ids["y"], alternate.Endpoint, port) == nil {
			t.Fatal("reserved probe port", port)
		}
	}
	if speedPort(snapshot{}, n, "other", ids["y"], alternate.Endpoint, 31002) == nil {
		t.Fatal("source-specific dial alias not enforced")
	}
	r.Exits[1].Endpoint = "127.0.0.1:21003"
	if _, e = selectedSpeedRoute(r, speedInput{Exit: "two"}, ids); e == nil {
		t.Fatal("accepted alternate not present in listener")
	}
}
