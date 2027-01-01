package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// An override is scoped to one template and one new member. The controller
// supplies the entry and builds everything else from the committed catalog.
type memberInput struct {
	Node  string                `json:"node"`
	Paths map[string]*spec.Path `json:"paths,omitempty"`
}

func memberHash(v any) string {
	b, _ := json.Marshal(v) // Only validated JSON catalog values.
	return identity.Hash(string(b))
}

type memberRefs struct {
	nodes, mappings map[string]bool
}

func (r memberRefs) path(p spec.Path) {
	r.nodes[p.Entry] = true
	for _, id := range p.Hops {
		r.nodes[id] = true
	}
	for _, candidates := range p.HopCandidates {
		for _, id := range candidates {
			r.nodes[id] = true
		}
	}
	if p.Mapping != "" {
		r.mappings[p.Mapping] = true
	}
}

func (r memberRefs) digest(c spec.Catalog, value any) (string, error) {
	delete(r.nodes, "")
	nodes := map[string]spec.Node{}
	mappings := map[string]spec.Mapping{}
	for _, n := range c.Nodes {
		if r.nodes[n.ID] {
			nodes[n.ID] = n
		}
	}
	pools := map[string]bool{}
	for _, m := range c.Mappings {
		if m.Pool != "" && r.nodes["@"+m.Pool] {
			pools["@"+m.Pool] = true
			r.mappings[m.ID] = true
		}
		if r.mappings[m.ID] {
			mappings[m.ID] = m
		}
	}
	if len(nodes)+len(pools) != len(r.nodes) || len(mappings) != len(r.mappings) {
		return "", problem(422, "扩容路径引用了不存在的节点或商家映射")
	}
	return memberHash([]any{value, nodes, mappings}), nil
}

// Bind the group independently of the candidates. Only a successful job
// from this batch may move its binding forward. This lets an unrelated edit
// survive a retry without authorizing edits to an approved template or route.
func memberScope(c spec.Catalog, group string) (string, map[string]bool, error) {
	i := slices.IndexFunc(c.EntryGroups, func(g spec.EntryGroup) bool { return g.ID == group })
	if i < 0 {
		return "", nil, problem(422, "入口组不存在")
	}
	g := c.EntryGroups[i]
	refs := memberRefs{map[string]bool{}, map[string]bool{}}
	for _, id := range g.Nodes {
		refs.nodes[id] = true
	}
	templates := map[string]spec.Template{}
	for _, t := range c.Templates {
		if t.EntryGroup != group {
			continue
		}
		templates[t.ID] = t
		if t.GroupPath != nil {
			refs.path(*t.GroupPath)
		}
		for _, p := range t.Paths {
			refs.path(p)
		}
		if t.Policy != nil {
			for _, id := range t.Policy.Exits {
				refs.nodes[id] = true
			}
		}
	}
	services := map[string]spec.Service{}
	enabled := map[string]bool{}
	for _, v := range c.Services {
		if _, ok := templates[v.TemplateID]; ok {
			services[v.ID] = v
			enabled[v.ID] = !v.Disabled
		}
	}
	binding, err := refs.digest(c, []any{g, templates, services})
	return binding, enabled, err
}

func (m memberInput) expand(c spec.Catalog, group string) (spec.Catalog, memberRefs, string, error) {
	refs := memberRefs{map[string]bool{m.Node: true}, map[string]bool{}}
	i := slices.IndexFunc(c.EntryGroups, func(g spec.EntryGroup) bool { return g.ID == group })
	if i < 0 || m.Node == "" || slices.Contains(c.EntryGroups[i].Nodes, m.Node) {
		return c, refs, "", problem(422, "请选择入口组之外的有效节点")
	}
	c.EntryGroups = slices.Clone(c.EntryGroups)
	g := &c.EntryGroups[i]
	g.Nodes = append(slices.Clone(g.Nodes), m.Node)
	c.Templates = slices.Clone(c.Templates)
	overrides := 0
	for i := range c.Templates {
		t := &c.Templates[i]
		if t.EntryGroup != group {
			continue
		}
		path, ok := m.Paths[t.ID]
		if ok {
			overrides++
		} else {
			path = t.GroupPath
		}
		if path == nil {
			return c, refs, "", problem(422, "请为节点 "+m.Node+" 指定模板 "+t.ID+" 的新增路径")
		}
		p := *path
		if p.Entry != "" || len(p.Hops) > 8 || len(p.HopCandidates) > 8 {
			return c, refs, "", problem(422, "新增路径不能指定入口，最多 8 层中转")
		}
		p.Entry = m.Node
		t.Paths = append(slices.Clone(t.Paths), p)
		refs.path(p)
		if t.Policy != nil {
			for _, id := range t.Policy.Exits {
				refs.nodes[id] = true
			}
		}
	}
	if overrides != len(m.Paths) {
		return c, refs, "", problem(422, "只能为当前入口组的模板指定新增路径")
	}
	binding, err := refs.digest(c, m)
	return c, refs, binding, err
}

func memberListeners(r spec.Route, dst map[string]bool) {
	add := func(ids []string, exits []spec.ExitBranch) {
		for _, id := range ids {
			dst[id] = true
		}
		for _, e := range exits {
			dst[e.ListenerID] = true
		}
	}
	add(r.ListenerIDs, r.Exits)
	for _, branch := range r.RelayPaths {
		add(branch.ListenerIDs, branch.Exits)
	}
}

// Check the actual diff, not just the catalog. The allocator may otherwise
// move a whole group to accommodate one candidate's smaller port pool.
// Only an exclusively in-group transit may gain an additional source ACL.
func memberDelta(old, next spec.Plan, services map[string]bool, node string) (string, error) {
	var added []spec.Route
	other, fresh := map[string]bool{}, map[string]bool{}
	i := 0
	for _, r := range next.Routes {
		if services[r.ServiceID] && r.Entry == node {
			added = append(added, r)
			memberListeners(r, fresh)
			continue
		}
		if !services[r.ServiceID] {
			memberListeners(r, other)
		}
		if i >= len(old.Routes) || !reflect.DeepEqual(r, old.Routes[i]) {
			return "", problem(409, fmt.Sprintf("扩容会改变现有线路 %s 在 %s 的端口或路径，请核对端口池和 NAT", r.ServiceID, r.Entry))
		}
		i++
	}
	if i != len(old.Routes) {
		return "", problem(409, "扩容会删除已有路径")
	}
	before := make(map[string]spec.Listener, len(old.Listeners))
	for _, l := range old.Listeners {
		before[l.ID] = l
	}
	// Reverse connectors reference their carrier by RelayID.
	for _, l := range next.Listeners {
		if l.Tunnel != nil && fresh[l.ID] {
			fresh[l.Tunnel.RelayID] = true
		}
	}
	for _, l := range next.Listeners {
		prior, exists := before[l.ID]
		if !exists && fresh[l.ID] {
			continue
		}
		if exists && prior.Role == "transit" && fresh[l.ID] && !other[l.ID] &&
			!slices.ContainsFunc(prior.Allow, func(ip string) bool { return !slices.Contains(l.Allow, ip) }) {
			prior.Allow = l.Allow
		}
		if !exists || !reflect.DeepEqual(prior, l) {
			return "", problem(409, fmt.Sprintf("扩容会影响其他监听或共享中转 %s 端口 %d，请隔离路径", l.NodeID, l.Port))
		}
		delete(before, l.ID)
	}
	if len(before) != 0 {
		return "", problem(409, "扩容会删除已有监听")
	}
	return memberHash(added), nil
}

func (s *Server) releaseMemberPlan(id string) {
	s.mu.Lock()
	delete(s.plans, id)
	s.mu.Unlock()
}

func (m memberRecord) actor() string { return "member-rollout:" + m.ID }

// Both review and execution call the normal preview. Never expose its ID:
// only this scheduler can submit it. Return a plan on availability failures
// too, so offline members are bound to their reviewed endpoints.
func (s *Server) memberPlan(cur snapshot, c spec.Catalog, m memberRecord, refs memberRefs, services map[string]bool) (spec.Preview, string, error) {
	resolved, err := planner.ResolveCatalog(c)
	if err != nil || !reflect.DeepEqual(c, resolved) {
		return spec.Preview{}, "", problem(409, "目录需要重新解析，请先核对入口组和模板")
	}
	p, err := s.preview(m.actor(), cur.Revision, c, nil)
	if err != nil {
		return p, "", err
	}
	if m.Kernels.Proof != "" {
		s.mu.Lock()
		if proposal, ok := s.plans[p.ID]; ok {
			proposal.memberKernels = &m.Kernels
			s.plans[p.ID] = proposal
		}
		s.mu.Unlock()
	}
	digest, err := memberDelta(cur.Plan, p.Plan, services, m.Node)
	if err != nil {
		return p, "", err
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		for _, id := range slices.Sorted(maps.Keys(refs.nodes)) {
			st, err := status(tx, id)
			if err != nil {
				return err
			}
			if st.Diverged {
				return problem(409, "节点 "+id+" 版本与控制器不一致，请先核对恢复数据")
			}
			if !st.Online {
				return problem(409, "节点 "+id+" 尚未登记或已离线")
			}
		}
		_, err := required(tx, cur.Plan, p.Plan)
		return err
	})
	return p, digest, err
}

func memberReason(err error) (string, bool) {
	var f *fail
	if errors.As(err, &f) && (f.code == 409 || f.code == 422) {
		return f.msg, true
	}
	return "", false
}
