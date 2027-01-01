package control

import (
	"database/sql"
	"errors"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Preserve both representations. GOST and Stream may share the prefix.
// An FXP branch may provide its own complete chain, including the first hop.
func diagnosisPaths(r spec.Route, listeners map[string]spec.Listener) []spec.Route {
	base := append([]spec.RelayBranch{{ListenerIDs: r.ListenerIDs, Via: r.Via, Exits: r.Exits}}, r.RelayPaths...)
	var out []spec.Route
	for _, path := range base {
		n := len(path.ListenerIDs)
		if n < 1 || len(path.Via) < n-1 {
			continue
		}
		v := r
		v.ListenerIDs = path.ListenerIDs
		v.Via = path.Via
		v.Exits = nil
		v.RelayPaths = nil
		exits := path.Exits
		if stream := listeners[path.ListenerIDs[0]].Stream; len(exits) == 0 && stream != nil {
			exits = stream.Branches
		}
		if len(exits) == 0 {
			out = append(out, v)
			continue
		}
		for _, exit := range exits {
			if exit.Mapping != "" {
				continue
			}
			if n == 1 && len(path.Exits) > 1 && listeners[exit.ListenerID].NodeID != "" {
				v.ListenerIDs = []string{path.ListenerIDs[0], exit.ListenerID}
				v.Via = []string{exit.Endpoint}
				out = append(out, v)
				continue
			}
			if n < 2 || exit.ListenerID == "" || listeners[exit.ListenerID].NodeID == "" {
				continue
			}
			if len(exit.ListenerIDs) > 0 {
				if len(exit.ListenerIDs) != n || len(exit.Via) != n-1 || exit.ListenerIDs[0] != path.ListenerIDs[0] || exit.ListenerIDs[n-1] != exit.ListenerID {
					continue
				}
				v.ListenerIDs = exit.ListenerIDs
				v.Via = exit.Via
			} else {
				v.ListenerIDs = slices.Clone(path.ListenerIDs)
				v.Via = slices.Clone(path.Via)
				v.ListenerIDs[n-1], v.Via[n-2] = exit.ListenerID, exit.Endpoint
			}
			out = append(out, v)
		}
	}
	return out
}
func healthEnqueue(tx *sql.Tx, s *Server, jobs map[string][]healthJob) error {
	if len(jobs) > 24 {
		return problem(409, "本次涉及入口较多，请联系管理员分段核对")
	}
	for node, rows := range jobs {
		if s.carrierMember(node) {
			return problem(409, "该主机正处理其他任务，请稍后重试")
		}
		b, e := readHealth(tx, node)
		if e != nil {
			return e
		}
		if len(b.Queue)+len(rows) > 32 {
			return problem(429, "本机检测队列已满，请稍后再试")
		}
		b.Queue = append(b.Queue, rows...)
		if e := b.save(tx, s, node); e != nil {
			return e
		}
		if e := healthRemember(tx, node, true); e != nil {
			return e
		}
		persist.Notify(tx, "task", node)
	}
	return nil
}

// Fixed destinations come from the operator catalog. Custom destinations
// require both the current grant and the policy committed with the rule.
// A changed address set must be deployed before a name can be checked.
func diagnosisDestination(rec selfRecord, v spec.Service, target string) bool {
	if v.DestinationID != "" {
		ap, err := netip.ParseAddrPort(target)
		return err == nil && ap.Port() != 0 && spec.HealthIP(ap.Addr().String())
	}
	if v.Self == nil || !v.Self.Policy.DiagnosisTarget(target) {
		return false
	}
	p, err := rec.source(selfSourceID(v)).Grant.policy(v.TemplateID)
	if err != nil || !p.DiagnosisTarget(target) {
		return false
	}
	return slices.Equal(p.Ranges, v.Self.Policy.Ranges) && slices.Equal(p.Narrow, v.Self.Policy.Narrow)
}

func (s *Server) prepareDiagnosis(tx *sql.Tx, cur snapshot, account string, v spec.Service, binding string) (customerDiagnosis, error) {
	now := time.Now().Unix()
	d := customerDiagnosis{ID: identity.Random(), Account: account, Service: v.ID, Binding: binding, At: now, Expires: now + 90}
	listeners := map[string]spec.Listener{}
	for _, l := range cur.Plan.Listeners {
		listeners[l.ID] = l
	}
	nodes := map[string]spec.NodeStatus{}
	replies, e := stateNodes(tx, cur.Catalog.Nodes)
	if e != nil {
		return d, e
	}
	for _, node := range replies {
		nodes[node.ID] = node
	}
	visible, e := publishedRoutes(tx, cur)
	if e != nil {
		return d, e
	}
	blocked, e := entryBlocked(tx, time.Now())
	if e != nil {
		return d, e
	}
	protected, e := s.healthProtected(tx)
	if e != nil {
		return d, e
	}
	rec, e := selfLoad(tx, account)
	if e != nil {
		return d, e
	}
	jobs := map[string][]healthJob{}
	seen := map[[4]string]bool{}
	add := func(step diagnosisStep, l spec.Listener, next, target string, excluded bool) error {
		if len(d.Steps) >= 48 {
			return problem(409, "本次检测区段过多，请联系管理员分段核对")
		}
		ref := [4]string{l.ID, step.Role, next, target}
		if seen[ref] {
			return nil
		}
		seen[ref] = true
		step.Method = l.HealthMethod(step.Role)
		step.State = "queued"
		st := nodes[l.NodeID]
		binding := spec.HealthBinding{Listener: l.ID, Service: v.ID, Next: next, Role: step.Role}
		switch {
		case step.Role == "final" && !diagnosisDestination(rec, v, target):
			step.State, step.Code = "unavailable", "target_grant"
		case excluded:
			step.State, step.Code = "unavailable", "paused"
		case !st.Online || st.Diverged:
			step.State, step.Code = "unavailable", "offline"
		case st.Error != "":
			step.State, step.Code = "unavailable", "listener"
		case !slices.Contains(st.Drivers, spec.HealthFeature) || !l.HealthEndpointAllowed(binding, target):
			step.State, step.Code = "unavailable", "unsupported"
		default:
			a, _, e := heartbeatAssignment(tx, l.NodeID, healthNever)
			if e != nil {
				return e
			}
			if a.Generation == 0 || a.Operation == "" {
				step.State, step.Code = "unavailable", "listener"
				break
			}
			binding.Operation, binding.Generation = a.Operation, a.Generation
			task := spec.HealthTask{ID: identity.Random(), Scope: "rule", Binding: &binding, TimeoutMS: 2200, Expires: d.Expires, Endpoint: spec.HealthEndpoint{Kind: step.Method, Target: target}}
			if step.Role == "final" {
				task.Protected = protected
			}
			j := healthJob{Task: task, Account: account, Group: d.ID, Index: len(d.Steps), Binding: d.Binding}
			jobs[l.NodeID] = append(jobs[l.NodeID], j)
		}
		d.Steps = append(d.Steps, step)
		return nil
	}
	entry := 0
	targets := []string{v.Target}
	if v.Targets != nil {
		targets = v.Targets.Addresses
	}
	for _, r := range visible {
		if r.ServiceID != v.ID || len(r.ListenerIDs) == 0 {
			continue
		}
		entry++
		if e := add(diagnosisStep{Entry: entry, Role: "entry", Index: 1}, listeners[r.ListenerIDs[0]], "", "", false); e != nil {
			return d, e
		}
		paths := diagnosisPaths(r, listeners)
		for index, path := range paths {
			branch := 0
			if len(paths) > 1 {
				branch = index + 1
			}
			for i, id := range path.ListenerIDs {
				l := listeners[id]
				step := diagnosisStep{Entry: entry, Branch: branch, Index: i + 1}
				if i+1 < len(path.ListenerIDs) {
					next := path.ListenerIDs[i+1]
					target := path.Via[i]
					step.Role = "link"
					paused := len(paths) > 1 && blocked[listeners[next].NodeID] != nil && blocked[listeners[next].NodeID].Excluded
					if e := add(step, l, next, target, paused); e != nil {
						return d, e
					}
					continue
				}
				step.Role = "final"
				paused := len(paths) > 1 && blocked[l.NodeID] != nil && blocked[l.NodeID].Excluded
				for k, t := range targets {
					step.Target = k + 1
					if e := add(step, l, "", t, paused); e != nil {
						return d, e
					}
				}
			}
		}
	}
	if len(d.Steps) == 0 {
		return d, problem(409, "本规则尚无可检测的已生效路径")
	}
	if e = d.save(tx); e != nil {
		return d, e
	}
	if e = healthEnqueue(tx, s, jobs); e != nil {
		return d, e
	}
	return d, nil
}

func admitDiagnosis(s *Server, tx *sql.Tx, node string, j healthJob, _ *healthBook) (bool, error) {
	b := j.Task.Binding
	if b == nil || !s.appEnabled("commerce") || j.Account == "" {
		return false, nil
	}
	var d customerDiagnosis
	if e := persist.Load(tx, diagnosisKey(j.Group), &d); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return false, nil
		}
		return false, e
	}
	if d.Account != j.Account || d.Service != b.Service || d.Binding != j.Binding || j.Index < 0 || j.Index >= len(d.Steps) || d.Steps[j.Index].Role != b.Role {
		return false, nil
	}
	cur, v, binding, e := diagnosisRule(tx, j.Account, d.Service)
	if e != nil || binding != d.Binding {
		return false, nil
	}
	if b.Role == "final" && v.Target != j.Task.Endpoint.Target && (v.Targets == nil || !slices.Contains(v.Targets.Addresses, j.Task.Endpoint.Target)) {
		return false, nil
	}
	if b.Role == "final" {
		rec, e := selfLoad(tx, j.Account)
		if e != nil {
			return false, e
		}
		if !diagnosisDestination(rec, v, j.Task.Endpoint.Target) {
			return false, nil
		}
	}
	if b.Role == "entry" {
		visible, e := publishedRoutes(tx, cur)
		if e != nil {
			return false, e
		}
		if !slices.ContainsFunc(visible, func(r spec.Route) bool { return r.ServiceID == d.Service && r.Entry == node }) {
			return false, nil
		}
	}
	return slices.ContainsFunc(cur.Plan.Listeners, func(l spec.Listener) bool {
		return l.NodeID == node && l.HealthEndpointAllowed(*b, j.Task.Endpoint.Target)
	}), nil
}
func init() {
	healthHandlers["rule"] = healthHandler{admit: admitDiagnosis, result: func(_ *Server, tx *sql.Tx, _ string, j healthJob, r spec.HealthResult, _ *healthBook) error {
		return diagnosisProgress(tx, j, r)
	}}
}
