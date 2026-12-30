package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFXPMultiPlan(t *testing.T) {
	for _, d := range []string{"fxp-v1", "fxp-v3", "fxp-v2udp"} {
		t.Run(d, func(t *testing.T) {
			c := multihopCatalog()
			// One entry, two mandatory hops and two independent exits.
			tpl := &c.Templates[0]
			tpl.Paths = tpl.Paths[:1]
			tpl.Driver = d
			tpl.Protocol = "both"
			for i := range c.Nodes {
				c.Nodes[i].Pool = "21000-21100"
				c.Nodes[i].NAT = nil
			}
			c.Nodes[0].Pool = "10001-10010"
			c.Nodes[0].Excluded = nil
			c.Nodes[3].Excluded = nil
			if d == "fxp-v3" {
				on := true
				tpl.FXPV3Options = &spec.FXPV3Options{ServerName: "edge.test", Multiplex: &on}
			}
			plan := must(t, c)
			if len(plan.Routes) != 1 || len(plan.Routes[0].Exits) != 2 {
				t.Fatal(plan.Routes)
			}
			find := func(id string) spec.Listener {
				n := slices.IndexFunc(plan.Listeners, func(l spec.Listener) bool { return id == l.ID })
				if n < 0 {
					t.Fatal("missing", id)
				}
				return plan.Listeners[n]
			}
			r := plan.Routes[0]
			entry := find(r.ListenerIDs[0])
			if entry.FXP == nil || len(entry.FXPAlternates) != 1 || entry.FXPRouteCapability() == "" {
				t.Fatal("missing routes", entry)
			}
			for i, v := range []*spec.FXPLink{entry.FXP, &entry.FXPAlternates[0]} {
				branch := r.Exits[i]
				if len(branch.ListenerIDs) != 4 || len(branch.Via) != 3 || v.Protocol != "both" || v.Endpoint != branch.Via[0] || v.LinkID != branch.ListenerIDs[3] || v.Next != branch.ListenerIDs[1] {
					t.Fatal(v, branch)
				}
				x := find(v.LinkID)
				if x.FXP == nil || !x.FXP.Routed || x.FXP.V3Options.Scope() != tpl.FXPV3Options.Scope() || v.V3Options.Scope() != tpl.FXPV3Options.Scope() {
					t.Fatal("inconsistent exit", v, x)
				}
				for _, hop := range branch.ListenerIDs[1:3] {
					mid := find(hop)
					if mid.FXP != nil || mid.Driver != "native" || mid.Protocol != x.Protocol || mid.Target == c.Services[0].Target {
						t.Fatal("incorrectly privileged relay", mid)
					}
				}
			}
			repeat := must(t, c, plan)
			if len(repeat.Changes) > 0 {
				t.Fatal(repeat.Changes)
			}
			if d == "fxp-v3" {
				tpl.FXPV3Options.ServerName = "other.test"
				if entry.FXP.V3Options.ServerName != "edge.test" {
					t.Fatal("assignment alias")
				}
				reload := must(t, c, plan)
				if len(reload.Changes) == 0 {
					t.Fatal("metadata edit ignored")
				}
			}
			tpl.Policy = nil
			fixed := must(t, c)
			if len(fixed.Routes[0].Exits) != 1 || len(fixed.Routes[0].ListenerIDs) != 3 {
				t.Fatal("invalid fixed chain")
			}
		})
	}
}
