package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestWireGuardPlanning(t *testing.T) {
	c := direct()
	c.Templates[0].WireGuard = "a"
	if _, e := Build(c, spec.Plan{}); e == nil {
		t.Fatal("private IP required")
	}
	c.Services[0].Target = "10.129.22.2:443"
	plan := must(t, c)
	if plan.Listeners[0].WireGuard != "a" {
		t.Fatal("missing profile")
	}
	c = south()
	c.Templates[0].Paths = c.Templates[0].Paths[:1]
	c.Templates[0].Driver = "gost"
	c.Templates[0].WireGuard = "site"
	reject(t, c, "实际出口 IP")
	c.Nodes[0].EgressIP = "10.21.0.1"
	plan = must(t, c)
	for _, l := range plan.Listeners {
		if l.WireGuard != "site" {
			t.Fatal("missing GOST profile")
		}
	}
	c.Templates[0].WireGuard = "../secret"
	if _, e := Build(c, spec.Plan{}); e == nil {
		t.Fatal("accepted invalid profile")
	}
}

func privateCatalog() spec.Catalog {
	c := exitsCatalog()
	c.Templates[0].WireGuard = "mesh"
	c.Nodes[0].EgressIP, c.Nodes[1].EgressIP = "10.77.0.1", "10.77.0.2"
	c.Nodes[2].Address = "10.77.0.3"
	c.Nodes[3].Address, c.Nodes[4].Address = "10.77.0.8", "10.77.0.9"
	c.Nodes = append(c.Nodes, spec.Node{ID: "D", Address: "10.77.0.4", Pool: "24000"})
	return c
}

func TestWireGuardManagedEdges(t *testing.T) {
	for _, mode := range []string{"failover", "round_robin", "latency"} {
		t.Run(mode, func(t *testing.T) {
			c := privateCatalog()
			tpl := &c.Templates[0]
			tpl.Policy.Strategy = mode
			p := must(t, c)
			for _, l := range p.Listeners {
				if l.WireGuard != "mesh" {
					t.Fatal("missing private profile on managed listener")
				}
				if l.Role == "entry" {
					if l.Strategy != mode || len(l.Alternatives) != 1 || l.Alternatives[0].Endpoint != "10.77.0.9:35001" {
						t.Fatal("missing private standby")
					}
				} else if !slices.Equal(l.Allow, []string{"10.77.0.1/32", "10.77.0.2/32"}) {
					t.Fatal("expected per-entry private grants", l.Allow)
				}
			}
			tpl.Paths[0].Hops = []string{"C", "D"}
			p = must(t, c, p)
			first, last := get(t, p, "C", 10000), get(t, p, "D", 24000)
			if !first.RelayHop || !last.RelayHop || first.WireGuard != "mesh" || last.WireGuard != "mesh" ||
				!slices.Equal(first.Tunnel.Targets, []string{"10.77.0.4:24000"}) ||
				!slices.Equal(last.Tunnel.Targets, []string{"10.77.0.8:23007", "10.77.0.9:35001"}) ||
				get(t, p, "A", 10001).Strategy != "chain-"+mode || get(t, p, "B", 10001).Strategy != mode {
				t.Fatal("incorrect private fixed hops")
			}
			want := []string{"10.77.0.2/32", "10.77.0.4/32"}
			if !slices.Equal(get(t, p, "x", 23007).Allow, want) || !slices.Equal(get(t, p, "y", 35001).Allow, want) {
				t.Fatal("private exits need only adjacent upstream grants")
			}
			tpl.Paths = tpl.Paths[1:]
			next := must(t, c, p)
			if !slices.Equal(get(t, next, "y", 35001).Allow, []string{"10.77.0.2/32"}) {
				t.Fatal("stale upstream access")
			}
		})
	}
	c := privateCatalog()
	c.Templates[0].Policy = nil
	c.Templates[0].Paths = []spec.Path{{Entry: "A", Hops: []string{"x"}}, {Entry: "B", Hops: []string{"x"}}}
	if !slices.Equal(get(t, must(t, c), "x", 23007).Allow, []string{"10.77.0.1/32", "10.77.0.2/32"}) {
		t.Fatal("single shared private relay lost a peer")
	}
}

func TestWireGuardRejectsInvalidManagedEdges(t *testing.T) {
	c := privateCatalog()
	c.Nodes[4].Address = "outside.test"
	reject(t, c, "私网 IP")
	c = privateCatalog()
	c.Nodes[0].EgressIP = c.Nodes[1].EgressIP
	reject(t, c, "私网 IP 重复")
	c = privateCatalog()
	c.Nodes[4].Address = c.Nodes[3].Address
	reject(t, c, "私网 IP 重复")
	c = privateCatalog()
	c.Nodes[4].NAT = []spec.PortMap{{Port: 35001, External: 41001}}
	reject(t, c, "NAT")
	c = privateCatalog()
	c.Nodes[4].Bind = "10.77.0.42"
	reject(t, c, "监听不一致")
	c = privateCatalog()
	c.Templates[0].Paths[0].Hops = []string{"C", "D"}
	c.Nodes[4].ReachableFrom = map[string]string{"D": "192.0.2.23"}
	reject(t, c, "私网 IP")
	c.Nodes[4].ReachableFrom["D"] = "10.77.0.42"
	reject(t, c, "不一致")
	c.Nodes[4].ReachableFrom = nil
	c.Nodes[5].Address = "public.test"
	c.Nodes[5].EgressIP = "10.77.0.4"
	reject(t, c, "私网 IP")
	c.Nodes[5].Address = "10.77.0.44"
	reject(t, c, "不一致")
	c = privateCatalog()
	c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}}
	reject(t, c, "反向")
}
