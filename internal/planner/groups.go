package planner

import (
	"fmt"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Group membership is resolved before authorization. Snapshots also store
// the expanded paths, so a group change is a reviewable routing change.
func resolveGroups(c *spec.Catalog) error {
	nodes := make(map[string]bool, len(c.Nodes))
	for _, n := range c.Nodes {
		nodes[n.ID] = true
	}
	pools := map[string]bool{}
	for _, m := range c.Mappings {
		if m.Pool != "" {
			pools["@"+m.Pool] = true
		}
	}
	index := func(label string, groups []spec.EntryGroup, maxMembers int) (map[string][]string, error) {
		if len(groups) > 1000 {
			return nil, fmt.Errorf("%s最多 1000 个", label)
		}
		out := make(map[string][]string, len(groups))
		for _, g := range groups {
			if err := checkID(label, g.ID, g.Name, out[g.ID] != nil); err != nil {
				return nil, err
			}
			if g.Name == "" || len(g.Nodes) == 0 || len(g.Nodes) > maxMembers {
				return nil, fmt.Errorf("%s需要名称和 1 至 %d 个成员", label, maxMembers)
			}
			seen := map[string]bool{}
			for _, id := range g.Nodes {
				if !nodes[id] && !(label == "出口组" && pools[id]) || seen[id] {
					return nil, fmt.Errorf("%s %s 引用不存在或重复的节点 %s", label, g.Name, id)
				}
				seen[id] = true
			}
			out[g.ID] = g.Nodes
		}
		return out, nil
	}
	entries, e := index("入口组", c.EntryGroups, 1000)
	if e != nil {
		return e
	}
	exits, e := index("出口组", c.ExitGroups, 8)
	if e != nil {
		return e
	}
	c.Templates = slices.Clone(c.Templates)
	total := 0
	for i := range c.Templates {
		t := &c.Templates[i]
		if t.EntryGroup == "" && t.GroupPath != nil {
			return fmt.Errorf("模板 %s 的默认路径缺少入口组", t.ID)
		}
		if t.EntryGroup != "" {
			members := entries[t.EntryGroup]
			if len(members) == 0 {
				return fmt.Errorf("模板 %s 引用未知入口组 %s", t.ID, t.EntryGroup)
			}
			if t.GroupPath != nil {
				if t.GroupPath.Entry != "" || len(t.GroupPath.Hops) > 8 || len(t.GroupPath.HopCandidates) > 8 {
					return fmt.Errorf("入口组默认路径不得指定入口或超过 8 层")
				}
				for _, id := range t.GroupPath.Hops {
					if !nodes[id] {
						return fmt.Errorf("入口组默认路径引用未知节点 %s", id)
					}
				}
				for _, ids := range t.GroupPath.HopCandidates {
					if len(ids) > 7 {
						return fmt.Errorf("入口组默认路径每层最多 7 个备选")
					}
					for _, id := range ids {
						if !nodes[id] {
							return fmt.Errorf("入口组默认路径引用未知备选 %s", id)
						}
					}
				}
				if t.GroupPath.Mapping != "" && !slices.ContainsFunc(c.Mappings, func(m spec.Mapping) bool { return m.ID == t.GroupPath.Mapping }) {
					return fmt.Errorf("入口组默认路径引用未知映射")
				}
			}
			byEntry := make(map[string]spec.Path, len(t.Paths))
			for _, p := range t.Paths {
				if p.Entry == "" || byEntry[p.Entry].Entry != "" {
					return fmt.Errorf("模板 %s 的入口缺失或重复", t.ID)
				}
				byEntry[p.Entry] = p
			}
			t.Paths = make([]spec.Path, 0, len(members))
			for _, id := range members {
				p, ok := byEntry[id]
				if !ok {
					if t.GroupPath == nil {
						return fmt.Errorf("模板 %s 需为新成员 %s 明确选择路径或设置新增成员默认路径", t.ID, id)
					}
					p = *t.GroupPath
					p.Entry = id
				}
				total += 1 + len(p.Hops)
				for _, hs := range p.HopCandidates {
					total += len(hs)
				}
				if total > 65536 {
					return fmt.Errorf("入口组展开超过 65536 个路径节点，请拆分模板")
				}
				t.Paths = append(t.Paths, p)
			}
		}
		if t.ExitGroup != "" {
			ids := exits[t.ExitGroup]
			if len(ids) == 0 {
				return fmt.Errorf("模板 %s 引用未知出口组 %s", t.ID, t.ExitGroup)
			}
			if t.Policy == nil || t.Policy.Strategy == "" {
				return fmt.Errorf("模板 %s 使用出口组前需显式选择出口策略", t.ID)
			}
			p := *t.Policy
			p.Exits = slices.Clone(ids)
			t.Policy = &p
		}
	}
	return nil
}
