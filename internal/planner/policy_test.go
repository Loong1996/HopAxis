package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func exitsCatalog() spec.Catalog {
	c := south()
	t := &c.Templates[0]
	t.Driver = "gost"
	t.Paths = []spec.Path{{Entry: "A"}, {Entry: "B"}}
	t.Policy = &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y"}}
	return c
}
func TestExitPolicySharedReferences(t *testing.T) {
	c := exitsCatalog()
	c.Nodes[4].ReachableFrom = map[string]string{"A": "192.0.2.199"}
	p := must(t, c)
	if len(p.Routes) != 2 || len(p.Listeners) != 4 {
		t.Fatalf("duplicate entry or missing transit: %+v", p)
	}
	for _, r := range p.Routes {
		if len(r.Exits) != 2 || r.Exits[0].NodeID != "x" || r.Exits[1].NodeID != "y" || r.Exits[0].ListenerID != r.ListenerIDs[1] {
			t.Fatalf("wrong branches: %+v", r)
		}
		l := get(t, p, r.Entry, 10001)
		if l.Strategy != "failover" || len(l.Alternatives) != 1 || l.Tunnel.Endpoint != r.Exits[0].Endpoint || l.Alternatives[0].Endpoint != r.Exits[1].Endpoint || l.Tunnel.RelayID == l.Alternatives[0].RelayID {
			t.Fatal(l)
		}
		if r.Entry == "A" && l.Alternatives[0].Endpoint != "192.0.2.199:35001" {
			t.Fatal("per-upstream address lost")
		}
		requireOrder(t, p, "x", r.Entry)
		requireOrder(t, p, "y", r.Entry)
	}
	for _, id := range []string{"x", "y"} {
		pool, e := InspectPool(c, p, id, "tcp")
		if e != nil || pool.Used != 1 || pool.Shared != 1 {
			t.Fatalf("%s: %v %v", id, pool, e)
		}
	}
	if q := must(t, c, p); len(q.Changes) != 0 {
		t.Fatal(q.Changes)
	}
	c.Services = append(c.Services, spec.Service{ID: "new", TemplateID: "south", Target: "jp.example.org:80", Port: 10002, Owner: "tenant"})
	two := must(t, c, p)
	if len(two.Listeners) != 6 || len(get(t, two, "y", 35001).Tunnel.Targets) != 2 {
		t.Fatal("standby exit did not share compatible port")
	}
	c.Services = c.Services[1:]
	c.Templates[0].Paths = c.Templates[0].Paths[1:]
	one := must(t, c, two)
	y := get(t, one, "y", 35001)
	if !slices.Equal(y.Allow, []string{"192.0.2.11/32"}) || !slices.Equal(y.Tunnel.Targets, []string{"jp.example.org:80"}) {
		t.Fatal(y)
	}
	c.Services = nil
	gone := must(t, c, one)
	if len(gone.Listeners) != 0 {
		t.Fatal(gone)
	}
	requireOrder(t, gone, "B", "x")
	requireOrder(t, gone, "B", "y")
}

func TestExitPolicyValidation(t *testing.T) {
	c := exitsCatalog()
	c.Templates[0].Policy.Strategy = "reverse"
	reject(t, c, "一个入口和一个出口")
	c.Templates[0].Policy.Strategy = "auto"
	reject(t, c, "无效的出口策略")
	c.Templates[0].Policy.Strategy = "latency"
	c.Templates[0].Policy.Exits = []string{"x", "x"}
	reject(t, c, "重复")
	c.Templates[0].Policy.Exits = []string{"x", "B"}
	reject(t, c, "同时作为出口")
	c.Templates[0].Policy.Exits = []string{"x"}
	reject(t, c, "2 至 8")
	c = exitsCatalog()
	c.Templates[0].Paths[1].Hops = []string{"x"}
	reject(t, c, "不能与固定中转")
	c = exitsCatalog()
	c.Templates[0].Driver = "realm"
	reject(t, c, "正向多出口仅支持内置转发、GOST、FXP 和 Nginx Stream")
	c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}}
	for _, driver := range []string{"realm", "fxp-v1", "fxp-v3"} {
		c.Templates[0].Driver = driver
		reject(t, c, "反向连接仅支持 GOST 和 FXP V2 UDP")
	}
	c = exitsCatalog()
	c.Services[0].Target = "10.22.0.8:35001"
	reject(t, c, "循环")
	c = exitsCatalog()
	c.Nodes[4].Pool = ""
	reject(t, c, "端口池")
}
func TestReversePolicyPlan(t *testing.T) {
	c := exitsCatalog()
	c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}}
	c.Templates[0].Paths = []spec.Path{{Entry: "A"}}
	c.Nodes[0].ReachableFrom = map[string]string{"x": "public.test"}
	c.Nodes[3].Pool = ""
	p := must(t, c)
	if len(p.Listeners) != 3 || len(p.Routes) != 1 {
		t.Fatal(p)
	}
	requireOrder(t, p, "x", "A")
	entry := get(t, p, "A", 10001)
	carrier := get(t, p, "A", 10000)
	outbound := get(t, p, "x", 0)
	if carrier.Strategy != "reverse-accept" || outbound.Strategy != "reverse-exit" || entry.Strategy != "reverse" {
		t.Fatal(p)
	}
	if carrier.Tunnel.Endpoint != "" || entry.Tunnel.RelayID != carrier.ID || outbound.Tunnel.RelayID != carrier.ID || outbound.Tunnel.Endpoint != "public.test:10000" {
		t.Fatal(p)
	}
	if !slices.Equal(carrier.Allow, []string{"10.21.0.8/32"}) {
		t.Fatal(carrier)
	}
	for id, want := range map[string]int{"A": 2, "x": 0} {
		pool, e := InspectPool(c, p, id, "both")
		if e != nil || pool.Used != want {
			t.Fatal(id, pool, e)
		}
	}
	c.Nodes[0].Pool = "10001"
	reject(t, c, "无可用")
}
