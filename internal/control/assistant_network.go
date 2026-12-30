package control

import (
	"database/sql"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func guideBool(s string) (bool, error) {
	switch s {
	case "on", "开启", "打开", "是":
		return true, nil
	case "off", "关闭", "否":
		return false, nil
	default:
		return false, problem(422, "请选择开启或关闭")
	}
}
func guideChange(cur snapshot, step *guideStep) (spec.Catalog, string, string, error) {
	c := cur.Catalog
	x := step.Input
	bad := problem(422, "请核对资源编号、参数范围和授权")
	if x.Kind == "route" {
		if x.Route == nil {
			return c, "", "", bad
		}
		draft, e := assistantResolve(cur, *x.Route)
		if e != nil {
			return c, "", "", e
		}
		// These IDs belong to this step. A second preview must not choose a
		// different service or listener generation.
		if x.Route.Action == "create" {
			draft.Edit.Service = "s" + step.Key
			draft.Summary.ServiceID = draft.Edit.Service
		}
		if x.Route.Action == "restart" {
			draft.RestartToken = step.Key
		}
		next, e := draft.candidate(cur)
		return next, draft.Summary.Name + " · " + draft.Summary.Before + " → " + draft.Summary.After, draft.Edit.Service, e
	}
	a := x.Values
	op, ok := assistant.OperationFor(x.Kind)
	if !ok || len(a) != len(op.Fields) {
		return c, "", "", bad
	}
	var title string
	switch x.Kind {
	case "create-template":
		entry := stringValue(a[1])
		if nodeByID(c, entry) < 0 || !slices.Contains([]string{"tcp", "udp", "both"}, a[2]) || !selfName(a[0]) {
			return c, "", "", bad
		}
		for _, v := range c.Templates {
			if v.Name == a[0] || v.ID == a[0] {
				return c, "", "", problem(409, "隧道名称已使用")
			}
		}
		prefix, e := netip.ParsePrefix(a[3])
		if e != nil || prefix.Bits() == 0 || prefix.Masked() != prefix {
			return c, "", "", problem(422, "请填写精确且不含 /0 的来源网段")
		}
		meter, e := guideBool(a[4])
		if e != nil {
			return c, "", "", e
		}
		v := spec.Template{ID: "t" + step.Key, Name: a[0], Driver: "native", Protocol: a[2], Paths: []spec.Path{{Entry: entry}}, Allow: []string{prefix.String()}, Meter: meter}
		c.Templates = append(slices.Clone(c.Templates), v)
		title = fmt.Sprintf("创建直连隧道 %s #%s · 入口 #%s · native / %s · 来源 %s · 入口计量 %s。尚未创建线路。", v.Name, v.ID, entry, v.Protocol, prefix, guideSwitch(meter))
	case "create-group":
		if !selfName(a[0]) || !slices.Contains([]string{"in", "out"}, a[1]) {
			return c, "", "", bad
		}
		list, label := &c.EntryGroups, "入口"
		if a[1] == "out" {
			list = &c.ExitGroups
			label = "出口"
		}
		for _, v := range *list {
			if v.Name == a[0] || v.ID == a[0] {
				return c, "", "", problem(409, "分组名称已使用")
			}
		}
		g := spec.EntryGroup{ID: "g" + step.Key, Name: a[0]}
		for _, val := range strings.Split(strings.ReplaceAll(a[2], "，", ","), ",") {
			id := stringValue(strings.TrimSpace(val))
			if nodeByID(c, id) < 0 || slices.Contains(g.Nodes, id) {
				return c, "", "", bad
			}
			g.Nodes = append(g.Nodes, id)
		}
		*list = append(slices.Clone(*list), g)
		title = fmt.Sprintf("创建%s组 %s #%s · 成员 %s。", label, g.Name, g.ID, strings.Join(g.Nodes, "、"))
	case "host", "host-rate":
		index := nodeByID(c, a[0])
		if index < 0 {
			return c, "", "", bad
		}
		c.Nodes = slices.Clone(c.Nodes)
		v := &c.Nodes[index]
		if x.Kind == "host" {
			title = fmt.Sprintf("节点 #%s · %s → %s", v.ID, v.Name, a[1])
			v.Name = a[1]
		} else {
			up, e := strconv.Atoi(a[1])
			down, d := strconv.Atoi(a[2])
			if e != nil || d != nil || up < 0 || down < 0 || up > 1000000 || down > 1000000 {
				return c, "", "", bad
			}
			title = fmt.Sprintf("节点 #%s · 上 / 下行 %d / %d → %d / %d Mbit/s，0 移除该方向固定限速。", v.ID, v.UpMbps, v.DownMbps, up, down)
			v.UpMbps, v.DownMbps = up, down
		}
	case "template", "template-meter", "chain":
		j := slices.IndexFunc(c.Templates, func(t spec.Template) bool { return t.ID == stringValue(a[0]) })
		if j < 0 {
			return c, "", "", bad
		}
		c.Templates = slices.Clone(c.Templates)
		t := &c.Templates[j]
		switch x.Kind {
		case "template":
			title = fmt.Sprintf("模板 #%s · %s → %s", t.ID, t.Name, a[1])
			t.Name = a[1]
		case "template-meter":
			on, e := guideBool(a[1])
			if e != nil {
				return c, "", "", e
			}
			if !on && t.TransitMeter {
				return c, "", "", problem(409, "请先在模板中核对中转计量，不能仅关闭入口计量")
			}
			title = fmt.Sprintf("模板 #%s · 入口计量 %t → %t，影响本模板引用的全部线路。", t.ID, t.Meter, on)
			t.Meter = on
		case "chain":
			t.Paths = slices.Clone(t.Paths)
			i := slices.IndexFunc(t.Paths, func(p spec.Path) bool { return p.Entry == stringValue(a[1]) })
			if i < 0 {
				return c, "", "", bad
			}
			path := &t.Paths[i]
			if path.Mapping != "" || len(path.HopCandidates) > 0 || len(path.Hops) < 2 {
				return c, "", "", problem(409, "仅可调整非映射、非候选的现有多级固定链顺序")
			}
			before := slices.Clone(path.Hops)
			ids := strings.Split(strings.ReplaceAll(a[2], "，", ","), ",")
			for i := range ids {
				ids[i] = stringValue(strings.TrimSpace(ids[i]))
			}
			left, right := slices.Clone(before), slices.Clone(ids)
			slices.Sort(left)
			slices.Sort(right)
			if !slices.Equal(left, right) {
				return c, "", "", problem(422, "不得加入新中转或跳过原有中转")
			}
			path.Hops = ids
			title = fmt.Sprintf("模板 #%s 入口 #%s · %s → %s", t.ID, path.Entry, strings.Join(before, ","), strings.Join(ids, ","))
		}
	case "group", "add-member", "remove-member":
		kind, id, ok := strings.Cut(a[0], "/")
		if !ok || kind != "in" && kind != "out" {
			return c, "", "", bad
		}
		list := &c.EntryGroups
		if kind == "out" {
			list = &c.ExitGroups
		}
		*list = slices.Clone(*list)
		j := slices.IndexFunc(*list, func(g spec.EntryGroup) bool { return g.ID == id })
		if j < 0 {
			return c, "", "", bad
		}
		g := &(*list)[j]
		if x.Kind == "group" {
			title = fmt.Sprintf("%s · %s → %s", a[0], g.Name, a[1])
			g.Name = a[1]
		} else {
			k := nodeByID(c, a[1])
			if k < 0 {
				return c, "", "", bad
			}
			node := c.Nodes[k].ID
			g.Nodes = slices.Clone(g.Nodes)
			contains := slices.Contains(g.Nodes, node)
			if x.Kind == "add-member" && !contains {
				g.Nodes = append(g.Nodes, node)
			} else if x.Kind == "remove-member" && contains && len(g.Nodes) > 1 {
				g.Nodes = slices.DeleteFunc(g.Nodes, func(n string) bool { return n == node })
			} else {
				return c, "", "", problem(409, "成员状态已变化或该操作会移除最后一个成员")
			}
			title = fmt.Sprintf("%s %s · 节点 #%s。变更后共 %d 台。", op.Label, a[0], node, len(g.Nodes))
		}
	default:
		return c, "", "", bad
	}
	return c, title, "", nil
}
func guideNetwork(tx *sql.Tx, a chatActor, step *guideStep) (guideDecision, error) {
	var out guideDecision
	activeOp, e := active(tx)
	if e != nil {
		return out, e
	}
	if !a.Admin || activeOp.Job.ID != "" {
		return out, problem(409, "其他变更尚未结束")
	}
	cur, e := current(tx)
	if e != nil {
		return out, e
	}
	c, title, id, e := guideChange(cur, step)
	if e != nil {
		return out, e
	}
	if reflect.DeepEqual(c, cur.Catalog) {
		return out, problem(409, "当前配置无需变更")
	}
	next, e := checkedCatalog(tx, assistantActor, cur, c)
	if e != nil {
		return out, e
	}
	if id != "" {
		unlocked, e := staffServices(tx, next.Catalog)
		if e != nil {
			return out, e
		}
		if _, ok := unlocked[id]; !ok || !reflect.DeepEqual(staffOtherPlan(cur.Plan, id), staffOtherPlan(next.Plan, id)) {
			return out, problem(403, "只能修改无归属的普通线路，不能连带变更其他线路或共享监听")
		}
	}
	ids, e := required(tx, cur.Plan, next.Plan)
	if e != nil {
		return out, e
	}
	changed := map[string]bool{}
	before := map[string]spec.Listener{}
	for _, l := range cur.Plan.Listeners {
		before[l.ID] = l
	}
	exposed := false
	for _, l := range next.Plan.Listeners {
		if !reflect.DeepEqual(before[l.ID], l) {
			changed[l.ID] = true
			if l.Role == "entry" && broadSource(l, next.Catalog.AccessGroups) {
				exposed = true
			}
		}
		delete(before, l.ID)
	}
	title += fmt.Sprintf("\n配置 v%d，涉及 %d 台节点，新增或修改 %d 个监听，移除 %d 个。", cur.Revision, len(ids), len(changed), len(before))
	if exposed {
		title += " 来源限制包含 /0。"
	}
	if len(ids) > 0 {
		title += " 已有连接可能中断。"
	}
	if a.web() {
		if len(ids) > 0 {
			title += "\n下发顺序 " + strings.Join(ids, " → ")
		}
		for _, hint := range next.Plan.Changes[:min(8, len(next.Plan.Changes))] {
			title += "\n" + hint
		}
	}
	out.Text = title
	out.Proof = memberHash([]any{cur.Revision, next.Catalog, next.Plan, ids})
	out.apply = func() (guideReceipt, error) {
		j, e := startDeployment(tx, assistantActor, step.Key, cur, next, ids)
		return guideReceipt{Job: j.ID}, e
	}
	return out, nil
}
