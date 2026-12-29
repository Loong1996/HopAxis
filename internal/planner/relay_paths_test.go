package planner

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func standbyCatalog() spec.Catalog {
	c := multihopCatalog()
	c.Templates[0].Paths = c.Templates[0].Paths[:1]
	c.Templates[0].Paths[0].HopCandidates = [][]string{{"E"}, {"F"}}
	c.Nodes = append(c.Nodes,
		spec.Node{ID: "E", Address: "192.0.2.14", Pool: "25000"},
		spec.Node{ID: "F", Address: "192.0.2.15", Pool: "26000", ReachableFrom: map[string]string{"E": "192.0.2.115"}},
	)
	c.Nodes[3].ReachableFrom["F"] = "192.0.2.60"
	c.Nodes[4].ReachableFrom["F"] = "192.0.2.61"
	c.Services[0].Targets = &spec.TargetPool{Strategy: "ip_hash", Addresses: []string{"hk.example.org:443", "alt.example.org:8443"}}
	return c
}

func TestRelayPathsAuthorizationAndLifecycle(t *testing.T) {
	c := standbyCatalog()
	p := must(t, c)
	if len(p.Listeners) != 7 || len(p.Routes) != 1 || len(branchRoutes(p.Routes)) != 8 {
		t.Fatal("unexpected branches or unshared relay listeners")
	}
	route := p.Routes[0]
	l := get(t, p, "A", 10001)
	if l.Strategy != "chain-backup-failover" || !l.RequiresChainV2() || len(l.RelayPaths) != 3 || len(route.RelayPaths) != 3 {
		t.Fatalf("missing explicit standby paths: %+v", l)
	}
	first, last := get(t, p, "C", 10000), get(t, p, "D", 24000)
	alternate, tail := get(t, p, "E", 25000), get(t, p, "F", 26000)
	x, y := get(t, p, "x", 23007), get(t, p, "y", 35001)
	grants := func(s spec.Listener, sources, targets []string) {
		t.Helper()
		if !slices.Equal(s.Allow, sources) || !slices.Equal(s.Tunnel.Targets, targets) {
			t.Fatalf("%s incorrect source or destination grants %v %v", s.NodeID, s.Allow, s.Tunnel.Targets)
		}
	}
	grants(first, []string{"192.0.2.10/32"}, []string{"192.0.2.15:26000", "192.0.2.88:24000"})
	grants(alternate, []string{"192.0.2.10/32"}, []string{"192.0.2.115:26000", "192.0.2.13:24000"})
	grants(last, []string{"192.0.2.12/32", "192.0.2.14/32"}, []string{"192.0.2.50:23007", "192.0.2.51:45001"})
	grants(tail, []string{"192.0.2.12/32", "192.0.2.14/32"}, []string{"192.0.2.60:23007", "192.0.2.61:45001"})
	for _, exit := range []spec.Listener{x, y} {
		grants(exit, []string{"192.0.2.15/32", "198.51.100.42/32"}, []string{"alt.example.org:8443", "hk.example.org:443"})
	}
	if ids := route.RelayPaths[2].ListenerIDs; !slices.Equal(ids, []string{l.ID, alternate.ID, tail.ID, x.ID}) ||
		!slices.Equal(route.RelayPaths[2].Via, []string{"192.0.2.14:25000", "192.0.2.115:26000", "192.0.2.60:23007"}) ||
		route.RelayPaths[2].Exits[1].Endpoint != "192.0.2.61:45001" ||
		l.RelayPaths[2].RelayChain[1].Endpoint != "192.0.2.115:26000" || l.RelayPaths[2].Exits[1].Endpoint != "192.0.2.61:45001" {
		t.Fatalf("alternate NAT or per-source aliases lost: %+v", route)
	}
	refs := references(p.Routes)
	for _, listener := range []spec.Listener{first, alternate, last, tail, x, y} {
		if !slices.Equal(refs[listener.ID], []string{"hk/A"}) {
			t.Fatal("duplicate or missing relay references", refs)
		}
	}
	sequence := func(p spec.Plan, removing bool) {
		t.Helper()
		for _, a := range []string{"C", "E"} {
			for _, b := range []string{"D", "F"} {
				for _, exit := range []string{"x", "y"} {
					ids := []string{exit, b, a, "A"}
					if removing {
						slices.Reverse(ids)
					}
					for i := 1; i < len(ids); i++ {
						requireOrder(t, p, ids[i-1], ids[i])
					}
				}
			}
		}
	}
	sequence(p, false)
	l.RelayPaths[0].RelayChain[0].Password = "private-a"
	l.RelayPaths[2].Exits[1].CA = "private-b"
	q := must(t, c, p)
	raw, _ := json.Marshal(q)
	if len(q.Changes) > 0 || strings.Contains(string(raw), "private-") || l.RelayPaths[0].RelayChain[0].Password != "private-a" {
		t.Fatal("credentials leaked, mutated the previous plan or forced a change")
	}
	path := &c.Templates[0].Paths[0]
	path.Hops[1], path.HopCandidates[1][0] = "F", "D"
	reordered := must(t, c, q)
	if !slices.Equal(reordered.Order, []string{"A"}) {
		t.Fatal("changed active relays when only priority changed", reordered.Order)
	}
	path.HopCandidates = nil
	one := must(t, c, reordered)
	if len(one.Listeners) != 5 || len(one.Routes[0].RelayPaths) != 0 || !slices.Equal(get(t, one, "x", 23007).Allow, []string{"192.0.2.15/32"}) {
		t.Fatal("removed standby retained a port or a source grant")
	}
	c.Services = nil
	sequence(must(t, c, q), true)
}

func TestRelayPathsValidation(t *testing.T) {
	c := standbyCatalog()
	c.Services[0].Targets.Addresses[1] = "192.0.2.61:45001"
	reject(t, c, "循环")
	c = standbyCatalog()
	c.Services[0].Targets.Addresses[1] = "192.0.2.115:26000"
	reject(t, c, "循环")
	c = standbyCatalog()
	p := &c.Templates[0].Paths[0]
	for _, bad := range []struct {
		values [][]string
		why    string
	}{
		{[][]string{{"C"}}, "重复"},
		{[][]string{{"E", "E"}}, "重复"},
		{[][]string{{"E"}, {"E"}}, "循环"},
		{[][]string{{"A"}}, "循环"},
		{[][]string{{"x"}}, "出口"},
		{[][]string{{"missing"}}, "不存在"},
		{[][]string{{}, {}, {"F"}}, "层数"},
		{[][]string{{"E", "B"}, {"F", "G"}}, "组合"},
	} {
		p.HopCandidates = bad.values
		reject(t, c, bad.why)
	}
	c = standbyCatalog()
	c.Nodes[7].EgressIP = "2001:db8::1"
	reject(t, c, "地址族")
	c = standbyCatalog()
	c.Nodes[7].Address = "unknown.example"
	reject(t, c, "实际出口 IP")
	c = standbyCatalog()
	c.Nodes[6].Pool = ""
	reject(t, c, "端口池")
	c = standbyCatalog()
	c.Nodes[6].ReachableFrom = map[string]string{"A": "192.0.2.12"}
	c.Nodes[6].Pool = "12000"
	delete(c.Nodes[2].ReachableFrom, "A")
	reject(t, c, "同一连接地址")
	c = fixedRelayCatalog()
	c.Templates[0].Paths[0].HopCandidates = [][]string{nil, nil, {"y"}}
	reject(t, c, "固定出口")
	c.Templates[0].Driver = "native"
	reject(t, c, "正向 GOST")
}

func TestRelayPathsFixedExitAndPrivateTargets(t *testing.T) {
	c := privateCatalog()
	tpl := &c.Templates[0]
	tpl.Policy = nil
	tpl.Paths = []spec.Path{{Entry: "A", Hops: []string{"C", "x"}, HopCandidates: [][]string{{"D"}}}}
	c.Services[0].Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{"hk.example.org:443", "alt.test:443"}}
	p := must(t, c)
	l := get(t, p, "A", 10001)
	if l.Strategy != "chain-backup-fixed" || len(l.Alternatives) != 0 || len(p.Routes[0].Exits) != 0 ||
		len(l.RelayPaths) != 1 || len(l.RelayPaths[0].Exits) != 1 || l.RelayPaths[0].Exits[0].RelayID != l.Tunnel.RelayID ||
		!slices.Equal(get(t, p, "x", 23007).Tunnel.Targets, []string{"alt.test:443", "hk.example.org:443"}) {
		t.Fatal("standby altered the fixed exit or lost targets", l)
	}
	c.Nodes[3].ReachableFrom = map[string]string{"D": "203.0.113.8"}
	reject(t, c, "私网 IP")
	c = exitsCatalog()
	c.Services[0].Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{"hk.example.org:443", "alt.test:443"}}
	p = must(t, c)
	if !get(t, p, "A", 10001).RequiresChainV2() || len(get(t, p, "y", 35001).Tunnel.Targets) != 2 {
		t.Fatal("multi-exit target policy missing capability or grants")
	}
	c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}}
	reject(t, c, "目标组")
}
