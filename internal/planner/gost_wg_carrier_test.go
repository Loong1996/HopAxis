package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestGOSTWGCarrierIsolation(t *testing.T) {
	for _, mode := range []string{"tcp", "mux-tcp"} {
		t.Run(mode, func(t *testing.T) {
			c := privateCatalog()
			c.Templates[0].Carrier = mode
			c.Nodes[3].Pool, c.Nodes[4].Pool = "23007-23010", "35001-35004"
			other := c.Services[0]
			other.ID, other.Port, other.Target = "second", 10002, "other.test:443"
			other.Targets = &spec.TargetPool{Strategy: "round_robin", Addresses: []string{other.Target, "backup.test:443"}}
			c.Services = append(c.Services, other)
			p := must(t, c)
			if len(p.Listeners) != 12 {
				t.Fatal("expected 4 entries and 8 dedicated exit listeners", len(p.Listeners))
			}
			seen := map[string]bool{}
			for _, l := range p.Listeners {
				if l.Tunnel.Carrier != mode || l.Tunnel.HasCredentials() || l.WireGuard != "mesh" {
					t.Fatal("missing carrier or incorrect credentials")
				}
				if l.Role != "transit" {
					continue
				}
				if len(l.Allow) != 1 {
					t.Fatal("aggregated sources", l.Allow)
				}
				var name string
				switch {
				case slices.Equal(l.Tunnel.Targets, []string{"hk.example.org:443"}):
					name = "first"
				case slices.Equal(l.Tunnel.Targets, []string{"backup.test:443", "other.test:443"}):
					name = "second"
				default:
					t.Fatal("cross-service destination grants", l.Tunnel.Targets)
				}
				id := name + l.Allow[0] + l.NodeID
				if seen[id] {
					t.Fatal("duplicate private route", id)
				}
				seen[id] = true
			}
			if q := must(t, c, p); len(q.Changes) != 0 || len(q.Order) != 0 {
				t.Fatal("unchanged route recreated", q.Changes)
			}
			c.Nodes[3].Pool = "23007-23009"
			reject(t, c, "无可用")
		})
	}
}

func TestGOSTWGCarrierRequiresManagedDirectExits(t *testing.T) {
	for _, mode := range []string{"tcp", "mux-tcp"} {
		c := privateCatalog()
		tpl := &c.Templates[0]
		tpl.Carrier = mode
		tpl.Paths = tpl.Paths[:1]
		tpl.WireGuard = ""
		reject(t, c, "受管 WireGuard")
		tpl.WireGuard = "mesh"
		tpl.Paths[0].Hops = []string{"C"}
		reject(t, c, "直达自管出口")
		tpl.Policy = nil
		tpl.Paths[0].Hops = []string{"C", "x"}
		reject(t, c, "直达自管出口")
		tpl.Paths[0].Hops = []string{"x"}
		tpl.Paths[0].HopCandidates = [][]string{{"y"}}
		reject(t, c, "直达自管出口")
		tpl.Paths[0].HopCandidates = nil
		tpl.Paths[0].Mapping = "provider"
		reject(t, c, "商家映射")
		tpl.Paths[0].Mapping = ""
		tpl.Paths[0].Hops = nil
		reject(t, c, "未经过自管 GOST")
		tpl.Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}}
		reject(t, c, "正向 GOST")
		tpl.Policy = nil
		tpl.Paths[0].Hops = []string{"x"}
		tpl.Driver = "native"
		reject(t, c, "正向 GOST")
		tpl.Driver = "gost"
		c.Nodes[3].Address = "203.0.113.1"
		reject(t, c, "私网 IP")
	}
}
