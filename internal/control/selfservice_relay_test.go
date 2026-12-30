package control

import (
	"database/sql"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func selfRelayFixture(host string) spec.ManagementRelayRoute {
	return spec.ManagementRelayRoute{Node: "ix", Front: "a", Mode: "listen", Source: "192.0.2.7", Listen: "10.0.0.2:19181", Endpoint: "https://" + host + ":19181"}
}

func TestSelfManagementRelayApprovalAndInFlight(t *testing.T) {
	f := selfBatchSite(t)
	advertised := "45.244.171.3"
	route := selfRelayFixture(advertised)
	create := managementChange{Action: "create", Route: route}
	frontReady := func() {
		t.Helper()
		prior, e := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", "a")
		if e != nil && e != sql.ErrNoRows {
			t.Fatal(e)
		}
		_, err := f.exchange(f.peers["a"], spec.Report{Status: spec.NodeStatus{ID: "a", Revision: prior.Revision, Drivers: []string{
			"native", "limits-v1", spec.SelfTargetFeature, spec.SharedFeature, "transport-v1", spec.RestartFeature, spec.ManagementRelayFeature, spec.ManagementRelayFrontFeature}},
			Applied: prior.Generation, Operation: prior.Operation})
		settlementCheck(t, err)
	}
	frontReady()
	ticket := managementPreviewToken(t, f.admin, create, 200)
	pending := selfCommandAt(t, f, "create")
	pending.Source = "manual"
	pending.Template = selfHandle(f.user, "t", "tpl")
	pending.Protocol = "tcp"
	pending.Port = 21000
	pending.Name = "入站冲突"
	pending.TargetHost = advertised
	pending.TargetPort = 443
	pending.DestinationMode = "custom"
	inventoryPost(t, f.alice, "/portal/selfservice", pending, 200)
	// The catalog revision has not changed yet. Applying an earlier relay
	// preview still has to recheck the in-flight customer destination.
	blocked, _ := f.admin.call(t, "POST /management-relays/apply", ticket, 409)
	if !strings.Contains(string(blocked), "自助目标") {
		t.Fatal("wrong conflict reason", string(blocked))
	}
	if strings.Contains(string(blocked), f.user) || strings.Contains(string(blocked), advertised) {
		t.Fatal("target or account disclosed")
	}
	cur, _ := selfCurrent(t, f)
	if len(cur.Catalog.Services) != 0 {
		t.Fatal("prepared rather than committed service")
	}
	if guardSelfRelayCreation(f.db, cur, route) == nil {
		t.Fatal("pending target permitted")
	}
	settlementCheck(t, guardSelfRelayCreation(f.db, cur, selfRelayFixture("45.244.171.4")))
	// Reject the in-flight assignment and hold the rollback receipt.
	d, e := active(f.db)
	settlementCheck(t, e)
	node := d.Job.Nodes[d.Job.Completed]
	assign, e := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", node)
	settlementCheck(t, e)
	_, e = f.exchange(f.peers[node], spec.Report{Status: spec.NodeStatus{ID: node, Drivers: []string{"native", "limits-v1", spec.SelfTargetFeature}},
		Rejected: assign.Generation, Operation: assign.Operation})
	settlementCheck(t, e)
	d, e = active(f.db)
	settlementCheck(t, e)
	if d.Job.Status != "rolling_back" || guardSelfRelayCreation(f.db, cur, route) == nil {
		t.Fatal("rollback target released before receipt")
	}
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	settlementCheck(t, guardSelfRelayCreation(f.db, cur, route))
	// Start the same rule successfully, then request a stop. A pending stop
	// still leaves the old route valid on at least one Node.
	id := productCreate(t, f, manualSelfSource, 21000)
	frontReady()
	managementPreviewToken(t, f.admin, create, 409)
	stop := selfCommandAt(t, f, "stop")
	stop.ID = id
	inventoryPost(t, f.alice, "/portal/selfservice", stop, 200)
	cur, _ = selfCurrent(t, f)
	if guardSelfRelayCreation(f.db, cur, route) == nil {
		t.Fatal("pending stop released destination")
	}
	productAck(t, f)
	frontReady()
	view := managementApply(t, f.admin, create)
	if len(view.Routes) != 1 {
		t.Fatal("confirmed stop did not release destination")
	}
	resume := selfCommandAt(t, f, "start")
	resume.ID = id
	inventoryPost(t, f.alice, "/portal/selfservice", resume, 409)
	cur, _ = selfCurrent(t, f)
	if !cur.Catalog.Services[0].Disabled || len(cur.Plan.Listeners) != 0 {
		t.Fatal("conflicting listener restored")
	}
}

func TestSelfRelayTargetsAliasesAndReactivation(t *testing.T) {
	db := subscriptionGuardDB(t)
	addr := "45.244.171.3"
	policy := &spec.SelfDialPolicy{Domains: []string{"customer.test"}, Ranges: []netip.Prefix{netip.MustParsePrefix("45.244.171.0/24")}, Ports: []spec.SelfPortRange{{First: 443, Last: 443}}}
	domain := "a.customer.test:443"
	route := selfRelayFixture(addr)
	hosts := selfRelayHosts(managementPolicy{Routes: []spec.ManagementRelayRoute{route}})
	literal := "45.244.171.4:443"
	t.Run("single and alternate targets", func(t *testing.T) {
		for _, l := range []spec.Listener{
			{SelfTargets: policy, Target: addr + ":443"},
			{SelfTargets: policy, Target: literal, Targets: &spec.TargetPool{Addresses: []string{literal, addr + ":443"}}},
			{SelfTargets: policy, Tunnel: &spec.Tunnel{Targets: []string{literal, addr + ":443"}}},
			{SelfTargets: policy, Tunnel: &spec.Tunnel{Targets: []string{domain}}},
		} {
			if !selfRelayPlanConflict(hosts, spec.Plan{Listeners: []spec.Listener{l}}, nil) {
				t.Fatal("missed protected terminal")
			}
		}
		if selfRelayOverlap(hosts, policy, []string{literal}) || selfRelayOverlap(hosts, nil, []string{addr + ":443"}) {
			t.Fatal("unrelated literal or operator-owned service affected")
		}
	})
	t.Run("matching candidate only", func(t *testing.T) {
		if !selfRelayOverlap(hosts, policy, []string{domain}) {
			t.Fatal("possible allowed answer ignored")
		}
		fresh := *policy
		fresh.Protected = []string{addr}
		if selfRelayOverlap(hosts, &fresh, []string{domain}) {
			t.Fatal("existing per-dial restriction ignored")
		}
		fresh = *policy
		fresh.Narrow = []netip.Prefix{netip.MustParsePrefix("45.244.171.4/32")}
		if selfRelayOverlap(hosts, &fresh, []string{domain}) {
			t.Fatal("unrelated restricted domain blocked")
		}
		fresh = *policy
		fresh.Denied = []string{addr + ":443"}
		if selfRelayOverlap(hosts, &fresh, []string{domain}) {
			t.Fatal("denied candidate blocked a relay")
		}
		aliases := selfRelayHosts(managementPolicy{Routes: []spec.ManagementRelayRoute{selfRelayFixture("CONTROL.Customer.Test")}})
		if !selfRelayOverlap(aliases, policy, []string{domain}) || !selfRelayOverlap(aliases, policy, []string{"control.customer.test:443"}) {
			t.Fatal("canonical DNS alias not considered")
		}
		if selfRelayOverlap(selfRelayHosts(managementPolicy{Routes: []spec.ManagementRelayRoute{selfRelayFixture("not-a-customer.test")}}), policy, []string{domain}) {
			t.Fatal("unrelated domain blocked")
		}
		if !selfRelayOverlap(selfRelayHosts(managementPolicy{Cleanup: []managementCleanup{{Route: spec.ManagementRelayRoute{SSHAddress: addr + ":22"}}}}), policy, []string{literal, domain}) {
			t.Fatal("unconfirmed SSH removal exposed the host")
		}
	})
	t.Run("restore with a fresh per-dial policy", func(t *testing.T) {
		settlementCheck(t, persist.Save(db, managementPolicyKey, managementPolicy{Routes: []spec.ManagementRelayRoute{route}}))
		rule := &spec.SelfRule{Source: "manual", Mode: "custom", Policy: policy}
		c := spec.Catalog{Services: []spec.Service{{ID: "ss-one", Target: domain, Self: rule}, {ID: "ss-other", Target: literal, Self: rule}}}
		before := c.Services[1]
		selectOne := func(v spec.Service) bool { return v.ID == "ss-one" }
		settlementCheck(t, refreshSelfRelayTargets(db, &c, selectOne))
		assigned := c.Services[0].Self.Policy
		if assigned == policy || len(policy.Protected) != 0 || !slices.Contains(assigned.Protected, addr) || assigned.CheckAddress(addr+":443") == nil ||
			assigned.CheckAddress(literal) != nil || assigned.CheckAddress(domain) != nil || !reflect.DeepEqual(c.Services[1], before) {
			t.Fatal("rebound policy changed committed state, another customer, or allowed a protected answer")
		}
		old := spec.Plan{Listeners: []spec.Listener{{ID: "before", Target: domain, SelfTargets: policy}}}
		if guardManagementListeners(db, old) == nil {
			t.Fatal("stale restore draft allowed")
		}
		settlementCheck(t, guardManagementListeners(db, old, old))
		next := spec.Plan{Listeners: []spec.Listener{{ID: "after", Target: domain, SelfTargets: assigned}}}
		settlementCheck(t, guardManagementListeners(db, next))
		c.Services[0] = spec.Service{ID: "ss-one", Target: addr + ":443", Self: rule}
		if refreshSelfRelayTargets(db, &c, selectOne) == nil {
			t.Fatal("resumed a literal targeting the relay")
		}
	})
}
