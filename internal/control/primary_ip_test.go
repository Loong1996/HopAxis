package control

import (
	"crypto/x509"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPrimaryIPSelectionAndDNS(t *testing.T) {
	now := time.Now().UTC()
	const v4a, v4b, v6a, v6b = "192.0.2.1", "192.0.2.2", "2001:db8::1", "2001:db8::2"
	n := spec.Node{ID: "edge", Address: "edge.example.org", PrimaryIPv4: v4b, PrimaryIPv6: v6b}
	st := spec.NodeStatus{ID: n.ID, Online: true, Enrolled: true, Resources: &spec.Resources{SampledAt: now}}
	x := st.Resources
	set := func(ips ...string) {
		x.Addresses = append([]string{"10.1.0.7", "100.64.5.8", "fd00::1", "::1", "::ffff:192.0.2.1", "fe80::1", "0.0.0.0"}, ips...)
		x.Public = append(slices.Clone(ips), "10.1.0.7", "100.64.5.8", "fd00::1", "192.0.2.99")
	}
	check := func(want4, want6 string, fallback4, fallback6 bool) {
		t.Helper()
		got := primaryAddresses(n, st, now)
		if got.IPv4.Selected != want4 || got.IPv6.Selected != want6 || got.IPv4.Fallback != fallback4 || got.IPv6.Fallback != fallback6 {
			t.Fatalf("primary mismatch %+v", got)
		}
	}
	set(v4a, v6a, v4b, v6b, v4a)
	check(v4b, v6b, false, false)
	p := primaryAddresses(n, st, now)
	if !slices.Equal(p.IPv4.Candidates, []string{v4a, v4b, "10.1.0.7", "100.64.5.8"}) || !slices.Equal(p.IPv6.Candidates, []string{v6a, v6b, "fd00::1"}) {
		t.Fatal("duplicate or invalid candidates", p)
	}
	full := func() []string {
		var ips []string
		for _, ip := range dnsAddresses(n, st, now) {
			ips = append(ips, ip.String())
		}
		return ips
	}
	if !slices.Equal(full(), []string{v4b, v4a, v6b, v6a}) {
		t.Fatal(full())
	}
	set(v4a, v6b)
	check(v4a, v6b, true, false)
	set(v4a, v6a)
	check(v4a, v6a, true, true)
	set(v6a)
	check("", v6a, false, true)
	set(v6a, v4a, v4b, v6b)
	check(v4b, v6b, false, false)
	n.Address = "192.0.2.254"
	if full()[0] != n.Address {
		t.Fatal("manual IP lost priority")
	}
	only := dnsupdate.Rule{InterfacesOnly: true, Nodes: []string{n.ID}, Family: "A"}
	state := spec.State{Catalog: spec.Catalog{Nodes: []spec.Node{n}}, Nodes: []spec.NodeStatus{st}}
	if ip, err := chooseAddress(only, state); err != nil || ip.String() != v4b {
		t.Fatal(ip, err)
	}
	n.Address = "edge.example.org"
	n.PrimaryIPv4 = "10.3.0.2"
	check("10.1.0.7", v6b, true, false)
	if !slices.Equal(full(), []string{v6b, v6a}) {
		t.Fatal("private pin changed to public", full())
	}
	n.PrimaryIPv4 = "100.64.3.6"
	check("100.64.5.8", v6b, true, false)
	x.Addresses = []string{v4b, v6b}
	check("", v6b, false, false)
	n.PrimaryIPv4 = v4b
	for _, stamp := range []time.Time{now.Add(-3 * time.Minute), now.Add(time.Second), {}} {
		x.SampledAt = stamp
		check("", "", false, false)
		if len(full()) != 0 {
			t.Fatal("stale or future candidate", full())
		}
	}
	x.SampledAt = now
	for _, bad := range []spec.NodeStatus{
		{Online: false, Enrolled: true, Resources: x},
		{Online: true, Enrolled: false, Resources: x},
		{Online: true, Enrolled: true, Diverged: true, Resources: x},
		{Online: true, Enrolled: true, Error: "invalid", Resources: x},
	} {
		if got := primaryAddresses(n, bad, now); got.Reason == "" || got.IPv4.Selected != "" {
			t.Fatal(got)
		}
	}
	x.Addresses = nil
	x.Public = []string{v4a, v4b, v6a, v6b}
	check(v4b, v6b, false, false)
}

func TestPrimaryIPCatalogHistoryAndBindings(t *testing.T) {
	s, c := fixture(t)
	for _, bad := range []string{"edge.example.org", "127.0.0.1", "0.0.0.0", "10.0.0.1/8", "10.0.0.1:22", "2001:db8::1", "::ffff:192.0.2.1", "::1%eth0"} {
		c.Nodes[0].PrimaryIPv4 = bad
		if _, err := s.preview("admin", 1, c, nil); err == nil || !strings.Contains(err.Error(), "主地址") {
			t.Fatal("accepted", bad, err)
		}
	}
	c.Nodes[0].PrimaryIPv4 = ""
	for _, bad := range []string{"::", "127.0.0.1", "fe80::1", "::ffff:192.0.2.1", "2001:db8::1%en0", "ff02::1"} {
		c.Nodes[0].PrimaryIPv6 = bad
		if _, err := s.preview("admin", 1, c, nil); err == nil || !strings.Contains(err.Error(), "主地址") {
			t.Fatal("accepted", bad, err)
		}
	}
	c.Nodes[0].PrimaryIPv4, c.Nodes[0].PrimaryIPv6 = "192.0.2.4", "2001:db8::6"
	c.Nodes[0].Address, c.Nodes[0].EgressIP = "edge.example.org", "10.1.0.1"
	c.Nodes[1].Address = "ix.example.org"
	c.Nodes[1].ReachableFrom = map[string]string{"a": "10.3.0.2"}
	c.Nodes[1].NAT = []spec.PortMap{{Port: 20001, External: 30001}}
	c.Templates = []spec.Template{{ID: "t", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "gost", Allow: []string{"192.0.2.99"}, Protocol: "tcp"}}
	c.Services = []spec.Service{{ID: "web", TemplateID: "t", Port: 18080, Target: "127.0.0.1:8888"}}
	peers := map[string]*x509.Certificate{"a": join(t, s, "a"), "ix": join(t, s, "ix")}
	job := submit(t, s, c, 1)
	report := func(id string, public ...string) {
		t.Helper()
		a, err := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if err != nil {
			t.Fatal(err)
		}
		res := &spec.Resources{SampledAt: time.Now().UTC(), Public: public, AppliedGeneration: a.Generation, Primary: &spec.PrimaryAddresses{IPv4: spec.PrimaryAddress{Selected: "spoofed"}}}
		st := spec.NodeStatus{ID: id, Drivers: []string{"gost-relay"}, Revision: a.Revision, Resources: res}
		r, err := s.exchange(peers[id], spec.Report{Status: st, Applied: a.Generation, Operation: a.Operation})
		if err != nil || r.Probe != nil || r.Target != nil {
			t.Fatalf("unexpected command %+v, %v", r, err)
		}
	}
	for _, id := range job.Nodes {
		report(id, "192.0.2.3", "2001:db8::5")
	}
	before, err := s.state("", true)
	if err != nil || before.Revision != 2 {
		t.Fatal(err, before.Revision)
	}
	if got := before.Plan.Routes[0]; got.Endpoint != "edge.example.org:18080" || !slices.Equal(got.Via, []string{"10.3.0.2:30001"}) {
		t.Fatalf("endpoint or override changed %+v", got)
	}
	if x := before.Nodes[0].Resources.Primary; x == nil || !x.IPv4.Fallback || x.IPv4.Selected != "192.0.2.3" || !x.IPv6.Fallback {
		t.Fatal(x)
	}
	if st, err := s.state("", false); err != nil || st.Nodes[0].Resources != nil {
		t.Fatal("candidate inventory exposed", err)
	}
	report("a", "192.0.2.3", "192.0.2.4", "2001:db8::6")
	recovered, err := s.state("", true)
	if err != nil || !reflect.DeepEqual(before.Plan, recovered.Plan) || recovered.Revision != before.Revision {
		t.Fatal("heartbeat changed committed plan", err)
	}
	if x := recovered.Nodes[0].Resources.Primary; x.IPv4.Fallback || x.IPv6.Fallback || x.IPv4.Selected != "192.0.2.4" {
		t.Fatal(x)
	}
	c.Nodes[0].PrimaryIPv4 = "192.0.2.7"
	c.Nodes[1].PrimaryIPv6 = "2001:db8::17"
	if j := submit(t, s, c, 2); j.Status != "succeeded" || len(j.Nodes) != 0 {
		t.Fatalf("pin changed listeners %+v", j)
	}
	report("a", "192.0.2.8")
	revision := int64(2)
	p, err := s.preview("admin", 3, spec.Catalog{}, &revision)
	if err != nil {
		t.Fatal(err)
	}
	if j, err := s.apply("admin", p.ID); err != nil || len(j.Nodes) > 0 || j.Status != "succeeded" {
		t.Fatal(j, err)
	}
	rolled, err := s.state("", true)
	if err != nil || rolled.Revision != 4 || !reflect.DeepEqual(rolled.Catalog, before.Catalog) || !reflect.DeepEqual(rolled.Plan.Routes, before.Plan.Routes) || !rolled.Nodes[0].Resources.Primary.IPv4.Fallback {
		t.Fatal("history changed policy", err, rolled)
	}
}

func TestPrimaryIPDefaultNextHop(t *testing.T) {
	s, c := fixture(t)
	c.Nodes[1].PrimaryIPv4 = "192.0.2.2"
	c.Nodes[1].Address = c.Nodes[1].PrimaryIPv4
	c.Nodes[1].NAT = []spec.PortMap{{Port: 20001, External: 30001}}
	c.Templates = []spec.Template{{ID: "t", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "gost", Allow: []string{"192.0.2.99"}, Protocol: "tcp"}}
	c.Services = []spec.Service{{ID: "web", TemplateID: "t", Port: 18080, Target: "127.0.0.1:8888"}}
	p, err := s.preview("admin", 1, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := netip.MustParseAddrPort("192.0.2.2:30001")
	if !slices.Equal(p.Plan.Routes[0].Via, []string{want.String()}) {
		t.Fatal(p.Plan.Routes)
	}
}
