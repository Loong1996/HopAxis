package control

import (
	"database/sql"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type selfGroup struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Rules []string `json:"rules"`
}
type selfGroupCommand struct {
	Op     string   `json:"op"`
	ID     string   `json:"id,omitempty"`
	Name   string   `json:"name,omitempty"`
	Rules  []string `json:"rules,omitempty"`
	Groups []string `json:"groups,omitempty"`
}
type selfColumn struct {
	ID     string `json:"id"`
	Width  int    `json:"width"`
	Hidden bool   `json:"hidden"`
}
type selfLayout struct {
	Mode    string       `json:"mode"`
	Columns []selfColumn `json:"columns"`
	Sort    string       `json:"sort"`
}

func selfGroupNames(groups []selfGroup, id string) []string {
	names := []string{}
	for _, g := range groups {
		if slices.Contains(g.Rules, id) {
			names = append(names, g.Name)
		}
	}
	return names
}

func selfMutable(rec selfRecord, c spec.Catalog, account string) map[string]bool {
	out := map[string]bool{}
	for _, v := range c.Services {
		if rec.owns(account, v) && (v.Self == nil || !v.Self.Managed) {
			out[v.ID] = true
		}
	}
	return out
}
func (rec *selfRecord) cleanGroups(c spec.Catalog, account string) {
	allowed := selfMutable(*rec, c, account)
	for i := range rec.Groups {
		rec.Groups[i].Rules = slices.DeleteFunc(rec.Groups[i].Rules, func(id string) bool { return !allowed[id] })
	}
}
func (rec *selfRecord) groupsForImport(names []string, id string) error {
	if len(names) > 32 {
		return problem(422, "单条规则最多加入 32 组")
	}
	seen := map[string]bool{}
	newGroups := 0
	for _, name := range names {
		if !selfName(name) || seen[name] {
			return problem(422, "分组名称无效或重复")
		}
		seen[name] = true
		if !slices.ContainsFunc(rec.Groups, func(g selfGroup) bool { return g.Name == name }) {
			newGroups++
		}
	}
	if newGroups+len(rec.Groups) > 64 {
		return problem(422, "个人分组至多 64 个")
	}
	for _, name := range names {
		i := slices.IndexFunc(rec.Groups, func(g selfGroup) bool { return g.Name == name })
		if i < 0 {
			i = len(rec.Groups)
			rec.Groups = append(rec.Groups, selfGroup{ID: identity.Random(), Name: name})
		}
		if !slices.Contains(rec.Groups[i].Rules, id) {
			rec.Groups[i].Rules = append(rec.Groups[i].Rules, id)
		}
	}
	return nil
}

func selfGroupChange(tx *sql.Tx, cmd selfCommand, rec selfRecord, c spec.Catalog, admin bool) (any, error) {
	if admin {
		return nil, problem(403, "个人分组与布局只允许账户本人维护")
	}
	rec.cleanGroups(c, cmd.Account)
	id := ""
	if cmd.Action == "layout" {
		layout := cmd.Layout
		if layout == nil || !slices.Contains([]string{"list", "cards"}, layout.Mode) || !slices.Contains([]string{"catalog", "port", "name", "usage", "phase"}, layout.Sort) ||
			len(layout.Columns) != 6 {
			return nil, problem(422, "请选择有效布局")
		}
		seen := map[string]bool{}
		for _, col := range layout.Columns {
			if !slices.Contains([]string{"name", "port", "target", "status", "usage", "endpoints"}, col.ID) ||
				col.ID == "name" && col.Hidden || seen[col.ID] || col.Width < 80 || col.Width > 600 {
				return nil, problem(422, "列名称、顺序或宽度无效")
			}
			seen[col.ID] = true
		}
		rec.Layout = layout
	} else {
		q := cmd.Group
		if q == nil {
			return nil, problem(400, "缺少分组操作")
		}
		id = q.ID
		idx := slices.IndexFunc(rec.Groups, func(g selfGroup) bool { return g.ID == id })
		switch q.Op {
		case "create", "rename":
			if !selfName(q.Name) || slices.ContainsFunc(rec.Groups, func(g selfGroup) bool { return g.Name == q.Name && g.ID != id }) {
				return nil, problem(422, "分组名称无效或重复")
			}
			if q.Op == "create" {
				if q.ID != "" || len(rec.Groups) >= 64 {
					return nil, problem(422, "请勿指定新分组编号，个人分组至多 64 个")
				}
				id = identity.Random()
				rec.Groups = append(rec.Groups, selfGroup{ID: id, Name: q.Name, Rules: []string{}})
			} else if idx < 0 {
				return nil, problem(404, "分组不存在")
			} else {
				rec.Groups[idx].Name = q.Name
			}
		case "delete", "up", "down":
			if idx < 0 {
				return nil, problem(404, "分组不存在")
			}
			if q.Op == "delete" {
				rec.Groups = slices.Delete(rec.Groups, idx, idx+1)
			} else {
				to := idx + 1
				if q.Op == "up" {
					to = idx - 1
				}
				if to < 0 || to >= len(rec.Groups) {
					return nil, problem(409, "已经到达分组边界")
				}
				rec.Groups[to], rec.Groups[idx] = rec.Groups[idx], rec.Groups[to]
			}
		case "add", "remove", "replace":
			if len(q.Rules) < 1 || len(q.Rules) > 5000 || len(q.Groups) > 32 || len(q.Groups) == 0 && q.Op != "replace" {
				return nil, problem(422, "请核对所选规则和分组数量")
			}
			selected := map[string]bool{}
			valid := selfMutable(rec, c, cmd.Account)
			for _, rule := range q.Rules {
				if selected[rule] || !valid[rule] {
					return nil, problem(403, "包含重复、只读或无权管理的规则")
				}
				selected[rule] = true
			}
			picked := map[string]bool{}
			for _, group := range q.Groups {
				if picked[group] || !slices.ContainsFunc(rec.Groups, func(g selfGroup) bool { return g.ID == group }) {
					return nil, problem(403, "所选分组无效")
				}
				picked[group] = true
			}
			counts := map[string]int{}
			for i, g := range rec.Groups {
				members := map[string]bool{}
				for _, rule := range g.Rules {
					members[rule] = true
				}
				if picked[g.ID] || q.Op == "replace" {
					for _, rule := range q.Rules {
						if picked[g.ID] && q.Op != "remove" {
							members[rule] = true
						} else {
							delete(members, rule)
						}
					}
				}
				rows := []string{}
				for rule := range members {
					counts[rule]++
					if counts[rule] > 32 {
						return nil, problem(422, "单条规则最多加入 32 组")
					}
					rows = append(rows, rule)
				}
				slices.Sort(rows)
				rec.Groups[i].Rules = rows
			}
		default:
			return nil, problem(400, "不支持的分组操作")
		}
	}
	if cmd.Preview {
		return map[string]string{"status": "preview"}, nil
	}
	rec.Version++
	if e := persist.Save(tx, "selfservice/"+cmd.Account, rec); e != nil {
		return nil, e
	}
	return map[string]string{"status": "succeeded", "id": id}, audit(tx, "selfservice:portal:"+cmd.Account, "selfservice_"+cmd.Action, cmd.Account+"/"+id)
}
