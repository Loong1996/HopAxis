package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSelfProtectionFollowsTopology(t *testing.T) {
	policy := &spec.SelfDialPolicy{Public: true, Ports: []spec.SelfPortRange{{First: 443, Last: 443}}, Domains: []string{"customer.test"}, Protected: []string{"management.example.test"}}
	c := spec.Catalog{Services: []spec.Service{{ID: "ss-one", Target: "45.244.171.3:443", Self: &spec.SelfRule{Policy: policy}}}}
	p := spec.Plan{Listeners: []spec.Listener{{ID: "entry"}}, Routes: []spec.Route{{ServiceID: "ss-one", ListenerIDs: []string{"entry"}}}}
	if err := applySelfDestinations(c, &p); err != nil {
		t.Fatal(err)
	}
	c.Nodes = []spec.Node{{ID: "new", Address: "::ffff:45.244.171.3"}}
	if err := applySelfDestinations(c, &p); err == nil {
		t.Fatal("new management address accepted as customer target")
	}
	c.Services[0].Target = "first.customer.test:443"
	if err := applySelfDestinations(c, &p); err != nil {
		t.Fatal(err)
	}
	enforced := p.Listeners[0].SelfTargets
	if enforced.CheckAddress("45.244.171.3:443") == nil || !slices.Contains(enforced.Protected, "management.example.test") || len(policy.Protected) != 1 {
		t.Fatal("new protection not pushed to egress or grant mutated")
	}
	c.Services[0].Targets = &spec.TargetPool{Addresses: []string{"first.customer.test:443", "45.244.171.3:443"}}
	if err := applySelfDestinations(c, &p); err == nil {
		t.Fatal("new endpoint accepted as alternate")
	}
}
