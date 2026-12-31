package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIXNumericKeepsLiteralAndAddsVerifiedPeer(t *testing.T) {
	c := south()
	c.Templates[0].Paths = c.Templates[0].Paths[1:2]
	links := AutomaticIX(c)
	if len(links) != 1 {
		t.Fatal("numeric upstream didn't opt into authenticated verification", links)
	}
	for k, e := range links {
		if e.From != "B" || e.To != "x" {
			t.Fatal(e)
		}
		old := spec.Plan{IXSources: map[string][]string{k: {"198.51.100.8"}}}
		if got := get(t, must(t, c, old), "x", 23007).Allow; !slices.Equal(got, []string{"192.0.2.11/32", "198.51.100.8/32"}) {
			t.Fatal(got)
		}
		c.Nodes[1].EgressIP = "192.0.2.1"
		if got := get(t, must(t, c, old), "x", 23007).Allow; !slices.Equal(got, []string{"192.0.2.1/32"}) {
			t.Fatal(got)
		}
	}
}

func TestIXDedicatedPortAndNATMapping(t *testing.T) {
	c := south()
	c.Nodes[3].IXProbePort = 23007
	c.Nodes[3].NAT = []spec.PortMap{{Port: 23007, External: 31007}}
	p := must(t, c)
	if a, b := IXProbePort(c.Nodes[3], p, "tcp", 0); a != 23007 || b != 31007 {
		t.Fatal(a, b)
	}
	for _, l := range p.Listeners {
		if l.NodeID == "x" && l.Port == 23007 {
			t.Fatal("reserved port used by traffic")
		}
	}
	for _, bad := range []int{-1, 1023, 23001, 23002, 65536} {
		c.Nodes[3].IXProbePort = bad
		reject(t, c, "中转核验端口")
	}
}
