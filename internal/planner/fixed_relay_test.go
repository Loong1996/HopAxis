package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func fixedRelayCatalog() spec.Catalog {
	c := multihopCatalog()
	c.Templates[0].Policy = nil
	for i := range c.Templates[0].Paths {
		c.Templates[0].Paths[i].Hops = []string{"C", "D", "x"}
	}
	return c
}

func TestFixedRelayChain(t *testing.T) {
	c := fixedRelayCatalog()
	p := must(t, c)
	if len(p.Routes) != 2 || len(p.Listeners) != 5 {
		t.Fatalf("expected one shared chain for two entries, got %+v", p)
	}
	first, last, exit := get(t, p, "C", 10000), get(t, p, "D", 24000), get(t, p, "x", 23007)
	if !first.RelayHop || !last.RelayHop || exit.RelayHop || exit.Tunnel.Protocol != "udp" ||
		!slices.Equal(first.Allow, []string{"192.0.2.10/32", "192.0.2.11/32"}) ||
		!slices.Equal(first.Tunnel.Targets, []string{"192.0.2.88:24000"}) ||
		!slices.Equal(last.Allow, []string{"192.0.2.12/32"}) ||
		!slices.Equal(last.Tunnel.Targets, []string{"192.0.2.50:23007"}) ||
		!slices.Equal(exit.Allow, []string{"198.51.100.42/32"}) ||
		!slices.Equal(exit.Tunnel.Targets, []string{"hk.example.org:443"}) {
		t.Fatalf("incorrect grants on fixed chain: %+v %+v %+v", first, last, exit)
	}
	for i, route := range p.Routes {
		l := get(t, p, route.Entry, 10001)
		start := []string{"192.0.2.103:12000", "192.0.2.12:12000"}[i]
		if !l.RequiresChainV2() || l.Strategy != "chain-fixed" || len(route.Exits) != 0 || len(l.Alternatives) != 0 ||
			!slices.Equal(route.ListenerIDs, []string{l.ID, first.ID, last.ID, exit.ID}) ||
			!slices.Equal(route.Via, []string{start, "192.0.2.88:24000", "192.0.2.50:23007"}) ||
			len(l.RelayChain) != 2 || l.RelayChain[0].Endpoint != start || l.RelayChain[1].Endpoint != route.Via[1] ||
			l.Tunnel.RelayID != exit.ID || l.Tunnel.Endpoint != route.Via[2] {
			t.Fatalf("fixed path changed or became a selection: %+v %+v", route, l)
		}
		requireOrder(t, p, "C", route.Entry)
	}
	requireOrder(t, p, "x", "D")
	requireOrder(t, p, "D", "C")
	if next := must(t, c, p); len(next.Changes) != 0 {
		t.Fatal("fixed chain changed on rebuild", next.Changes)
	}
	c.Templates[0].Paths[1].Hops = []string{"x"}
	next := must(t, c, p)
	l := get(t, next, "B", 10001)
	if l.RequiresChainV2() || l.Strategy != "" || len(l.RelayChain) != 0 || l.Tunnel.RelayID != exit.ID {
		t.Fatal("single hop requires a new Node or lost its shared exit")
	}
	c.Services = nil
	gone := must(t, c, next)
	requireOrder(t, gone, "A", "C")
	requireOrder(t, gone, "C", "D")
	requireOrder(t, gone, "D", "x")
}

func TestFixedRelayMappingAndPrivateAddresses(t *testing.T) {
	c := fixedRelayCatalog()
	c.Templates[0].Paths[0].Mapping = "vendor"
	c.Mappings = []spec.Mapping{{ID: "vendor", Endpoint: "vendor.test:123", Target: "hk.example.org:443", Protocol: "udp", Sources: []string{"x"}, Confirmed: true}}
	p := must(t, c)
	if r := p.Routes[0]; r.Target != "hk.example.org:443" || !slices.Equal(r.Via,
		[]string{"192.0.2.103:12000", "192.0.2.88:24000", "192.0.2.50:23007", "vendor.test:123"}) ||
		get(t, p, "A", 10001).Target != "vendor.test:123" ||
		!slices.Equal(get(t, p, "x", 23007).Tunnel.Targets, []string{"hk.example.org:443", "vendor.test:123"}) {
		t.Fatalf("managed chain omitted mapping: %+v", p)
	}
	c.Mappings[0].Sources = []string{"D"}
	reject(t, c, "未允许")
	c = privateCatalog()
	c.Templates[0].Policy = nil
	c.Templates[0].Paths = []spec.Path{{Entry: "A", Hops: []string{"C", "D", "x"}}}
	p = must(t, c)
	if len(get(t, p, "A", 10001).RelayChain) != 2 {
		t.Fatal("missing fixed WireGuard relays")
	}
	c.Nodes[5].ReachableFrom = map[string]string{"C": "192.0.2.10"}
	reject(t, c, "私网 IP")
}
