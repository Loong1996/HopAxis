package planner

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestManagedNATQuotaAndDynamic(t *testing.T) {
	for _, driver := range []string{"nftables-managed", "iptables-managed"} {
		c := direct()
		c.Templates[0].Driver = driver
		c.Templates[0].Meter = true
		c.Services[0].DownMbps = 12
		c.Services[0].Limits = &spec.ServiceLimits{MaxConnections: 10, MaxIPs: 4}
		c.Services[0].SharedQuota = &spec.SharedQuota{QuotaBytes: 1 << 27, Epoch: "one"}
		c.Nodes[0].Limits = &spec.NodeLimits{Dynamic: &spec.DynamicLimit{TriggerMbps: 80, LimitMbps: 60, ReleaseMbps: 40, TriggerSeconds: 60, ReleaseSeconds: 180}}
		reject(t, c, "具体的 IPv4")
		c.Nodes[0].Bind = "192.0.2.4"
		p := must(t, c)
		l := p.Listeners[0]
		if l.Driver != driver || l.Limits.MaxIPs != 4 || len(l.Shared) != 1 || l.NodeLimits.Dynamic.TriggerMbps != 80 || l.DownMbps != 12 {
			t.Fatal(l)
		}
		c.Templates[0].Paths[0].Hops = []string{"a"}
		reject(t, c, "直连")
	}
}
