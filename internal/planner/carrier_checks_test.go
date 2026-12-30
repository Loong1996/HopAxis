package planner

import (
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestCarrierPrivatePlans(t *testing.T) {
	for _, row := range []struct {
		driver      string
		count       int
		wg, reverse bool
	}{
		{"gost", 2, false, false}, {"gost", 4, false, false}, {"gost", 2, true, false}, {"gost", 2, true, true}, {"gost", 2, false, true},
		{"fxp-v2udp", 4, false, false}, {"fxp-v2udp", 2, false, false}, {"nginx", 2, false, false},
	} {
		p := spec.CarrierPath{Template: "t", Driver: row.driver, Reverse: row.reverse, Protocol: "both", Sink: 34111}
		if row.driver == "nginx" {
			p.Stream = "stream1"
		}
		for i := 0; i < row.count; i++ {
			ip := fmt.Sprintf("127.0.0.%d", 2+i)
			if row.wg {
				p.WireGuard = "net"
				ip = fmt.Sprintf("10.88.0.%d", 1+i)
			}
			p.Nodes = append(p.Nodes, spec.CarrierPoint{ID: fmt.Sprintf("n%d", i), Bind: ip, Address: ip, Source: ip, Port: 31333 + i})
		}
		for _, proto := range []string{"tcp", "udp"} {
			plan, e := CarrierPlan(p, "run", proto, 0)
			if e != nil {
				t.Errorf("%v %s: %v", row, proto, e)
				continue
			}
			if l := CarrierListeners(plan, "n0"); len(l) == 0 || l[0].Meter {
				t.Fatal("missing isolated runtime")
			}
		}
	}
}
