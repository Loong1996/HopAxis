package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNativeExitPlan(t *testing.T) {
	c := exitsCatalog()
	tpl := &c.Templates[0]
	tpl.Driver = "native"
	tpl.Policy.ProbeSeconds = 15
	tpl.Policy.NoFailback = true
	tpl.Policy.DialTimeoutMS = 1500
	tpl.Policy.RetrySeconds = 9
	c.Nodes[4].NAT = []spec.PortMap{{Port: 35001, External: 45001}}
	c.Nodes[4].ReachableFrom = map[string]string{"A": "192.0.2.99"}
	p := must(t, c)
	if len(p.Listeners) != 4 || len(p.Routes) != 2 {
		t.Fatal("wrong port reservation")
	}
	for _, r := range p.Routes {
		l := get(t, p, r.Entry, 10001)
		if l.Native == nil || l.Target != "" || l.Tunnel != nil || l.Strategy != "failover" || len(l.Native.Branches) != 2 || l.Native.DialTimeoutMS != 1500 || !l.Native.NoFailback || l.Native.RetrySeconds != 9 {
			t.Fatal(l)
		}
		for _, x := range r.Exits {
			if !l.SpeedEndpoint(x.ListenerID, x.Endpoint) || l.SpeedEndpoint(x.ListenerID, r.Target) {
				t.Fatal("diagnostic binding")
			}
			requireOrder(t, p, x.NodeID, r.Entry)
		}
		if r.Entry == "A" && r.Exits[1].Endpoint != "192.0.2.99:45001" {
			t.Fatal("per-source address", r)
		}
	}
	y := get(t, p, "y", 35001)
	if y.Native.ProbeSeconds != 15 || y.Target != "hk.example.org:443" || !slices.Equal(y.Allow, []string{"192.0.2.10/32", "192.0.2.11/32"}) {
		t.Fatal(y)
	}
	if len(must(t, c, p).Changes) != 0 {
		t.Fatal("unstable plan")
	}
	slices.Reverse(tpl.Policy.Exits)
	q := must(t, c, p)
	if get(t, q, "y", 35001).ID != y.ID || q.Routes[0].Exits[0].NodeID != "y" {
		t.Fatal("reorder moved a port")
	}
}

func TestNativeExitIncompatibilities(t *testing.T) {
	for _, tc := range []struct {
		want   string
		change func(*spec.Catalog)
	}{
		{"固定中转", func(c *spec.Catalog) { c.Templates[0].Paths[0].Hops = []string{"C"} }},
		{"TLS", func(c *spec.Catalog) { c.Templates[0].Transport = &spec.Transport{TLSServerName: "example.org"} }},
		{"目标组", func(c *spec.Catalog) {
			c.Services[0].Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{"hk.example.org:443", "another.test:443"}}
		}},
		{"探测", func(c *spec.Catalog) { c.Templates[0].Policy.ProbeSeconds = 4 }},
		{"探测", func(c *spec.Catalog) { c.Templates[0].Policy.ProbeSeconds = 15; c.Templates[0].Protocol = "udp" }},
		{"超时", func(c *spec.Catalog) { c.Templates[0].Policy.DialTimeoutMS = -1 }},
		{"回切", func(c *spec.Catalog) {
			c.Templates[0].Policy.NoFailback = true
			c.Templates[0].Policy.Strategy = "random"
		}},
		{"循环", func(c *spec.Catalog) { c.Services[0].Target = "10.22.0.8:35001" }},
	} {
		c := exitsCatalog()
		c.Templates[0].Driver = "native"
		tc.change(&c)
		reject(t, c, tc.want)
	}
}

func TestVendorReservations(t *testing.T) {
	c := exitsCatalog()
	c.Templates[0].Driver = "native"
	c.Templates[0].ExitGroup = "mix"
	c.ExitGroups = []spec.ExitGroup{{ID: "mix", Name: "Mixed", Nodes: []string{"@hk", "y"}}}
	c.Mappings = []spec.Mapping{{ID: "m1", Pool: "hk", Protocol: "both", Target: "hk.example.org:443", Endpoint: "ix.example.org:18000", Confirmed: true, Sources: []string{"A", "B"}}}
	p := must(t, c)
	if len(p.Listeners) != 3 || len(p.Routes) != 2 || len(p.Routes[0].ListenerIDs) != 1 || p.Routes[0].Via[0] != "ix.example.org:18000" {
		t.Fatal(p)
	}
	for _, r := range p.Routes {
		if r.Exits[0].Mapping != "m1" || get(t, p, r.Entry, 10001).SpeedEndpoint(r.Exits[0].ListenerID, r.Exits[0].Endpoint) {
			t.Fatal(r)
		}
		requireOrder(t, p, "y", r.Entry)
	}
	for _, bad := range []func(*spec.Mapping){
		func(m *spec.Mapping) { m.Confirmed = false }, func(m *spec.Mapping) { m.Sources = []string{"B"} }, func(m *spec.Mapping) { m.ExpiresAt = 1 }, func(m *spec.Mapping) { m.Protocol = "udp" }, func(m *spec.Mapping) { m.Target = "other.test:443" },
	} {
		m := c.Mappings[0]
		bad(&c.Mappings[0])
		reject(t, c, "无可用端口")
		c.Mappings[0] = m
	}
	extra := c.Services[0]
	extra.ID = "aa"
	extra.Port = 10002
	c.Services = append(c.Services, extra)
	reject(t, c, "无可用端口")
	second := c.Mappings[0]
	second.ID = "m2"
	second.Endpoint = "ix.example.org:18001"
	c.Mappings = append(c.Mappings, second)
	q := must(t, c, p)
	for _, r := range q.Routes {
		if (r.ServiceID == "hk") != (r.Exits[0].Mapping == "m1") {
			t.Fatal("reservation churn", r)
		}
	}
	c.Services[0].Disabled = true
	c.Mappings = c.Mappings[:1]
	q = must(t, c, q)
	if q.Routes[0].Exits[0].Mapping != "m1" {
		t.Fatal("released port not reused")
	}
	c.EntryGroups = []spec.EntryGroup{{ID: "bad", Name: "bad", Nodes: []string{"@hk"}}}
	reject(t, c, "入口组")
}
