package planner

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func multihopCatalog() spec.Catalog {
	c := exitsCatalog()
	tpl := &c.Templates[0]
	tpl.Protocol, tpl.Meter, tpl.TransitMeter = "udp", true, true
	tpl.Paths = []spec.Path{{Entry: "A", Hops: []string{"C", "D"}}, {Entry: "B", Hops: []string{"C", "D"}}}
	c.Nodes[2].NAT = []spec.PortMap{{Port: 10000, External: 12000}}
	c.Nodes[2].ReachableFrom = map[string]string{"A": "192.0.2.103"}
	c.Nodes = append(c.Nodes, spec.Node{
		ID: "D", Address: "192.0.2.13", Pool: "24000", UpMbps: 100, DownMbps: 50,
		EgressIP: "198.51.100.42", ReachableFrom: map[string]string{"C": "192.0.2.88"},
	})
	c.Nodes[3].ReachableFrom = map[string]string{"D": "192.0.2.50", "A": "192.0.2.55"}
	c.Nodes[4].ReachableFrom = map[string]string{"D": "192.0.2.51"}
	c.Nodes[4].NAT = []spec.PortMap{{Port: 35001, External: 45001}}
	return c
}

func TestMultihopPolicyAuthorizedEdges(t *testing.T) {
	c := multihopCatalog()
	p := must(t, c)
	if len(p.Routes) != 2 || len(p.Listeners) != 6 {
		t.Fatalf("wanted two entries, two shared fixed hops and two shared exits: %+v", p)
	}
	first, last := get(t, p, "C", 10000), get(t, p, "D", 24000)
	x, y := get(t, p, "x", 23007), get(t, p, "y", 35001)
	if !first.RelayHop || !last.RelayHop || first.Tunnel.Protocol != "tcp" || last.Tunnel.Protocol != "tcp" ||
		!slices.Equal(first.Allow, []string{"192.0.2.10/32", "192.0.2.11/32"}) ||
		!slices.Equal(first.Tunnel.Targets, []string{"192.0.2.88:24000"}) ||
		!slices.Equal(last.Allow, []string{"192.0.2.12/32"}) ||
		!slices.Equal(last.Tunnel.Targets, []string{"192.0.2.50:23007", "192.0.2.51:45001"}) ||
		!first.Meter || !last.Meter || last.NodeUpMbps != 100 || last.NodeDownMbps != 50 {
		t.Fatalf("wrong fixed-hop grants: %+v %+v", first, last)
	}
	for _, exit := range []spec.Listener{x, y} {
		if exit.RelayHop || !exit.Meter || exit.Protocol != "tcp" || exit.Tunnel.Protocol != "udp" ||
			!slices.Equal(exit.Allow, []string{"198.51.100.42/32"}) ||
			!slices.Equal(exit.Tunnel.Targets, []string{"hk.example.org:443"}) {
			t.Fatalf("exit did not enforce the final upstream and business target: %+v", exit)
		}
		requireOrder(t, p, exit.NodeID, "D")
	}
	requireOrder(t, p, "D", "C")
	refs := references(p.Routes)
	for _, l := range []spec.Listener{first, last, x, y} {
		if !slices.Equal(refs[l.ID], []string{"hk/A", "hk/B"}) {
			t.Fatalf("incorrect shared listener references: %v", refs[l.ID])
		}
	}
	branches := branchRoutes(p.Routes)
	if len(branches) != 4 {
		t.Fatal("missing branch paths")
	}
	for i, r := range p.Routes {
		requireOrder(t, p, "C", r.Entry)
		l := get(t, p, r.Entry, 10001)
		firstAddr := []string{"192.0.2.103:12000", "192.0.2.12:12000"}[i]
		if !slices.Equal(r.ListenerIDs, []string{l.ID, first.ID, last.ID, x.ID}) ||
			!slices.Equal(r.Via, []string{firstAddr, "192.0.2.88:24000", "192.0.2.50:23007"}) ||
			l.Strategy != "chain-failover" || len(l.RelayChain) != 2 ||
			l.RelayChain[0].RelayID != first.ID || l.RelayChain[0].Endpoint != r.Via[0] ||
			l.RelayChain[1].RelayID != last.ID || l.RelayChain[1].Endpoint != r.Via[1] ||
			l.Tunnel.Endpoint != r.Via[2] || len(l.Alternatives) != 1 || l.Alternatives[0].Endpoint != r.Exits[1].Endpoint {
			t.Fatalf("wrong primary route: %+v %+v", r, l)
		}
		standby := branches[2*i+1]
		if !slices.Equal(standby.ListenerIDs, []string{l.ID, first.ID, last.ID, y.ID}) ||
			!slices.Equal(standby.Via, []string{firstAddr, "192.0.2.88:24000", "192.0.2.51:45001"}) {
			t.Fatalf("lost fixed prefix on standby route: %+v", standby)
		}
		l.RelayChain[1].Password = "relay-secret"
	}
	q := must(t, c, p)
	data, _ := json.Marshal(q)
	if len(q.Changes) != 0 || len(q.Order) != 0 || strings.Contains(string(data), "relay-secret") {
		t.Fatal("controller credentials caused a public diff")
	}
	slices.Reverse(c.Templates[0].Policy.Exits)
	reordered := must(t, c, q)
	if !slices.Equal(reordered.Order, []string{"A", "B"}) {
		t.Fatalf("reordering exits disturbed the relays: %v", reordered.Order)
	}
	c.Templates[0].Paths = c.Templates[0].Paths[1:]
	one := must(t, c, reordered)
	if len(one.Listeners) != 5 || !slices.Equal(get(t, one, "C", 10000).Allow, []string{"192.0.2.11/32"}) {
		t.Fatal("removed entry retained a source grant")
	}
	c.Services = nil
	gone := must(t, c, one)
	requireOrder(t, gone, "B", "C")
	requireOrder(t, gone, "C", "D")
	requireOrder(t, gone, "D", "x")
	requireOrder(t, gone, "D", "y")
}

func TestMultihopPolicyDifferentEntryPaths(t *testing.T) {
	c := multihopCatalog()
	c.Templates[0].Paths[1].Hops = nil
	p := must(t, c)
	direct := get(t, p, "B", 10001)
	if len(direct.RelayChain) != 0 || direct.Strategy != "failover" || direct.Tunnel.Endpoint != "10.21.0.8:23007" ||
		!slices.Equal(get(t, p, "x", 23007).Allow, []string{"192.0.2.11/32", "198.51.100.42/32"}) {
		t.Fatal("entry's own fixed path was not respected")
	}
	for i := range 6 {
		id := fmt.Sprintf("hop-%d", i)
		c.Nodes = append(c.Nodes, spec.Node{ID: id, Address: fmt.Sprintf("192.0.2.%d", 150+i), Pool: "31000"})
		c.Templates[0].Paths[0].Hops = append(c.Templates[0].Paths[0].Hops, id)
	}
	p = must(t, c)
	if got := len(get(t, p, "A", 10001).RelayChain); got != 8 {
		t.Fatalf("wanted eight relays, got %d", got)
	}
	c.Templates[0].Paths[0].Hops = append(c.Templates[0].Paths[0].Hops, "B")
	reject(t, c, "8 层")
}

func TestMultihopPolicyValidation(t *testing.T) {
	c := multihopCatalog()
	c.Services[0].Target = "192.0.2.51:45001"
	reject(t, c, "循环")
	c = multihopCatalog()
	c.Templates[0].Paths[0].Hops[1] = "C"
	reject(t, c, "重复")
	c = multihopCatalog()
	c.Nodes[5].EgressIP = "2001:db8::1"
	reject(t, c, "地址族")
	c.Nodes[5].EgressIP, c.Nodes[5].Address = "", "unknown.test"
	reject(t, c, "实际出口 IP")
	c = multihopCatalog()
	c.Templates[0].Paths[0].Mapping = "anything"
	reject(t, c, "商家映射")
	c = multihopCatalog()
	c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}}
	reject(t, c, "固定中转")
	c = multihopCatalog()
	c.Nodes[4].NAT[0].External = 23007
	c.Nodes[4].ReachableFrom["D"] = c.Nodes[3].Address
	delete(c.Nodes[3].ReachableFrom, "D")
	reject(t, c, "同一连接地址")
}

func TestMultihopReverseIndependentEntries(t *testing.T) {
	c := exitsCatalog()
	c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}}
	c.Nodes[3].Pool = ""
	c.Nodes[0].ReachableFrom = map[string]string{"x": "a-from-x.test"}
	c.Nodes[1].NAT = []spec.PortMap{{Port: 10002, External: 31002}}
	p := must(t, c)
	if len(p.Routes) != 2 || len(p.Listeners) != 6 {
		t.Fatalf("wrong number of reverse listeners: %+v", p)
	}
	byID := map[string]spec.Listener{}
	for _, l := range p.Listeners {
		byID[l.ID] = l
	}
	for i, r := range p.Routes {
		entry := byID[r.ListenerIDs[0]]
		server := byID[entry.Tunnel.RelayID]
		client := byID[r.Exits[0].ListenerID]
		want := []string{"a-from-x.test:10000", "192.0.2.11:31002"}[i]
		if server.NodeID != r.Entry || server.Strategy != "reverse-accept" ||
			client.NodeID != "x" || client.Port != 0 || client.Strategy != "reverse-exit" ||
			client.Tunnel.RelayID != server.ID || client.Tunnel.Endpoint != want ||
			!slices.Equal(r.Via, []string{want}) || !slices.Equal(server.Allow, []string{"10.21.0.8/32"}) {
			t.Fatalf("wrong connector for %s: %+v %+v", r.Entry, server, client)
		}
		requireOrder(t, p, "x", r.Entry)
	}
	c.Templates[0].Paths = c.Templates[0].Paths[1:]
	remaining := must(t, c, p)
	if len(remaining.Listeners) != 3 || slices.Contains(remaining.Order, "B") ||
		remaining.Routes[0].Exits[0].ListenerID != p.Routes[1].Exits[0].ListenerID {
		t.Fatal("removing A changed B's reverse channel")
	}
}
