package planner

import (
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNICLimitPlanning(t *testing.T) {
	c := south()
	base := must(t, c)
	d := spec.DynamicLimit{Interface: "eth0", Direction: "max", TriggerMbps: 100, LimitMbps: 80, ReleaseMbps: 60, TriggerSeconds: 2, ReleaseSeconds: 3, BurstMS: 10, StepMbps: 5}
	c.Nodes[0].Limits = &spec.NodeLimits{Dynamic: &d}
	first := must(t, c, base)
	for _, l := range first.Listeners {
		if l.NodeLimits.UsesNIC() != (l.NodeID == "A") {
			t.Fatal("unexpected assignment", l)
		}
	}
	d.Interface = "eth1"
	next := must(t, c, first)
	a, b := get(t, first, "A", 10001), get(t, next, "A", 10001)
	if a.NodeLimits.Dynamic.Interface != "eth0" || b.NodeLimits.Dynamic.Interface != "eth1" || a.ID != b.ID || len(next.Order) != 1 || next.Order[0] != "A" {
		t.Fatalf("changed feedback selection modified prior plan, lost port or did not deploy: %+v", next)
	}
	for _, tc := range []struct {
		why    string
		change func(*spec.DynamicLimit)
	}{
		{"网卡", func(d *spec.DynamicLimit) { d.Interface = "lo" }},
		{"网卡", func(d *spec.DynamicLimit) { d.Interface = "eth0,eth1" }},
		{"网卡", func(d *spec.DynamicLimit) { d.Interface = "" }},
		{"方向", func(d *spec.DynamicLimit) { d.Direction = "upload" }},
		{"突发", func(d *spec.DynamicLimit) { d.BurstMS = 101 }},
		{"突发", func(d *spec.DynamicLimit) { d.BurstMS = -1 }},
		{"调节量", func(d *spec.DynamicLimit) { d.StepMbps = 21 }},
		{"调节量", func(d *spec.DynamicLimit) { d.StepMbps = -1 }},
	} {
		bad := d
		tc.change(&bad)
		c.Nodes[0].Limits.Dynamic = &bad
		reject(t, c, tc.why)
	}
}
