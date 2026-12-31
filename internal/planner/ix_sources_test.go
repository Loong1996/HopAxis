package planner

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIXSourcesManualAndAutomatic(t *testing.T) {
	c := south()
	// Numeric upstreams now opt in unless the administrator pins them too.
	for _, i := range []int{1, 2} {
		c.Nodes[i].EgressIP = c.Nodes[i].Address
	}
	if got := AutomaticIX(c); len(got) > 0 {
		t.Fatal("manual source became automatic", got)
	}
	c.Nodes[0].EgressIP = ""
	links := AutomaticIX(c)
	if len(links) != 1 {
		t.Fatal(links)
	}
	var key string
	for k, e := range links {
		if e.From != "A" || e.To != "x" {
			t.Fatal(e)
		}
		key = k
	}
	draft := c
	draft.Services = nil
	if p := must(t, draft); len(p.Listeners) != 0 {
		t.Fatal("a template opened a listener")
	}
	reject(t, c, "来源不明确")
	earlier := spec.Plan{IXSources: map[string][]string{key: {"192.0.2.3", "192.0.2.11", "192.0.2.3"}}}
	p := must(t, c, earlier)
	x := get(t, p, "x", 23007)
	if !slices.Equal(x.Allow, []string{"192.0.2.11/32", "192.0.2.3/32"}) {
		t.Fatal(x.Allow)
	}
	if !slices.Equal(get(t, p, "A", 10001).Allow, []string{"203.0.113.2/32"}) {
		t.Fatal("entry ACL leaked")
	}
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), key) {
		t.Fatal("private observation leaked")
	}
	c.Nodes[0].EgressIP = "192.0.2.77"
	m := must(t, c, p)
	if !slices.Equal(get(t, m, "x", 23007).Allow, []string{"192.0.2.11/32", "192.0.2.77/32"}) {
		t.Fatal("manual override ignored")
	}
	c.Nodes[0].EgressIP = ""
	c.Nodes[3].ReachableFrom = map[string]string{"A": "192.0.2.100"}
	reject(t, c, "实际出口 IP", p)
	c.Nodes[3].ReachableFrom = nil
	for _, bad := range []string{"2001:db8::1", "0.0.0.0", "192.0.2.0/24", "unknown.test", "ff02::1"} {
		earlier.IXSources[key] = []string{bad}
		if _, err := Build(c, earlier); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestIXSourcesPerHopAndReverse(t *testing.T) {
	c := spec.Catalog{
		Nodes: []spec.Node{{ID: "a", Address: "A.EXAMPLE."}, {ID: "b", Address: "192.0.2.10", Pool: "27000-27001"}, {ID: "c", Address: "2001:db8::10", Pool: "28000"}},
		Templates: []spec.Template{
			{ID: "ipv4", Driver: "native", Protocol: "tcp", Paths: []spec.Path{{Entry: "a", Hops: []string{"b"}}}, Allow: []string{"0.0.0.0/0"}},
			{ID: "ipv6", Driver: "native", Protocol: "tcp", Paths: []spec.Path{{Entry: "a", Hops: []string{"c"}}}, Allow: []string{"0.0.0.0/0"}},
		},
		Services: []spec.Service{{ID: "one", TemplateID: "ipv4", Target: "example.org:443", Port: 13500}, {ID: "two", TemplateID: "ipv6", Target: "example.org:443", Port: 13501}},
	}
	v := spec.Plan{IXSources: map[string][]string{}}
	for k, e := range AutomaticIX(c) {
		if e.Domain != "a.example" {
			t.Fatal(e)
		}
		if e.To == "b" {
			v.IXSources[k] = []string{"192.0.2.2", "192.0.2.1"}
		} else {
			v.IXSources[k] = []string{"2001:db8::1", "2001:db8::2"}
		}
	}
	p := must(t, c, v)
	if !slices.Equal(get(t, p, "c", 28000).Allow, []string{"2001:db8::1/128", "2001:db8::2/128"}) || !slices.Equal(get(t, p, "b", 27000).Allow, []string{"192.0.2.1/32", "192.0.2.2/32"}) {
		t.Fatal(p.Listeners)
	}
	c.Templates = c.Templates[:1]
	c.Services = c.Services[:1]
	c.Services[0].Port = 27001
	tpl := &c.Templates[0]
	tpl.Driver = "gost"
	tpl.Paths = []spec.Path{{Entry: "b"}}
	tpl.Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"a"}, ReverseAddress: "back.test"}
	links := AutomaticIX(c)
	if len(links) != 1 {
		t.Fatal(links)
	}
	for k, e := range links {
		if e.From != "a" || e.To != "b" || e.Host != "back.test" {
			t.Fatal(e)
		}
		v.IXSources[k] = []string{"192.0.2.90", "192.0.2.91"}
	}
	p = must(t, c, v)
	for _, l := range p.Listeners {
		if l.Strategy == "reverse-accept" && slices.Equal(l.Allow, []string{"192.0.2.90/32", "192.0.2.91/32"}) {
			return
		}
	}
	t.Fatal("missing reverse ACL")
}

func TestIXProbePortRespectsReservations(t *testing.T) {
	n := spec.Node{ID: "i", Address: "192.0.2.8", Pool: "22,23001-23005", NAT: []spec.PortMap{{Port: 23001, External: 33003}}, Excluded: []int{23004}}
	p := spec.Plan{Listeners: []spec.Listener{{NodeID: "i", Port: 23005, Protocol: "both"}}, EntryHolds: map[string]spec.EntryHold{"other": {Ports: map[string]spec.EntryPort{"i": {Port: 23003}}}}, SelfHolds: map[string]spec.SelfPortHold{"h": {Ports: map[string][]spec.EntryPort{"i": {{Port: 23002}}}}}}
	if local, remote := IXProbePort(n, p, "tcp", 0); local != 23001 || remote != 33003 {
		t.Fatal(local, remote)
	}
	n.Excluded = append(n.Excluded, 23001)
	if l, r := IXProbePort(n, p, "tcp", 0); l != 0 || r != 0 {
		t.Fatal(l, r)
	}
}
