package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Real controller, temporary DB and TLS Webhook. No address lookup or probe
// dispatch. The published test addresses are solely JSON payloads.
func TestDNSSameMemberSwitchAndRetry(t *testing.T) {
	s, c := fixture(t)
	admin := testConsole(t, s).login(t)
	type post struct {
		Owner, Type         string
		Clear               bool
		Addresses, Expected []string
		RequireType         string   `json:"require_type"`
		Require             []string `json:"require_addresses"`
	}
	var failSet, failClear atomic.Bool
	hits := make(chan post, 32)
	h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p post
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-only" || json.NewDecoder(r.Body).Decode(&p) != nil {
			t.Error("unexpected Webhook")
			w.WriteHeader(400)
			return
		}
		hits <- p
		if p.Clear && failClear.Load() || !p.Clear && failSet.Load() {
			w.WriteHeader(409)
		}
	}))
	defer h.Close()
	prev := http.DefaultTransport
	http.DefaultTransport = h.Client().Transport
	defer func() { http.DefaultTransport = prev }()
	body, _ := json.Marshal(map[string]dnsupdate.Credential{"local": {Provider: "webhook", Secret: h.URL, Key: "test-only"}})
	path := filepath.Join(t.TempDir(), "webhook.json")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_DNS_FILE", path)
	peers := map[string]*x509.Certificate{"a": join(t, s, "a"), "ix": join(t, s, "ix")}
	v4 := []string{"192.0.2.4", "192.0.2.3"}
	v6 := []string{"2001:db8::6"}
	c.Nodes[0].PrimaryIPv4 = v4[0]
	c.Nodes[0].Address = "192.0.2.254"
	c.Nodes[1].Address = "2001:db8::100"
	c.Templates = []spec.Template{{ID: "dual", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1", "::1"}, Paths: []spec.Path{{Entry: "a"}, {Entry: "ix"}}}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "dual", Port: 20001, Target: "127.0.0.1:6543"}}
	job := submit(t, s, c, 1)
	beat := func(id string, failed bool) {
		t.Helper()
		a, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if e != nil {
			t.Fatal(e)
		}
		res := &spec.Resources{SampledAt: time.Now().UTC(), AppliedGeneration: a.Generation, Public: []string{v4[1], v4[0], v6[0]}}
		st := spec.NodeStatus{ID: id, Drivers: []string{"native"}, Revision: a.Revision, Resources: res}
		if failed {
			st.Error = "test failure"
		}
		out, e := s.exchange(peers[id], spec.Report{Status: st, Applied: a.Generation, Operation: a.Operation})
		if e != nil || out.Probe != nil || out.Target != nil {
			t.Fatalf("unexpected command %v %+v", e, out)
		}
	}
	for _, id := range job.Nodes {
		beat(id, false)
	}
	r := dnsupdate.Rule{Enabled: true, Profile: "local", Name: "edge", Zone: "example.org", Family: "A+AAAA", Nodes: []string{"a", "ix"}, ServiceID: "svc", Probe: "tcp", InterfacesOnly: true, SameMember: true, AllAddresses: true, MaxAnswers: 4}
	save := func() {
		t.Helper()
		body, _ := json.Marshal(r)
		raw, _ := admin.call(t, "POST /dns", string(body), 200)
		if json.Unmarshal(raw, &r) != nil || r.ID == "" {
			t.Fatal(string(raw))
		}
	}
	save()
	syncRule := func(want int) dnsState {
		t.Helper()
		if len(hits) > 0 {
			t.Fatalf("unexpected earlier request %+v", <-hits)
		}
		admin.call(t, "POST /dns/"+r.ID+"/sync", "{}", want)
		out, err := read[dnsState](s.db, "SELECT body FROM ddns WHERE id=?", r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	expect := func(family string, ips, expected, require []string) {
		t.Helper()
		if len(hits) == 0 {
			t.Fatal("missing write for", family)
		}
		p := <-hits
		if p.Owner != "hopaxis:"+r.ID || p.Type != family || p.Addresses == nil || !slices.Equal(p.Addresses, ips) || p.Clear != (len(expected) > 0) || !slices.Equal(p.Expected, expected) || !slices.Equal(p.Require, require) {
			t.Fatalf("wrong record set %+v", p)
		}
		if p.Clear && (p.RequireType == family || p.RequireType == "") {
			t.Fatal("missing replacement constraint", p)
		}
	}
	syncRule(502)
	cur, e := current(s.db)
	if e != nil {
		t.Fatal(e)
	}
	for id := range peers {
		err := s.db.Update(func(tx *sql.Tx) error {
			run, err := makeRun(tx, cur, probeInput{ServiceID: "svc", Entry: id, Kind: "tcp"}, time.Now().UTC().Add(-time.Minute))
			if err != nil {
				return err
			}
			step := &run.Summary.Steps[0].Result
			step.Status, step.Attempts, step.Received = "done", 3, 3
			run.settle("")
			return run.saveLatency(tx)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	x := syncRule(200)
	expect("A", v4, nil, nil)
	if x.ActiveMember != "a" || x.Address != v4[0] || len(x.Results["AAAA"].Published) != 0 {
		t.Fatal(x)
	}
	beat("a", true)
	x = syncRule(200)
	expect("AAAA", v6, nil, nil)
	if x.ActiveMember != "ix" || x.Address != v6[0] || len(x.Results["A"].Published) != 2 || x.Results["A"].Note == "" {
		t.Fatal("default policy deleted or lost retained record", x)
	}
	r.ClearMissing = true
	save()
	failSet.Store(true)
	syncRule(502)
	expect("AAAA", v6, nil, nil)
	failSet.Store(false)
	failClear.Store(true)
	x = syncRule(502)
	expect("AAAA", v6, nil, nil)
	expect("A", nil, v4, v6)
	if len(x.Results["A"].Published) != 2 || x.Results["A"].Error == "" {
		t.Fatal("failed deletion lost retry state", x)
	}
	failClear.Store(false)
	x = syncRule(200)
	expect("AAAA", v6, nil, nil)
	expect("A", nil, v4, v6)
	if len(x.Results["A"].Published) != 0 || x.Results["A"].Note == "" {
		t.Fatal("clear not recorded", x)
	}
	beat("ix", true)
	syncRule(502)
	beat("a", false)
	x = syncRule(200)
	expect("A", v4, nil, nil)
	expect("AAAA", nil, v6, v4)
	if len(hits) != 0 || x.ActiveMember != "a" || len(x.Results["AAAA"].Published) != 0 {
		t.Fatalf("unexpected switch %+v", x)
	}
}
