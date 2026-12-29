package planner

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func south() spec.Catalog {
	return spec.Catalog{
		Nodes: []spec.Node{
			{ID: "A", Address: "a.example.net", EgressIP: "192.0.2.10", Pool: "10000-10020"},
			{ID: "B", Address: "192.0.2.11", Pool: "10001-10030"},
			{ID: "C", Address: "192.0.2.12", Pool: "10000-10003,10010-10020"},
			{ID: "x", Address: "10.21.0.8", Pool: "23011,23001,23007", Excluded: []int{23001}},
			{ID: "y", Address: "10.22.0.8", Pool: "35001-35003"},
		},
		Templates: []spec.Template{{ID: "south", Driver: "realm", Protocol: "both",
			Allow: []string{"203.0.113.2", "203.0.113.2/32"},
			Paths: []spec.Path{{Entry: "A", Hops: []string{"x"}}, {Entry: "B", Hops: []string{"x"}}, {Entry: "C", Hops: []string{"y"}}},
		}},
		Services: []spec.Service{{ID: "hk", TemplateID: "south", Port: 10001, Target: "HK.example.org:443", Owner: "tenant"}},
	}
}

func direct() spec.Catalog {
	c := south()
	c.Nodes = c.Nodes[:1]
	c.Templates[0].Driver = "native"
	c.Templates[0].Paths = []spec.Path{{Entry: "A"}}
	return c
}
func vendor() spec.Catalog {
	c := south()
	c.Mappings = []spec.Mapping{{ID: "vendor", Endpoint: "ix.example.net:35001", Target: "hk.example.org:443", Confirmed: true, Protocol: "both", Sources: []string{"C"}}}
	c.Templates[0].Paths[2] = spec.Path{Entry: "C", Mapping: "vendor"}
	return c
}

func must(t testing.TB, c spec.Catalog, old ...spec.Plan) spec.Plan {
	t.Helper()
	var prior spec.Plan
	if len(old) > 0 {
		prior = old[0]
	}
	p, err := Build(c, prior)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func reject(t *testing.T, c spec.Catalog, why string, old ...spec.Plan) {
	t.Helper()
	var prior spec.Plan
	if len(old) > 0 {
		prior = old[0]
	}
	p, err := Build(c, prior)
	if err == nil || !strings.Contains(err.Error(), why) || !reflect.DeepEqual(p, spec.Plan{}) {
		t.Fatalf("expected empty plan and error containing %q; got %v, %+v", why, err, p)
	}
}
func get(t *testing.T, p spec.Plan, node string, port int) spec.Listener {
	t.Helper()
	for _, l := range p.Listeners {
		if l.NodeID == node && l.Port == port {
			return l
		}
	}
	t.Fatalf("missing %s:%d in %+v", node, port, p)
	return spec.Listener{}
}
func requireOrder(t *testing.T, p spec.Plan, first, second string) {
	t.Helper()
	i, j := slices.Index(p.Order, first), slices.Index(p.Order, second)
	if i < 0 || j < 0 || i >= j {
		t.Fatalf("expected %s before %s, got %v", first, second, p.Order)
	}
}

func TestManagedSharedAndReleased(t *testing.T) {
	c := south()
	p := must(t, c)
	if len(p.Routes) != 3 || len(p.Listeners) != 5 {
		t.Fatal(p)
	}
	if !strings.Contains(strings.Join(p.Changes, " "), "复用") {
		t.Fatal(p.Changes)
	}
	for _, id := range []string{"A", "B"} {
		l := get(t, p, id, 10001)
		if l.Target != "10.21.0.8:23007" || !slices.Equal(l.Allow, []string{"203.0.113.2/32"}) {
			t.Fatal(l)
		}
		requireOrder(t, p, "x", id)
	}
	x := get(t, p, "x", 23007)
	if x.Role != "transit" || x.ServiceID != "" || x.Target != "hk.example.org:443" ||
		!slices.Equal(x.Allow, []string{"192.0.2.10/32", "192.0.2.11/32"}) {
		t.Fatal(x)
	}
	if get(t, p, "C", 10001).Target != "10.22.0.8:35001" {
		t.Fatal(p)
	}
	requireOrder(t, p, "y", "C")
	c.Templates[0].Paths = c.Templates[0].Paths[1:]
	q := must(t, c, p)
	if len(q.Listeners) != 4 || slices.Contains(q.Order, "B") || slices.Contains(q.Order, "C") {
		t.Fatal(q)
	}
	if got := get(t, q, "x", 23007); got.ID != x.ID || !slices.Equal(got.Allow, []string{"192.0.2.11/32"}) {
		t.Fatal(got)
	}
	c.Templates[0].Paths = c.Templates[0].Paths[1:]
	next := must(t, c, q)
	requireOrder(t, next, "B", "x")
	if len(next.Listeners) != 2 || len(next.Routes) != 1 {
		t.Fatal(next)
	}
	c.Services[0].Disabled = true
	off := must(t, c, next)
	requireOrder(t, off, "C", "y")
	if len(off.Listeners) != 0 || len(off.Routes) != 0 {
		t.Fatal(off)
	}
}

func TestAutoRetainsOlderBindingsWithoutDrift(t *testing.T) {
	c := south()
	c.Nodes[2].Excluded = []int{10001}
	c.Services[0].Port = 0
	initial := must(t, c)
	for _, r := range initial.Routes {
		if r.Port != 10002 {
			t.Fatalf("bad intersection: %+v", r)
		}
	}
	c.Nodes[2].Excluded = nil
	c.Services = append(c.Services, spec.Service{ID: "aa", TemplateID: "south", Target: "jp.example.org:443", Owner: "tenant"})
	p := must(t, c, initial)
	for _, entry := range []string{"A", "B", "C"} {
		if get(t, p, entry, 10002).ServiceID != "hk" || get(t, p, entry, 10001).ServiceID != "aa" {
			t.Fatal(p)
		}
	}
	if get(t, p, "x", 23007).Target != "hk.example.org:443" || get(t, p, "x", 23011).Target != "jp.example.org:443" {
		t.Fatal(p)
	}
	c.Services = append(c.Services, spec.Service{ID: "sg", TemplateID: "south", Target: "sg.example.org:443"})
	reject(t, c, "节点 x 无可用", p)
	c.Services = c.Services[1:2]
	q := must(t, c, p)
	if get(t, q, "x", 23011).Target != "jp.example.org:443" {
		t.Fatal(q)
	}
	c.Services[0].Port = 10002
	c.Services = append(c.Services, south().Services[0])
	c.Services[1].Port = 0
	reject(t, c, "占用", initial)
}

func TestSameTargetAndScopeOnly(t *testing.T) {
	c := south()
	second := c.Services[0]
	second.ID = "hk2"
	second.Target = "hk.example.org.:443"
	second.Port = 10002
	c.Services = append(c.Services, second)
	p := must(t, c)
	if len(p.Listeners) != 8 {
		t.Fatalf("same target created duplicate transits: %+v", p)
	}
	c.Services[1].Owner = "other"
	q := must(t, c, p)
	if len(q.Listeners) != 10 {
		t.Fatalf("tenant leak: %+v", q)
	}
	c.Services[1].Owner = "tenant"
	alt := c.Templates[0]
	alt.ID = "other"
	alt.Allow = []string{"198.51.100.0/24"}
	c.Templates = append(c.Templates, alt)
	c.Services[1].TemplateID = "other"
	if len(must(t, c).Listeners) != 10 {
		t.Fatal("ACL boundaries merged")
	}
	c.Templates[1].Allow = c.Templates[0].Allow
	c.Templates[1].TransitMeter = true
	if len(must(t, c).Listeners) != 10 {
		t.Fatal("meter boundaries merged")
	}
}

func TestGOSTOneExitPerOwnerProtocolAndIX(t *testing.T) {
	c := south()
	c.Templates[0].Driver = "gost"
	c.Templates[0].Protocol = "udp"
	c.Services = append(c.Services, spec.Service{ID: "jp", TemplateID: "south", Port: 10002, Target: "jp.example.net:53", Owner: "tenant"})
	p := must(t, c)
	exit := get(t, p, "x", 23007)
	entry := get(t, p, "A", 10001)
	if exit.Tunnel == nil || exit.Target != "" || exit.Protocol != "tcp" || exit.Tunnel.Protocol != "udp" || exit.Tunnel.Endpoint != "" || exit.Tunnel.RelayID != exit.ID ||
		!slices.Equal(exit.Tunnel.Targets, []string{"hk.example.org:443", "jp.example.net:53"}) ||
		entry.Protocol != "udp" || entry.Tunnel == nil || entry.Tunnel.RelayID != exit.ID || entry.Target != "hk.example.org:443" || entry.Tunnel.Endpoint != "10.21.0.8:23007" || entry.Tunnel.Protocol != "udp" || len(p.Listeners) != 8 {
		t.Fatalf("%+v, %+v: %+v", exit, entry, p)
	}
	for _, l := range p.Listeners {
		l.Tunnel.Username = "private-username"
		l.Tunnel.Password = "secret-password"
	}
	q := must(t, c, p)
	raw, _ := json.Marshal(q)
	if len(q.Changes) != 0 || len(q.Order) != 0 || strings.Contains(string(raw), "secret-password") {
		t.Fatal(q)
	}
	c.Services[1].Owner = "other"
	split := must(t, c, p)
	if len(split.Listeners) != 10 || !slices.Equal(get(t, split, "x", 23007).Tunnel.Targets, []string{"hk.example.org:443"}) {
		t.Fatal(split)
	}
	c.Services = c.Services[1:]
	last := must(t, c, split)
	if len(last.Listeners) != 5 || get(t, last, "x", 23011).Tunnel.Targets[0] != "jp.example.net:53" {
		t.Fatal(last)
	}
}

func TestNATAndMultipleTransits(t *testing.T) {
	c := south()
	c.Templates[0].Paths = []spec.Path{{Entry: "A", Hops: []string{"x", "y"}}, {Entry: "B", Hops: []string{"y"}}}
	c.Nodes[0].NAT = []spec.PortMap{{Port: 10001, External: 40001}}
	c.Nodes[3].NAT = []spec.PortMap{{Port: 23007, External: 33007}}
	p := must(t, c)
	r := p.Routes[0]
	if r.Endpoint != "a.example.net:40001" || r.Port != 10001 ||
		!slices.Equal(r.Via, []string{"10.21.0.8:33007", "10.22.0.8:35001"}) || len(r.ListenerIDs) != 3 {
		t.Fatal(r)
	}
	if l := get(t, p, "x", 23007); l.Target != "10.22.0.8:35001" {
		t.Fatal(l)
	}
	if l := get(t, p, "y", 35001); !slices.Equal(l.Allow, []string{"10.21.0.8/32", "192.0.2.11/32"}) {
		t.Fatal(l)
	}
	requireOrder(t, p, "y", "x")
	requireOrder(t, p, "x", "A")
	requireOrder(t, p, "y", "B")
	c.Nodes[0].NAT[0].External = 40002
	q := must(t, c, p)
	if len(q.Changes) != 1 || len(q.Order) != 0 || !strings.Contains(q.Changes[0], "40002") {
		t.Fatal(q)
	}
	c.Services = nil
	gone := must(t, c, p)
	requireOrder(t, gone, "A", "x")
	requireOrder(t, gone, "x", "y")
	requireOrder(t, gone, "B", "y")
}

func TestVendorMapping(t *testing.T) {
	c := vendor()
	p := must(t, c)
	r := p.Routes[2]
	if !slices.Equal(r.Via, []string{"ix.example.net:35001"}) || len(r.ListenerIDs) != 1 || len(p.Listeners) != 4 ||
		get(t, p, "C", 10001).Target != "ix.example.net:35001" {
		t.Fatal(p)
	}
	c.Templates[0].Paths[2].Hops = []string{"y"}
	reject(t, c, "上游节点 y")
	c.Mappings[0].Sources = []string{"y"}
	q := must(t, c)
	if get(t, q, "y", 35001).Target != "ix.example.net:35001" {
		t.Fatal(q)
	}
	c.Mappings[0].Confirmed = false
	reject(t, c, "尚未确认")
	c.Services[0].Disabled = true
	if p := must(t, c); len(p.Routes) != 0 {
		t.Fatal(p)
	}
	c.Services[0].Disabled = false
	c.Mappings[0].Confirmed = true
	c.Mappings[0].Target = "jp.example.org:443"
	reject(t, c, "固定落地")
	c.Mappings[0].Protocol = "tcp"
	reject(t, c, "不支持")
}

func TestDeterministicAndConcurrent(t *testing.T) {
	c := south()
	c.Services = append(c.Services, spec.Service{ID: "aa", TemplateID: "south", Target: "example.org:443"})
	expected := must(t, c)
	slices.Reverse(c.Nodes)
	slices.Reverse(c.Services)
	slices.Reverse(c.Templates[0].Paths)
	before, _ := json.Marshal(c)
	results := make(chan error, 100)
	for range cap(results) {
		go func() {
			p, err := Build(c, spec.Plan{})
			if err == nil && !reflect.DeepEqual(expected, p) {
				err = fmt.Errorf("unexpected plan: %+v", p)
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	after, _ := json.Marshal(c)
	if string(before) != string(after) {
		t.Fatal("mutated catalog")
	}
	q := must(t, c, expected)
	if len(q.Order) != 0 || len(q.Changes) != 0 || !reflect.DeepEqual(q.Routes, expected.Routes) || !reflect.DeepEqual(q.Listeners, expected.Listeners) {
		t.Fatal(q)
	}
}
