package planner

import (
	"net/netip"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFXPPrivateAndReverse(t *testing.T) {
	c := privateCatalog()
	tpl := &c.Templates[0]
	tpl.Paths = tpl.Paths[:1]
	tpl.Paths[0].Hops = []string{"C"}
	for _, d := range []string{"fxp-v2udp", "fxp-v1", "fxp-v3"} {
		tpl.Driver = d
		plan := must(t, c)
		for _, l := range plan.Listeners {
			if !l.PrivateFXP() {
				t.Fatalf("not private %v", l)
			}
		}
	}
	tpl.Driver = "fxp-v2udp"
	tpl.Paths[0].Hops = nil
	tpl.Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}, ReversePort: 10003, ReverseAddress: "10.77.0.1", PublishPrivate: true}
	reject(t, c, "内网发布")
	c.Services[0].Target = "10.98.1.8:443"
	p := must(t, c)
	a, s, b := get(t, p, "A", 10001), get(t, p, "A", 10003), get(t, p, "x", 0)
	if !a.ReverseFXP() || !b.ReverseFXP() || s.Strategy != "reverse-accept" || b.FXP.LinkID != a.FXP.LinkID || a.FXP.Endpoint != "10.77.0.1:10003" || b.Tunnel.Endpoint != a.FXP.Endpoint || !b.Requires24() {
		t.Fatal(a, s, b)
	}
	tpl.Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}, ReversePort: 10003}
	prev := spec.Plan{ManagedWG: spec.ManagedWGRoutes{"mesh": {
		"A": {Local: netip.MustParseAddr("10.23.0.1"), Version: 1, Allowed: map[string][]uint16{"x": {10003}}},
		"x": {Local: netip.MustParseAddr("10.23.0.2"), Version: 1, Allowed: map[string][]uint16{"A": {23007}}}}}}
	next := must(t, c, prev)
	if get(t, next, "x", 0).Tunnel.Endpoint != "10.23.0.1:10003" {
		t.Fatal(next)
	}
	tpl.Policy = nil
	tpl.Paths[0].Hops = []string{"x"}
	next = must(t, c, prev)
	if get(t, next, "A", 10001).FXP.Endpoint != "10.23.0.2:23007" {
		t.Fatal(next)
	}
	delete(prev.ManagedWG["mesh"]["x"].Allowed, "A")
	if _, err := Build(c, prev); err == nil {
		t.Fatal("allowed missing adjacency")
	}
}
