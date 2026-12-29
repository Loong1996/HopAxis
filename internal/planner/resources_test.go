package planner

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestDirectionalAddressesAndResources(t *testing.T) {
	c := south()
	c.Nodes[3].ReachableFrom = map[string]string{"A": "192.168.20.3", "B": "ix-b.local"}
	c.Destinations = []spec.Destination{{ID: "hk", Name: "香港", Target: "HK.EXAMPLE.NET:8443"}}
	c.Services[0].DestinationID = "hk"
	before := must(t, c)
	if get(t, before, "A", 10001).Target != "192.168.20.3:23007" || get(t, before, "B", 10001).Target != "ix-b.local:23007" || get(t, before, "x", 23007).Target != "hk.example.net:8443" {
		t.Fatal(before)
	}
	if c.Services[0].Target == "hk.example.net:8443" {
		t.Fatal("mutated input")
	}
	c.Services[0].RestartToken = "restart"
	next := must(t, c, before)
	if len(next.Order) != 3 || get(t, next, "x", 23007).RestartToken != "" {
		t.Fatal(next)
	}
	r, err := InspectPool(c, next, "x", "both")
	if err != nil || r.Total != 3 || r.Shared != 1 || r.Used != 1 || r.Free != 1 || r.Excluded != 1 {
		t.Fatal(r, err)
	}
	c.Destinations = nil
	if _, e := Build(c, before); e == nil {
		t.Error("deleted used destination")
	}
}
