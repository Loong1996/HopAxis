package control

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func flowTitle(v string) string {
	b := []rune(v)
	return strings.TrimSpace(string(b[:min(len(b), 126)]))
}

func cleanForwardGroup(c spec.Catalog, g forwardingGroup) spec.Catalog {
	prefix := g.prefix()
	c.Services = slices.DeleteFunc(slices.Clone(c.Services), func(v spec.Service) bool { return strings.HasPrefix(v.ID, prefix) && v.Owner == g.owner() })
	c.Templates = slices.DeleteFunc(slices.Clone(c.Templates), func(t spec.Template) bool { return strings.HasPrefix(t.ID, prefix) })
	return c
}

func groupTpl(c spec.Catalog, id string) (spec.Template, error) {
	for _, t := range c.Templates {
		if t.ID == id && !isForwardChild(id) {
			return t, nil
		}
	}
	return spec.Template{}, problem(409, "引用的模板已移除，请重新选择")
}

func groupStep(c spec.Catalog, v forwardStage, protocol string) (spec.Template, error) {
	if _, ok := getNode(c, v.Node); !ok {
		return spec.Template{}, problem(409, "转发链中的主机已移除")
	}
	if v.Template == "" {
		return spec.Template{Driver: "native", Protocol: protocol, Paths: []spec.Path{{Entry: v.Node}}}, nil
	}
	t, e := groupTpl(c, v.Template)
	if e != nil {
		return t, e
	}
	i := slices.IndexFunc(t.Paths, func(p spec.Path) bool { return p.Entry == v.Node })
	if i < 0 || t.Protocol != protocol {
		return t, problem(422, "隧道与选定主机或业务协议不匹配")
	}
	if t.Paths[i].Mapping != "" || t.Transport != nil && t.Transport.ProxyReceive || t.ExternalProfile != "" || t.Policy != nil && t.Policy.PublishPrivate {
		return t, problem(422, "组内隧道不能使用商家映射、外置配置、内网发布或要求上游提供 PROXY 声明")
	}
	t.Paths = []spec.Path{t.Paths[i]}
	t.EntryGroup, t.GroupPath, t.ExitGroup = "", nil, ""
	return t, nil
}

func forwardStageNodes(t spec.Template) []string {
	var nodes []string
	for _, p := range t.Paths {
		nodes = append(nodes, p.Entry)
		nodes = append(nodes, p.Hops...)
		for _, v := range p.HopCandidates {
			nodes = append(nodes, v...)
		}
	}
	if t.Policy != nil {
		nodes = append(nodes, t.Policy.Exits...)
	}
	slices.Sort(nodes)
	return slices.Compact(nodes)
}

// Use the downstream node's per-upstream override, never external network
// discovery. If upstreams disagree a shared target would be ambiguous.
func groupDialAddress(c spec.Catalog, from []string, r spec.Route) (string, error) {
	n, ok := getNode(c, r.Entry)
	host, p, e := net.SplitHostPort(r.Endpoint)
	if !ok || e != nil || len(from) == 0 {
		return "", problem(422, "缺少内部段的入口或来源")
	}
	answer := ""
	for _, id := range from {
		dest := n.ReachableFrom[id]
		if dest == "" {
			dest = host
		}
		value := net.JoinHostPort(dest, p)
		if answer != "" && answer != value {
			return "", problem(422, "前一段的多个出口访问下一段时需要不同地址，请按出口拆分成员")
		}
		answer = value
	}
	return answer, nil
}

// Nodes, templates and access group revisions belong to the approved
// topology. An edit must not silently redirect a switch to a new destination.
func groupBinding(c spec.Catalog, g forwardingGroup) string {
	required := map[string]bool{g.Front: true}
	nodes := map[string]bool{}
	var data []any
	for _, m := range g.Members {
		for _, stage := range m.Stages {
			nodes[stage.Node] = true
			if stage.Template != "" {
				required[stage.Template] = true
			}
		}
	}
	groups := map[string]bool{}
	for _, t := range c.Templates {
		if required[t.ID] {
			data = append(data, t)
			if t.AccessGroup != "" {
				groups[t.AccessGroup] = true
			}
			for _, id := range forwardStageNodes(t) {
				nodes[id] = true
			}
		}
	}
	for _, a := range c.AccessGroups {
		if groups[a.ID] {
			data = append(data, a)
		}
	}
	for _, n := range c.Nodes {
		if nodes[n.ID] {
			data = append(data, n)
		}
	}
	return memberHash(data)
}

type forwardEdge struct {
	upstream []string
	to       string
}

func compileForward(cur snapshot, g forwardingGroup) (forwardState, spec.Catalog, error) {
	state := forwardState{Group: g, Signature: groupBinding(cur.Catalog, g)}
	c := cleanForwardGroup(cur.Catalog, g)
	fail := func(e error) (forwardState, spec.Catalog, error) { return forwardState{}, spec.Catalog{}, e }
	if e := g.validate(); e != nil {
		return fail(e)
	}
	for _, v := range g.Rules {
		if _, e := planner.CanonicalTarget(v.Target); e != nil {
			return fail(problem(422, "请核对业务落地地址与端口"))
		}
	}
	if g.Paused {
		return state, c, nil
	}
	front, e := groupTpl(c, g.Front)
	if e != nil {
		return fail(e)
	}
	if front.Protocol != g.Protocol || len(front.Paths) == 0 || front.ExternalProfile != "" || front.Policy != nil && front.Policy.PublishPrivate || front.Transport != nil && (front.Transport.TLSServerName != "" || front.Transport.ProxySend != "") {
		return fail(problem(422, "公共入口协议必须与业务相同，不能使用外置配置、内网发布或出站传输改写"))
	}
	for _, path := range front.Paths {
		if path.Mapping != "" {
			return fail(problem(422, "公共入口不能使用固定商家映射"))
		}
	}
	links := map[string]forwardEdge{}
	start := len(c.Services)
	prefix := g.prefix()
	for _, m := range g.Members {
		prev := front
		used := map[string]bool{}
		for _, id := range forwardStageNodes(front) {
			used[id] = true
		}
		templates := make([]spec.Template, len(m.Stages))
		upstream := make([][]string, len(m.Stages))
		for i, v := range m.Stages {
			t, e := groupStep(c, v, g.Protocol)
			if e != nil {
				return fail(e)
			}
			for _, id := range forwardStageNodes(t) {
				if used[id] {
					return fail(problem(422, "同一条链不能重复经过节点 "+id))
				}
				used[id] = true
			}
			if i < len(m.Stages)-1 && t.Transport != nil && (t.Transport.TLSServerName != "" || t.Transport.ProxySend != "") {
				return fail(problem(422, "内部段不能改写下游协议，请将出站附加传输放到末段"))
			}
			source, allow, e := exactGroupSources(c, prev)
			if e != nil {
				return fail(e)
			}
			t.ID = g.key("tpl", m.ID, strconv.Itoa(i))
			t.Name = flowTitle(fmt.Sprintf("%s · %s · 第 %d 段", g.Name, m.Name, i+1))
			t.AccessGroup = ""
			t.Allow = allow
			// Attribute logical usage to the public service only.
			t.Meter = false
			templates[i] = t
			upstream[i] = source
			c.Templates = append(c.Templates, t)
			prev = t
		}
		for _, rule := range g.Rules {
			if rule.Disabled {
				continue
			}
			trace := groupTrace{Member: m.ID, Rule: rule.ID}
			var prevID string
			for i, t := range templates {
				id := g.service(rule.ID, m.ID, i)
				svc := spec.Service{ID: id, Owner: g.owner(), Name: flowTitle(rule.Name + " · " + m.Name + " · " + strconv.Itoa(i+1)), TemplateID: t.ID, Target: rule.Target}
				c.Services = append(c.Services, svc)
				if i == 0 && m.ID == g.Selected {
					links[g.service(rule.ID, "", 0)] = forwardEdge{upstream[i], id}
				}
				if i > 0 {
					links[prevID] = forwardEdge{upstream[i], id}
				}
				prevID = id
				trace.Services = append(trace.Services, id)
				trace.Drivers = append(trace.Drivers, t.Driver)
			}
			state.Traces = append(state.Traces, trace)
		}
	}
	for _, rule := range g.Rules {
		if rule.Disabled {
			continue
		}
		id := g.service(rule.ID, "", 0)
		c.Services = append(c.Services, spec.Service{ID: id, Name: flowTitle(g.Name + " · " + rule.Name), Groups: []string{g.Name}, TemplateID: front.ID, Owner: g.owner(), Port: rule.Port, Target: rule.Target, UpMbps: rule.Up, DownMbps: rule.Down})
	}
	if len(c.Templates) > 2000 || len(c.Services) > spec.MaxServices {
		return fail(problem(422, "组展开后的模板或线路总数超过目录上限"))
	}
	// First obtain a joint reservation. This pass is pure, uses no DNS or
	// I/O and cannot reach a deployment. Replace all inter-stage destinations
	// with the assigned addresses before the actual, guarded preview.
	reserved, e := planner.Build(c, cur.Plan)
	if e != nil {
		return fail(problem(422, "组合预留失败 · "+e.Error()))
	}
	stageRoutes := map[string]spec.Route{}
	for _, r := range reserved.Routes {
		if strings.HasPrefix(r.ServiceID, prefix) {
			stageRoutes[r.ServiceID] = r
		}
	}
	for i := start; i < len(c.Services); i++ {
		svc := &c.Services[i]
		r, ok := stageRoutes[svc.ID]
		if !ok || r.Port == 0 {
			return fail(problem(409, "没有找到子规则的预留端口"))
		}
		svc.Port = r.Port
		if link, yes := links[svc.ID]; yes {
			dest, e := groupDialAddress(c, link.upstream, stageRoutes[link.to])
			if e != nil {
				return fail(e)
			}
			svc.Target = dest
			svc.NextStage = link.to
		}
	}
	for i, t := range state.Traces {
		for _, id := range t.Services {
			state.Traces[i].Endpoints = append(state.Traces[i].Endpoints, stageRoutes[id].Endpoint)
		}
	}
	return state, c, nil
}

// Keep the planner's per-tunnel ordering, adding dependencies between
// adjacent services. Start from the final destination on deployment. Retire
// a removed chain from its front. Never expose a public port to an unready
// downstream listener or let port reuse route a client to a retired branch.
func orderForwardStages(p spec.Plan, v forwardState) (map[string]int, error) {
	rank := map[string]int{}
	for _, rule := range v.Group.Rules {
		rank[v.Group.service(rule.ID, "", 0)] = 0
	}
	for _, trace := range v.Traces {
		for i, id := range trace.Services {
			rank[id] = i + 1
		}
	}
	nodes := map[string]string{}
	for _, l := range p.Listeners {
		nodes[l.ID] = l.NodeID
	}
	order := map[string]int{}
	for _, r := range p.Routes {
		value, ok := rank[r.ServiceID]
		if !ok {
			continue
		}
		listeners := map[string]bool{}
		memberListeners(r, listeners)
		for id := range listeners {
			n := nodes[id]
			if n == "" {
				return nil, problem(409, "组路径缺少监听")
			}
			if pos, seen := order[n]; seen && pos != value {
				return nil, problem(422, "多条成员路径中的同一主机应放在相同层级，避免相互等待")
			}
			order[n] = value
		}
	}
	return order, nil
}
func sortForwardNodes(ids []string, old, next map[string]int) {
	rank := func(id string) int {
		if v, ok := next[id]; ok {
			return -v - 1
		}
		if v, ok := old[id]; ok {
			return v + 1
		}
		return 0
	}
	slices.SortStableFunc(ids, func(a, b string) int { return rank(a) - rank(b) })
}
