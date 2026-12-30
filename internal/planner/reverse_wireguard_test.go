package planner

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestWireGuardReversePlan(t *testing.T) {
	c := exitsCatalog()
	v := &c.Templates[0]
	v.Paths = []spec.Path{{Entry: "A"}}
	v.WireGuard = "private"
	v.Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}, ReverseAddress: "10.21.0.1", ReversePort: 10003}
	p := must(t, c)
	if get(t, p, "A", 10003).WireGuard != "private" || get(t, p, "x", 0).Tunnel.Endpoint != "10.21.0.1:10003" || get(t, p, "A", 10001).Target != "hk.example.org:443" {
		t.Fatal("reverse WG plan", p)
	}
	v.Policy.ReverseAddress = "example.test"
	if _, e := Build(c, spec.Plan{}); e == nil {
		t.Fatal("nonprivate WG endpoint")
	}
	v.Policy.ReverseAddress = "10.21.0.1"
	v.Policy.ReversePort = 10001
	if _, e := Build(c, spec.Plan{}); e == nil {
		t.Fatal("conflicting port")
	}
}
