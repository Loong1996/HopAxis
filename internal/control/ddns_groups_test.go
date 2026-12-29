package control

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestDNSPriorityWindowsAndRecovery(t *testing.T) {
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	sources := []dnsSource{{node: "a", ips: []netip.Addr{a}}, {node: "b", ips: []netip.Addr{b}}, {node: "dup", ips: []netip.Addr{b}}}
	var f dnsFamily
	r := dnsupdate.Rule{FailSeconds: 90, RecoverSeconds: 60}
	var checked time.Time
	start := time.Now().UTC()
	eval := func(second int, want ...string) {
		t.Helper()
		now := start.Add(time.Duration(second) * time.Second)
		got := f.selectAnswers(sources, "A", r, checked, now)
		var names []string
		for _, v := range got {
			names = append(names, v.Node)
		}
		if !slices.Equal(names, want) {
			t.Fatalf("at %d got %v want %v, %+v", second, names, want, f)
		}
		if len(got) > 0 {
			f.Published = got
		}
		checked = now
		// Rehydrate the exact representation used by the next sync.
		body, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		f = dnsFamily{}
		if err := json.Unmarshal(body, &f); err != nil {
			t.Fatal(err)
		}
	}
	eval(0)
	eval(59)
	eval(60, "a")
	sources[0].reason = "offline"
	eval(90, "a")
	eval(179, "a")
	eval(180, "b")
	sources[0].reason = ""
	eval(190, "b")
	eval(249, "b")
	r.NoFailback = true
	eval(250, "b")
	r.NoFailback = false
	eval(251, "a")
	r.MaxAnswers = 3
	eval(252, "a", "b")
	sources[0].reason, sources[0].hard = "quota", true
	eval(253, "b")
	sources[0].reason, sources[0].hard = "", false
	eval(254, "b")
	eval(500)
	eval(560, "a", "b")
	sources[0].signature = "different-route"
	eval(561, "b")
	sources[0].reason = "failed"
	eval(562, "b")
	sources = sources[1:]
	eval(563, "b")
}

func TestDNSLimitsAndBinding(t *testing.T) {
	exits := spec.Route{Exits: []spec.ExitBranch{{NodeID: "one"}, {NodeID: "two"}}}
	blocked := map[string]bool{"one": true}
	if dnsExitsExhausted(exits, blocked) {
		t.Fatal("available exit ignored")
	}
	blocked["two"] = true
	if !dnsExitsExhausted(exits, blocked) {
		t.Fatal("all dynamic exits excluded")
	}
	exits.Exits = exits.Exits[:1]
	if dnsExitsExhausted(exits, blocked) {
		t.Fatal("fixed exit excluded")
	}
	now := time.Now()
	s := spec.Service{ID: "svc", Limits: &spec.ServiceLimits{QuotaBytes: 10}}
	st := spec.NodeStatus{}
	if !dnsPaused(s, st, now) {
		t.Fatal("missing quota report")
	}
	st.Limits = &spec.LimitReport{Entries: []spec.LimitUsage{{ServiceID: "other", Paused: "expired"}, {ServiceID: "svc", UsedBytes: 9}}}
	if dnsPaused(s, st, now) {
		t.Fatal("other service blocked this one")
	}
	st.Limits.Entries[1].UsedBytes = 10
	if !dnsPaused(s, st, now) {
		t.Fatal("exhausted quota")
	}
	s.Limits = &spec.ServiceLimits{ExpiresAt: now.Add(-time.Minute).Format(time.RFC3339)}
	if !dnsPaused(s, st, now) {
		t.Fatal("expired")
	}
	st.Resources = &spec.Resources{Public: []string{"192.0.2.1"}, SampledAt: now.Add(-4 * time.Minute)}
	if len(dnsAddresses(spec.Node{}, st, now)) > 0 {
		t.Fatal("expired address")
	}
	d := dnsSource{ips: []netip.Addr{netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("2001:db8::1")}, bind: netip.MustParseAddr("192.0.2.1")}
	for _, family := range []string{"A", "AAAA"} {
		if d.observe(family, dnsupdate.Rule{}, dnsMember{}, nil, now).Healthy {
			t.Fatal("unbound address published")
		}
	}
}

func TestDNSGroupsEndToEnd(t *testing.T) {
	s, c := fixture(t)
	admin := testConsole(t, s).login(t)
	type post struct {
		Owner, Type string
		Addresses   []string
	}
	hits := make(chan post, 20)
	h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var p post
		if json.NewDecoder(req.Body).Decode(&p) != nil || len(p.Addresses) == 0 {
			t.Error("missing address set")
		}
		hits <- p
	}))
	defer h.Close()
	prev := http.DefaultTransport
	http.DefaultTransport = h.Client().Transport
	defer func() { http.DefaultTransport = prev }()
	file := filepath.Join(t.TempDir(), "profiles.json")
	profiles := map[string]dnsupdate.Credential{"test": {Provider: "webhook", Secret: h.URL, Key: "test-private-token"}, "legacy": {Provider: "alidns", Secret: "dummy"}}
	body, _ := json.Marshal(profiles)
	if e := os.WriteFile(file, body, 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOPAXIS_DNS_FILE", file)

	c.Nodes[0].Address, c.Nodes[1].Address = "192.0.2.1", "192.0.2.2"
	c.Nodes = append(c.Nodes, spec.Node{ID: "v6", Address: "2001:db8::1"})
	c.EntryGroups = []spec.EntryGroup{{ID: "edge", Name: "边缘", Nodes: []string{"ix", "a", "v6"}}}
	submit(t, s, c, 1)
	peers := map[string]*x509.Certificate{}
	for _, id := range c.EntryGroups[0].Nodes {
		peers[id] = join(t, s, id)
	}
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1", "::1"}, EntryGroup: "edge", GroupPath: &spec.Path{}}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "t", Target: "127.0.0.1:31415", Port: 20001}}
	job := submit(t, s, c, 2)
	beat := func(id string, skipGeneration bool, paused string) {
		t.Helper()
		a, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if e != nil {
			t.Fatal(e)
		}
		st := spec.NodeStatus{ID: id, Drivers: []string{"native"}, Revision: a.Revision, Resources: &spec.Resources{AppliedGeneration: a.Generation, SampledAt: time.Now().UTC()}}
		if skipGeneration {
			st.Resources.AppliedGeneration = 0
		}
		if paused != "" {
			st.Limits = &spec.LimitReport{Entries: []spec.LimitUsage{{ServiceID: "svc", Paused: paused}}}
		}
		reply, e := s.exchange(peers[id], spec.Report{Status: st, Operation: a.Operation, Applied: a.Generation})
		if e != nil || reply.Probe != nil {
			t.Fatalf("unexpected probe or heartbeat error %+v %v", reply.Probe, e)
		}
	}
	for _, id := range job.Nodes {
		beat(id, false, "")
	}
	cur, e := current(s.db)
	if e != nil || cur.Revision != 3 {
		t.Fatal(e, cur.Revision, job)
	}

	r := dnsupdate.Rule{Enabled: true, Profile: "test", Name: "api", Zone: "example.org", Family: "A+AAAA", EntryGroup: "edge", ServiceID: "svc", Probe: "tcp", MaxAnswers: 2}
	save := func(rule dnsupdate.Rule, want int) dnsupdate.Rule {
		t.Helper()
		body, _ := json.Marshal(rule)
		out, _ := admin.call(t, "POST /dns", string(body), want)
		var got dnsupdate.Rule
		if want == 200 && (json.Unmarshal(out, &got) != nil || got.ID == "") {
			t.Fatal(string(out))
		}
		return got
	}
	for _, change := range []func(*dnsupdate.Rule){
		func(x *dnsupdate.Rule) { x.Profile = "legacy" },
		func(x *dnsupdate.Rule) { x.EntryGroup = "unknown" },
		func(x *dnsupdate.Rule) { x.ServiceID = "other" },
		func(x *dnsupdate.Rule) { x.Nodes = []string{"ix"} },
	} {
		bad := r
		change(&bad)
		save(bad, 422)
	}
	r = save(r, 200)
	// Same FQDN via a delegated child zone must still conflict.
	save(dnsupdate.Rule{Profile: "test", Name: "@", Zone: "api.example.org", Family: "AAAA", Nodes: []string{"a"}}, 409)
	without := c
	without.EntryGroups = nil
	if e := guardDNSRemoval(s.db, c, without); e == nil {
		t.Fatal("entry group removal allowed")
	}
	without = c
	without.Services = nil
	if e := guardDNSRemoval(s.db, c, without); e == nil {
		t.Fatal("service removal allowed")
	}
	syncRule := func(want int) { t.Helper(); admin.call(t, "POST /dns/"+r.ID+"/sync", "{}", want) }
	state := func() dnsState {
		t.Helper()
		raw, _ := admin.call(t, "GET /dns", "", 200)
		var x struct{ Rules []dnsState }
		if json.Unmarshal(raw, &x) != nil || len(x.Rules) != 1 || strings.Contains(string(raw), "test-private-token") || strings.Contains(string(raw), h.URL) {
			t.Fatal("unexpected DNS state")
		}
		return x.Rules[0]
	}
	expect := func(family string, ips ...string) {
		t.Helper()
		select {
		case p := <-hits:
			if p.Owner != "hopaxis:"+r.ID || p.Type != family || !slices.Equal(p.Addresses, ips) {
				t.Fatalf("got %+v want %s %v", p, family, ips)
			}
		default:
			t.Fatal("no webhook", family)
		}
	}
	syncRule(502)
	if len(hits) != 0 || !strings.Contains(state().Results["A"].Members[0].Reason, "探测") {
		t.Fatal("online alone authorized an update")
	}
	// Feed only simulated results into the existing path-specific history.
	sample := func(id string, ago time.Duration, ok bool, signature string) {
		t.Helper()
		err := s.db.Update(func(tx *sql.Tx) error {
			run, e := makeRun(tx, cur, probeInput{ServiceID: "svc", Entry: id, Kind: "tcp"}, time.Now().UTC().Add(-ago))
			if e != nil {
				return e
			}
			if signature != "" {
				run.Fingerprint = signature
			}
			result := &run.Summary.Steps[0].Result
			result.Status, result.Attempts = "failed", 3
			if ok {
				result.Status, result.Received = "done", 3
			}
			run.settle("")
			return run.saveLatency(tx)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sample("ix", 12*time.Minute, true, "")
	sample("a", 4*time.Minute, true, "other-path")
	sample("v6", 3*time.Minute, false, "")
	syncRule(502)
	if len(hits) != 0 {
		t.Fatal("stale, foreign or failed sample used")
	}
	for id := range peers {
		sample(id, 2*time.Minute, true, "")
	}
	syncRule(200)
	expect("A", "192.0.2.2", "192.0.2.1")
	expect("AAAA", "2001:db8::1")
	if e := s.syncDNS(context.Background(), r.ID, profiles); e != nil || len(hits) > 0 {
		t.Fatal("unnecessary repeat", e)
	}
	beat("v6", true, "")
	beat("a", false, "quota")
	syncRule(502)
	expect("A", "192.0.2.2")
	if x := state(); len(hits) > 0 || x.Results["AAAA"].Published[0].Address.String() != "2001:db8::1" || x.Results["AAAA"].Error == "" || x.Results["A"].Error != "" {
		t.Fatalf("partial failure lost state %+v", x)
	}
	beat("v6", false, "")
	beat("a", false, "")
	admin.call(t, "POST /dispatch-quota", `{"node":"ix","quota_bytes":1,"cycle":"daily","threshold":100,"direction":"both","reset_day":1,"enabled":true}`, 200)
	if e := s.db.Update(func(tx *sql.Tx) error {
		return saveBatch(tx, "ix", spec.Batch{ID: "quota-batch", Usage: []spec.Usage{{NodeID: "ix", Day: time.Now().UTC().Format(time.DateOnly), Role: "host", ListenerID: "eth0", RX: 1}}})
	}); e != nil {
		t.Fatal(e)
	}
	syncRule(200)
	expect("A", "192.0.2.1")
	expect("AAAA", "2001:db8::1")
	sample("a", time.Minute, false, "")
	sample("v6", time.Minute, false, "")
	syncRule(502)
	if len(hits) > 0 || state().Results["A"].Published[0].Node != "a" {
		t.Fatal("empty set changed DNS")
	}
	admin.call(t, "DELETE /dns/"+r.ID, "", 200)
	if len(hits) > 0 {
		t.Fatal("delete touched provider")
	}
}
