package control

import (
	"net"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The advertised NAT name, bound address, IX source and SSH host can all
// differ from the node's inventory address. No name is resolved here.
func selfRelayHosts(p managementPolicy) []string {
	var raw []string
	add := func(r spec.ManagementRelayRoute) {
		if u, e := url.Parse(r.Endpoint); e == nil {
			raw = append(raw, u.Hostname())
		}
		raw = append(raw, r.Listen, r.SSHAddress, r.Source)
	}
	for _, r := range p.Routes {
		add(r)
	}
	// The restricted SSH credential is still pending explicit removal.
	for _, c := range p.Cleanup {
		add(c.Route)
	}
	return planner.SelfProtectedHosts(spec.Catalog{}, raw...)
}

// A customer's grant is a host restriction across ports, not only a ban on
// the relay's current listening port. For an approved hostname, an allowed
// literal answer or canonical alias absent from the actual egress deny list
// is enough to make a newly proposed relay unsafe. No one-time DNS snapshot
// can establish safety for a future dial.
func selfRelayOverlap(hosts []string, p *spec.SelfDialPolicy, targets []string) bool {
	if p == nil || len(hosts) == 0 {
		return false
	}
	var seen map[int]bool
	for _, target := range targets {
		host, raw, e := net.SplitHostPort(target)
		if e != nil {
			return true
		}
		if _, found := slices.BinarySearch(hosts, host); found {
			return true
		}
		if _, e := netip.ParseAddr(host); e == nil {
			continue
		}
		port, e := strconv.Atoi(raw)
		if e != nil {
			return true
		}
		if seen[port] {
			continue
		}
		if seen == nil {
			seen = make(map[int]bool)
		}
		seen[port] = true
		for _, candidate := range hosts {
			if _, found := slices.BinarySearch(p.Protected, candidate); found {
				continue
			}
			if _, e := p.Destination(candidate, port); e == nil {
				return true
			}
		}
	}
	return false
}

func selfRelayPlanConflict(hosts []string, plan spec.Plan, previous *spec.Plan) bool {
	if len(hosts) == 0 {
		return false
	}
	var before map[string]spec.Listener
	if previous != nil {
		before = make(map[string]spec.Listener)
		for _, l := range previous.Listeners {
			if l.SelfTargets != nil {
				before[l.ID] = l
			}
		}
	}
	for _, l := range plan.Listeners {
		if l.SelfTargets == nil {
			continue
		}
		if old, ok := before[l.ID]; ok && reflect.DeepEqual(l, old) {
			continue
		}
		targets := []string{l.Target}
		if l.Tunnel != nil && len(l.Tunnel.Targets) > 0 {
			targets = l.Tunnel.Targets
		} else if l.Targets != nil {
			targets = l.Targets.Addresses
		}
		if selfRelayOverlap(hosts, l.SelfTargets, targets) {
			return true
		}
	}
	return false
}

// Both snapshots are live until the operation or its rollback has completed.
// In particular, pending removal is not proof of a stopped listener.
func guardSelfRelayCreation(db persist.DB, cur snapshot, r spec.ManagementRelayRoute) error {
	hosts := selfRelayHosts(managementPolicy{Routes: []spec.ManagementRelayRoute{r}})
	denied := problem(409, "管理中继地址与现有或待确认的自助目标冲突。请先更改或停用受影响的规则，等待回执后重试")
	if selfRelayPlanConflict(hosts, cur.Plan, nil) {
		return denied
	}
	d, e := active(db)
	if e != nil {
		return e
	}
	if d.Job.ID != "" && (selfRelayPlanConflict(hosts, d.Previous.Plan, nil) || selfRelayPlanConflict(hosts, d.Next.Plan, nil)) {
		return denied
	}
	return nil
}

func selfRelayConflictError() error {
	return problem(409, "目标与管理地址冲突或出口保护已变化，请调整目标后重新确认")
}

// Internal billing, renewal and policy recovery can re-enable a committed
// rule without passing through the interactive rule editor. Install the
// latest host restrictions on just those rules. Preserve the stored state
// and assignment until the new plan is acknowledged.
func refreshSelfRelayTargets(db persist.DB, c *spec.Catalog, selected func(spec.Service) bool) error {
	var hosts []string
	loaded := false
	for i, v := range c.Services {
		if v.Disabled || v.Self == nil || v.Self.Policy == nil || !selected(v) {
			continue
		}
		if !loaded {
			p, err := managementPolicies(db)
			if err != nil {
				return err
			}
			hosts = selfRelayHosts(p)
			if len(hosts) == 0 {
				return nil
			}
			loaded = true
		}
		targets := []string{v.Target}
		if v.Targets != nil {
			targets = v.Targets.Addresses
		}
		if !selfRelayOverlap(hosts, v.Self.Policy, targets) {
			continue
		}
		policy := *v.Self.Policy
		policy.Protected = append(slices.Clone(policy.Protected), hosts...)
		slices.Sort(policy.Protected)
		policy.Protected = slices.Compact(policy.Protected)
		if policy.Validate() != nil || slices.ContainsFunc(targets, func(target string) bool { return policy.CheckAddress(target) != nil }) {
			return selfRelayConflictError()
		}
		rule := selfCloneRule(v)
		rule.Policy = &policy
		c.Services[i].Self = rule
	}
	return nil
}
