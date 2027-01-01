package control

import (
	"encoding/json"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (p *mergePlan) remap(kind string, ids []string) []string {
	out := slices.Clone(ids)
	for i, id := range ids {
		if kind == "node" && strings.HasPrefix(id, "@") {
			out[i] = "@" + p.name("vendorpool", id[1:])
			continue
		}
		out[i] = p.name(kind, id)
	}
	return out
}
func (p *mergePlan) path(path spec.Path) spec.Path {
	path.Entry = p.name("node", path.Entry)
	path.Hops = p.remap("node", path.Hops)
	path.Mapping = p.name("mapping", path.Mapping)
	path.HopCandidates = slices.Clone(path.HopCandidates)
	for i, group := range path.HopCandidates {
		path.HopCandidates[i] = p.remap("node", group)
	}
	return path
}
func (p *mergePlan) addNodes(in spec.Catalog) error {
	target := map[string]spec.Node{}
	addresses := map[string]string{}
	for _, node := range p.cur.Catalog.Nodes {
		target[node.ID] = node
		addresses[strings.ToLower(node.Address)] = node.ID
	}
	used := map[string]bool{}
	additions := []spec.Node{}
	for _, v := range in.Nodes {
		old, name := v.ID, p.name("node", v.ID)
		prior, exists, e := p.find("node", old)
		if e != nil {
			return e
		}
		reuse := false
		if exists {
			name = prior.Target
			if target[name].ID == "" {
				return problem(409, "已导入节点已从目标删除，请先核对历史归属")
			}
		} else {
			conflict := target[old].ID
			if conflict == "" {
				conflict = addresses[strings.ToLower(v.Address)]
			}
			if conflict != "" {
				allowed := []string{"copy"}
				if strings.EqualFold(target[conflict].Address, v.Address) {
					allowed = append(allowed, "reuse")
				}
				choice := p.conflict("node", old, conflict, "节点编号或地址已存在。隔离副本没有凭据。复用时只用于未启用的资源关联，不替换目标节点配置", allowed...)
				if choice.Action == "reuse" {
					if choice.Target != conflict {
						return problem(409, "请选择实际核对的目标节点编号")
					}
					reuse = true
					name = conflict
				}
			}
			if !reuse && target[name].ID != "" {
				return problem(409, "稳定节点编号与已有目标资源冲突")
			}
		}
		if used[name] {
			return problem(409, "不同来源节点不能合并为同一个目标节点")
		}
		used[name] = true
		id, add, e := p.claim("node", old, name, v)
		if e != nil {
			return e
		}
		if !add || reuse {
			p.note("node", old, id, "reuse", "保留目标登记、配置和密钥")
			continue
		}
		v.ID = id
		additions = append(additions, v)
		p.note("node", old, id, "new", "仅登记资源定义，不创建令牌、证书或监听")
	}
	for _, v := range additions {
		links := map[string]string{}
		for id, addr := range v.ReachableFrom {
			links[p.name("node", id)] = addr
		}
		if len(links) > 0 {
			v.ReachableFrom = links
		}
		p.next.Catalog.Nodes = append(p.next.Catalog.Nodes, v)
		p.catalogDirty = true
	}
	return nil
}
func (p *mergePlan) addGroups(in spec.Catalog) error {
	// Never import a resolver cache or reuse a group on the strength of a
	// matching display name. The new controller resolves imported hostnames.
	for _, g := range in.AccessGroups {
		from := g.ID
		name, add, err := p.claim("access", from, p.name("access", from), g)
		if err != nil {
			return err
		}
		exists := slices.ContainsFunc(p.next.Catalog.AccessGroups, func(v spec.AccessGroup) bool { return v.ID == name })
		if exists == add {
			return problem(409, "访问规则组的合并编号发生冲突或原有映射已失效")
		}
		if !add {
			p.note("access", from, name, "reuse", "保留本机访问规则")
			continue
		}
		if slices.ContainsFunc(p.next.Catalog.AccessGroups, func(v spec.AccessGroup) bool { return strings.EqualFold(v.Name, g.Name) }) {
			label := []rune(g.Name)
			g.Name = string(label[:min(len(label), 48)]) + " · " + name[:10]
		}
		g.ID = name
		p.next.Catalog.AccessGroups = append(p.next.Catalog.AccessGroups, g)
		p.note("access", from, name, "new", "仅合并访问规则，域名由当前控制器重新解析")
		p.catalogDirty = true
	}
	for _, kind := range []string{"entry", "exit"} {
		groups, target := in.EntryGroups, &p.next.Catalog.EntryGroups
		if kind == "exit" {
			groups, target = in.ExitGroups, &p.next.Catalog.ExitGroups
		}
		for _, g := range groups {
			old := g.ID
			name, add, e := p.claim(kind, old, p.name(kind, old), g)
			if e != nil {
				return e
			}
			if !add {
				p.note(kind, old, name, "reuse", "")
				continue
			}
			g.ID = name
			g.Nodes = p.remap("node", g.Nodes)
			*target = append(*target, g)
			p.note(kind, old, name, "new", "组成员按节点映射重建")
			p.catalogDirty = true
		}
	}
	return nil
}
func (p *mergePlan) addMappings(in spec.Catalog) error {
	for _, v := range in.Destinations {
		old := v.ID
		name, add, e := p.claim("destination", old, p.name("destination", old), v)
		if e != nil {
			return e
		}
		if !add {
			p.note("destination", old, name, "reuse", "")
			continue
		}
		v.ID = name
		p.next.Catalog.Destinations = append(p.next.Catalog.Destinations, v)
		p.note("destination", old, name, "new", "")
		p.catalogDirty = true
	}
	for _, v := range in.Mappings {
		old, raw := v.ID, v
		target := p.name("mapping", old)
		_, exists, e := p.find("mapping", old)
		if e != nil {
			return e
		}
		reuse := false
		v.Sources = p.remap("node", v.Sources)
		v.Pool = p.name("vendorpool", v.Pool)
		if !exists {
			for _, m := range p.cur.Catalog.Mappings {
				if !strings.EqualFold(m.Endpoint, v.Endpoint) || m.Protocol != v.Protocol && m.Protocol != "both" && v.Protocol != "both" {
					continue
				}
				options := []string{"endpoint"}
				if m.Pool == v.Pool && m.ExpiresAt == v.ExpiresAt && m.Target == v.Target && m.Protocol == v.Protocol && m.Confirmed == v.Confirmed && slices.Equal(m.Sources, v.Sources) {
					options = append(options, "reuse")
				}
				choice := p.conflict("mapping", old, m.ID, "商家映射端点冲突。请填写另行核实的新端点，或明确复用完全一致的目标映射", options...)
				if choice.Action == "endpoint" {
					if _, _, e = net.SplitHostPort(choice.Target); e != nil {
						return problem(422, "请填写合法的商家映射主机与端口")
					}
					v.Endpoint = choice.Target
				} else if choice.Action == "reuse" {
					if choice.Target != m.ID {
						return problem(409, "目标映射编号不一致")
					}
					target, reuse = m.ID, true
				}
				break
			}
		}
		name, add, e := p.claim("mapping", old, target, raw)
		if e != nil {
			return e
		}
		if !add || reuse {
			p.note("mapping", old, name, "reuse", "")
			continue
		}
		v.ID = name
		p.next.Catalog.Mappings = append(p.next.Catalog.Mappings, v)
		p.note("mapping", old, name, "new", "请在启用前复核商家合同及出口")
		p.catalogDirty = true
	}
	return nil
}
func (p *mergePlan) addTemplates(in spec.Catalog) error {
	for _, t := range in.Templates {
		old := t.ID
		name, add, e := p.claim("template", old, p.name("template", old), t)
		if e != nil {
			return e
		}
		if !add {
			p.note("template", old, name, "reuse", "")
			continue
		}
		t.ID = name
		t.EntryGroup = p.name("entry", t.EntryGroup)
		t.AccessGroup = p.name("access", t.AccessGroup)
		t.ExitGroup = p.name("exit", t.ExitGroup)
		if t.GroupPath != nil {
			path := p.path(*t.GroupPath)
			t.GroupPath = &path
		}
		t.Paths = slices.Clone(t.Paths)
		for i, path := range t.Paths {
			t.Paths[i] = p.path(path)
		}
		if t.Policy != nil {
			policy := *t.Policy
			policy.Exits = p.remap("node", policy.Exits)
			t.Policy = &policy
		}
		if t.WireGuard != "" || t.StreamProfile != "" || t.ExternalProfile != "" {
			p.risk("引用 WireGuard、证书或外部驱动的模板只保留隔离别名。启用前必须在目标节点重建相应配置及密钥。")
			for _, ref := range []*string{&t.WireGuard, &t.StreamProfile, &t.ExternalProfile} {
				if *ref != "" {
					*ref = p.name("tunnel", *ref)
				}
			}
		}
		p.next.Catalog.Templates = append(p.next.Catalog.Templates, t)
		p.note("template", old, name, "new", "路径、出口和组按稳定编号映射")
		p.catalogDirty = true
	}
	return nil
}

type mergePorts map[string]string

func (p *mergePlan) portKeys(node string, port int) []string {
	keys := []string{node + "/" + strconv.Itoa(port)}
	n, ok := getNode(p.next.Catalog, node)
	if !ok {
		return keys
	}
	public := port
	for _, rule := range n.NAT {
		if rule.Port == port {
			public = rule.External
			break
		}
	}
	return append(keys, strings.ToLower(n.Address)+"/"+strconv.Itoa(public))
}
func (p *mergePlan) existingPorts() mergePorts {
	current := mergePorts{}
	put := func(node string, port int, owner string) {
		for _, key := range p.portKeys(node, port) {
			current[key] = owner
		}
	}
	for _, l := range p.cur.Plan.Listeners {
		put(l.NodeID, l.Port, l.ServiceID)
	}
	for _, hold := range p.cur.Plan.EntryHolds {
		for node, v := range hold.Ports {
			put(node, v.Port, "按量预留")
		}
	}
	for _, hold := range p.cur.Plan.SelfHolds {
		for node, ports := range hold.Ports {
			for _, v := range ports {
				put(node, v.Port, "权益预留")
			}
		}
	}
	return current
}
func (p *mergePlan) assignPort(occupied mergePorts, item *spec.Service, old string, sourceRoutes map[string][]spec.Route) error {
	template := selfTemplateByID(p.next.Catalog, item.TemplateID)
	desired := item.Port
	if desired == 0 && len(sourceRoutes[old]) > 0 {
		desired = sourceRoutes[old][0].Port
		for _, r := range sourceRoutes[old] {
			if r.Port != desired {
				desired = 0
				break
			}
		}
	}
	if desired == 0 {
		return nil
	}
	collision := func(port int) string {
		for _, path := range template.Paths {
			n, _ := getNode(p.next.Catalog, path.Entry)
			if slices.Contains(n.Excluded, port) {
				return "排除端口"
			}
			for _, key := range p.portKeys(path.Entry, port) {
				if occupied[key] != "" {
					return occupied[key]
				}
			}
		}
		return ""
	}
	mayActivate := true
	if conflict := collision(desired); conflict != "" {
		choice := p.conflict("port", old, conflict, "原入口端口 "+strconv.Itoa(desired)+" 已被监听或预留。请指定空闲端口，或保持停用待单独处理", "move", "park")
		if choice.Action == "move" {
			port, e := strconv.Atoi(choice.Target)
			if e != nil || port < 1 || port > 65535 || collision(port) != "" {
				return problem(409, "选定的替换端口仍有冲突")
			}
			desired = port
		} else {
			mayActivate = false
		}
	}
	item.Port = desired
	kind := "new"
	if mayActivate {
		for _, path := range template.Paths {
			for _, key := range p.portKeys(path.Entry, desired) {
				occupied[key] = item.ID
			}
		}
	} else {
		kind = "hold"
		p.risk("已隔离的冲突端口不占用目标监听，必须先重新选择可用端口再启用。")
	}
	p.note("port", old, strconv.Itoa(desired), kind, "仅为停用规则记录端口意向")
	return nil
}
func (p *mergePlan) addServices(in spec.Catalog) error {
	ports := p.existingPorts()
	routes := map[string][]spec.Route{}
	for _, route := range p.src.snap.Plan.Routes {
		routes[route.ServiceID] = append(routes[route.ServiceID], route)
	}
	for _, v := range in.Services {
		old := v.ID
		user, managed := "", false
		for _, prefix := range []string{"portal-", "selfservice-"} {
			if account, ok := strings.CutPrefix(v.Owner, prefix); ok {
				if p.src.db == nil {
					return problem(422, "普通目录不包含可核实的业务账号，不能直接导入受管客户规则")
				}
				user, managed = account, true
				alias, e := p.owner(account)
				if e != nil {
					return e
				}
				if alias != "" {
					v.Owner = prefix + alias
				}
				break
			}
		}
		if managed && p.skipped[user] {
			p.skipped["service/"+old] = true
			p.note("service", old, "", "omit", "关联账号未合并")
			continue
		}
		if !managed {
			v.Owner = "merge-" + p.src.origin.Namespace[:12]
		}
		name, add, e := p.claim("service", old, p.name("service", old), v)
		if e != nil {
			return e
		}
		if !add {
			p.note("service", old, name, "reuse", "保留目标端独立修改和启停状态")
			continue
		}
		v.ID, v.TemplateID, v.DestinationID = name, p.name("template", v.TemplateID), p.name("destination", v.DestinationID)
		v.Disabled = true
		v.RestartToken = ""
		if v.Self == nil && strings.HasPrefix(v.Owner, "selfservice-") {
			v.Self = &spec.SelfRule{Mode: "fixed"}
		}
		if v.Self != nil {
			self := *v.Self
			if self.Policy != nil && self.Policy.AccessGroup != "" {
				policy := *self.Policy
				policy.AccessGroup = p.name("access", policy.AccessGroup)
				policy.AccessRevision = ""
				self.Policy = &policy
			}
			if !managed || !strings.HasPrefix(v.Owner, "selfservice-") {
				return problem(422, "自助规则缺少客户归属")
			}
			src := selfSourceID(v)
			self.Source = p.sourceID(user, src)
			self.Stops = slices.Clone(self.Stops)
			if !slices.Contains(self.Stops, "grant") {
				self.Stops = append(self.Stops, "grant")
			}
			v.Self = &self
		}
		if v.GrantQuota != nil {
			quota := *v.GrantQuota
			quota.PoolID = "ss-" + identity.Hash(v.Owner + "/" + selfSourceID(v))[:32]
			quota.Bonus = nil
			quota.Epoch = ""
			v.GrantQuota = &quota
		}
		if v.SharedQuota != nil {
			q := *v.SharedQuota
			q.Epoch = ""
			q.Bonus = nil
			v.SharedQuota = &q
		}
		if v.Limits != nil {
			limits := *v.Limits
			limits.Bonus = nil
			v.Limits = &limits
		}
		if e = p.assignPort(ports, &v, old, routes); e != nil {
			return e
		}
		p.next.Catalog.Services = append(p.next.Catalog.Services, v)
		p.catalogDirty = true
		p.note("service", old, v.ID, "new", "未启动，历史用量单独映射")
	}
	return nil
}
func (p *mergePlan) resources() error {
	original, e := planner.ResolveCatalog(p.src.snap.Catalog)
	if e != nil {
		return problem(422, "来源目录的资源关系或分组无效")
	}
	if _, e = planner.Build(original, p.src.snap.Plan); e != nil {
		return problem(422, "来源目录无法通过本地路由校验，请先核对模板、端口及约束")
	}
	raw, e := json.Marshal(p.cur.Catalog)
	if e != nil {
		return e
	}
	var dest spec.Catalog
	if e = json.Unmarshal(raw, &dest); e != nil {
		return e
	}
	p.next.Catalog = dest
	for _, step := range []func(spec.Catalog) error{p.addNodes, p.addGroups, p.addMappings, p.addTemplates, p.addServices} {
		if e = step(original); e != nil {
			return e
		}
	}
	if p.src.db == nil {
		return nil
	}
	cfg, e := loadManagedWG(p.src.db)
	if e != nil {
		return e
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.Networks)) {
		wg := cfg.Networks[k]
		if wg == nil {
			continue
		}
		def := wg.wgDefinition
		def.Name = p.name("tunnel", k)
		if add, e := p.once("tunnel", k, def.Name, def, true); e != nil {
			return e
		} else if add {
			for i, v := range def.Members {
				def.Members[i].Node = p.name("node", v.Node)
			}
			for i, v := range def.Edges {
				def.Edges[i].From = p.name("node", v.From)
				def.Edges[i].To = p.name("node", v.To)
			}
			p.hold("tunnel", k, def)
			p.risk("托管隧道仅存放经重映射的定义，未复制私钥、对端确认或控制任务。请在新节点重新核验并发放。")
		}
	}
	return nil
}
