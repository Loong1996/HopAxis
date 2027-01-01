package control

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only the admin console receives installation information. The public SDK
// preview remains unchanged and cannot authorize software installation.
type consolePreview struct {
	spec.Preview
	Requirements []spec.KernelRequirement `json:"kernel_requirements,omitempty"`
}

func (s *Server) browserPreview(r *http.Request, p principal, base int64, c spec.Catalog, rollback *int64) (any, error) {
	if p.scope != "admin" && rollback == nil {
		if err := restoreSelfMetadata(s.db, base, &c); err != nil {
			return nil, err
		}
	}
	out, err := s.preview(p.actor, base, c, rollback)
	if err != nil || p.scope != "admin" || p.staff != nil {
		publicSelfPlan(&out.Plan)
		return out, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.plans[out.ID]
	if !ok {
		return nil, problem(409, "请重新预览配置")
	}
	delete(s.plans, out.ID)
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	if cur.Revision != item.base {
		return nil, problem(409, "配置已有更新，请刷新后重新预览")
	}
	item.session = sshSession(r)
	if !time.Now().Before(s.sessions[item.session]) {
		return nil, problem(401, "登录已过期")
	}
	scope := kernelScope(cur, item.next)
	requirements, err := s.kernelRequirements(s.db, scope)
	if err != nil {
		return nil, err
	}
	item.kernelProof, err = kernelProof(s.db, scope)
	if err != nil {
		return nil, err
	}
	s.plans[out.ID] = item
	return consolePreview{Preview: out, Requirements: requirements}, nil
}

// Inspect the complete paths affected by this draft, including reused IX
// listeners, candidate branches and managed exits. Unrelated offline paths
// should not prompt installations or block this change.
func kernelScope(before, after snapshot) spec.Plan {
	old := make(map[string]spec.Listener, len(before.Plan.Listeners))
	for _, l := range before.Plan.Listeners {
		old[l.ID] = l
	}
	changed := map[string]bool{}
	used := map[string]bool{}
	for _, l := range after.Plan.Listeners {
		prior, ok := old[l.ID]
		if !ok || !reflect.DeepEqual(prior, l) {
			changed[l.ID] = true
			used[l.ID] = true
		}
	}
	for _, r := range after.Plan.Routes {
		if len(changed) == 0 {
			break
		}
		ids := map[string]bool{}
		memberListeners(r, ids)
		for id := range ids {
			if changed[id] {
				memberListeners(r, used)
				break
			}
		}
	}
	var scope spec.Plan
	type pair struct{ node, driver string }
	seen := map[pair]bool{}
	add := func(l spec.Listener) {
		k := pair{l.NodeID, spec.ListenerKernel(l)}
		if l.NodeID != "" && !seen[k] {
			seen[k] = true
			scope.Listeners = append(scope.Listeners, l)
		}
	}
	for _, l := range after.Plan.Listeners {
		if used[l.ID] {
			add(l)
		}
	}
	// Templates have no listeners until a service is enabled. Include their
	// resolved managed nodes, never the target hostname or a merchant mapping.
	prior := map[string]spec.Template{}
	for _, t := range before.Catalog.Templates {
		prior[t.ID] = t
	}
	for _, t := range after.Catalog.Templates {
		if old, ok := prior[t.ID]; ok && reflect.DeepEqual(t, old) {
			continue
		}
		for _, path := range t.Paths {
			worker := spec.Listener{Driver: t.Driver}
			if t.Driver == "gost" && (t.Policy != nil || len(path.Hops) > 0 || len(path.HopCandidates) > 0) {
				worker.Tunnel = &spec.Tunnel{}
			}
			host := func(id string) { worker.NodeID = id; add(worker) }
			host(path.Entry)
			for _, id := range path.Hops {
				host(id)
			}
			for _, branch := range path.HopCandidates {
				for _, id := range branch {
					host(id)
				}
			}
			if t.Policy != nil {
				for _, id := range t.Policy.Exits {
					if !strings.HasPrefix(id, "@") {
						host(id)
					}
				}
			}
		}
	}
	return scope
}

// Bind a browser confirmation to identities, binary versions, effective
// capabilities and local grants, not heartbeat times or changing load.
func kernelProof(db persist.DB, scope spec.Plan) (string, error) {
	if len(scope.Listeners) == 0 {
		return "", nil
	}
	byNode := map[string][]string{}
	for _, l := range scope.Listeners {
		byNode[l.NodeID] = append(byNode[l.NodeID], spec.ListenerKernel(l))
	}
	values := map[string]any{}
	for id, drivers := range byNode {
		st, e := status(db, id)
		if e != nil {
			return "", e
		}
		key := ""
		if st.Enrolled {
			key, e = kernelIdentity(db, id)
			if e != nil {
				return "", e
			}
		}
		// The first heartbeat negotiates optional inventory reporting. A later
		// inventory, or an unrelated plugin flag, must not invalidate a Native
		// or built-in Relay job. Check transport features again in required().
		selected := make(map[string]bool, len(drivers))
		external := false
		for _, driver := range drivers {
			selected[driver] = slices.Contains(st.Drivers, driver)
			external = external || (driver != "native" && driver != "gost-relay")
		}
		fields := []any{st.Version, key, selected}
		if external && slices.Contains(st.Drivers, spec.KernelFeature) {
			var snap kernelSnapshot
			if e := loadKernelData(db, kernelSnapshotKey(id), &snap); e != nil {
				return "", e
			}
			v := snap.Inventory
			fields = append(fields, snap.Identity, v.OS, v.Arch, v.Manifest, v.Offline, v.Allowed)
			slices.Sort(drivers)
			for _, driver := range slices.Compact(drivers) {
				if driver == "native" || driver == "gost-relay" {
					continue
				}
				if item, ok := v.Find(driver); ok {
					fields = append(fields, []any{driver, item.State, item.Digest, item.Version, item.Latest, item.Managed, item.Path})
				}
			}
		}
		values[id] = fields
	}
	return packageHash(values), nil
}

func verifyConsolePlan(db persist.DB, cur snapshot, p preview, session string) error {
	if p.memberKernels != nil {
		return p.memberKernels.check(db)
	}
	if p.session == "" {
		return nil
	}
	if session == "" || p.session != session {
		return problem(409, "管理员会话已变化，请重新预览")
	}
	if p.kernelProof == "" {
		return nil
	}
	proof, e := kernelProof(db, kernelScope(cur, p.next))
	if e != nil {
		return e
	}
	if !strings.EqualFold(proof, p.kernelProof) {
		return problem(409, "节点身份、内核版本或维护授权已变化，请重新预览")
	}
	return nil
}
