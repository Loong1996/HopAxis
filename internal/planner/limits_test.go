package planner

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestLimitsAreOnlyAssignedToTheirEntries(t *testing.T) {
	c := south()
	p := must(t, c)
	c.Nodes[0].Limits = &spec.NodeLimits{Dynamic: &spec.DynamicLimit{TriggerMbps: 80, LimitMbps: 60, ReleaseMbps: 40, TriggerSeconds: 60, ReleaseSeconds: 180}}
	c.Services[0].Limits = &spec.ServiceLimits{QuotaBytes: 100000, Direction: "total", Reset: "daily", MaxIPs: 5}
	q := must(t, c, p)
	for _, l := range q.Listeners {
		if l.Role == "transit" && l.Limits != nil {
			t.Fatal("shared transit has quota")
		}
		if l.Role == "entry" && l.Limits == nil {
			t.Fatal("missing entry limit")
		}
		if (l.NodeID == "A") != (l.NodeLimits != nil) {
			t.Fatal("misassigned node")
		}
	}
	if len(q.Order) != 3 {
		t.Fatalf("expected only three changed entries: %+v", q.Order)
	}
	c.Services[0].Limits.Direction = "invalid"
	reject(t, c, "方向")
	c.Services[0].Limits.Direction = "max"
	c.Nodes[0].Limits.Dynamic.ReleaseMbps = 61
	reject(t, c, "解除")
}
