package planner

import (
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"maps"
	"slices"
	"unicode/utf8"
)

// ResolveCatalog materializes references before validating or persisting a
// preview. A vendor mapping is a separate contract and never follows a change
// of destination without an explicit matching update.
func ResolveCatalog(c spec.Catalog) (spec.Catalog, error) {
	var bad spec.Catalog
	if len(c.Services) > spec.MaxServices {
		return bad, fmt.Errorf("目录线路上限为 %d 条", spec.MaxServices)
	}
	groups, err := access.Normalize(c.AccessGroups)
	if err != nil {
		return bad, err
	}
	c.AccessGroups = groups
	if err := resolveGroups(&c); err != nil {
		return bad, err
	}
	for i := range c.Templates {
		if c.Templates[i].AccessGroup != "" && len(c.Templates[i].Allow) == 0 {
			c.Templates[i].Allow = []string{}
		}
	}
	validLocation := func(p *spec.Location) bool {
		return p == nil || p.Latitude >= -90 && p.Latitude <= 90 && p.Longitude >= -180 && p.Longitude <= 180
	}
	for _, d := range c.Destinations {
		if !validLocation(d.Location) {
			return bad, fmt.Errorf("落地 %s 经纬度超出范围", d.ID)
		}
	}
	for _, n := range c.Nodes {
		if !validLocation(n.Location) {
			return bad, fmt.Errorf("节点 %s 经纬度超出范围", n.ID)
		}
	}
	for _, m := range c.Mappings {
		if !validLocation(m.Location) {
			return bad, fmt.Errorf("映射 %s 经纬度超出范围", m.ID)
		}
	}
	if len(c.Destinations) > 5000 {
		return bad, fmt.Errorf("落地资源超过 5000 个")
	}
	c.Destinations = slices.Clone(c.Destinations)
	targets := map[string]string{}
	for i, d := range c.Destinations {
		if err := checkID("落地资源", d.ID, d.Name, targets[d.ID] != ""); err != nil {
			return bad, err
		}
		if d.Name == "" {
			return bad, fmt.Errorf("落地资源名称不能为空")
		}
		addr, e := endpoint(d.Target)
		if e != nil {
			return bad, fmt.Errorf("落地资源 %s · %w", d.Name, e)
		}
		c.Destinations[i].Target = addr
		targets[d.ID] = addr
	}
	c.Services = slices.Clone(c.Services)
	for i, s := range c.Services {
		if s.DestinationID != "" {
			target, ok := targets[s.DestinationID]
			if !ok {
				return bad, fmt.Errorf("线路 %s 引用了不存在的落地资源 %s", s.ID, s.DestinationID)
			}
			c.Services[i].Target = target
		}
		if s.RestartToken != "" && !idPattern.MatchString(s.RestartToken) {
			return bad, fmt.Errorf("线路 %s 重启标识不正确", s.ID)
		}
		if len(s.Groups) > 16 {
			return bad, fmt.Errorf("线路 %s 分组上限 16 个", s.ID)
		}
		for j, g := range s.Groups {
			if g == "" || !validText(g) || utf8.RuneCountInString(g) > 32 || slices.Contains(s.Groups[:j], g) {
				return bad, fmt.Errorf("线路 %s 分组无效或重复，限 32 字", s.ID)
			}
		}
	}
	c.Nodes = slices.Clone(c.Nodes)
	ids := map[string]bool{}
	for _, n := range c.Nodes {
		ids[n.ID] = true
	}
	perSource := map[string]string{}
	for i, n := range c.Nodes {
		if len(n.ReachableFrom) == 0 {
			continue
		}
		if len(n.ReachableFrom) > 1000 {
			return bad, fmt.Errorf("节点 %s 地址覆盖过多", n.ID)
		}
		overrides := maps.Clone(n.ReachableFrom)
		for from, addr := range overrides {
			if from == n.ID || !ids[from] {
				return bad, fmt.Errorf("节点 %s 引用了无效上游 %s", n.ID, from)
			}
			h, e := host(addr)
			if e != nil {
				return bad, fmt.Errorf("从 %s 访问 %s · %w", from, n.ID, e)
			}
			if ip, valid := ipAddress(h, false); valid && n.Bind != "" {
				bind, ok := ipAddress(n.Bind, true)
				if ok && bind.Is4() != ip.Is4() {
					return bad, fmt.Errorf("从 %s 访问 %s 的地址与监听的 IP 版本不匹配", from, n.ID)
				}
			}
			overrides[from] = h
			key := from + "\x00" + h
			if other := perSource[key]; other != "" && other != n.ID {
				return bad, fmt.Errorf("从 %s 到 %s 和 %s 的覆盖地址重复", from, other, n.ID)
			}
			perSource[key] = n.ID
		}
		c.Nodes[i].ReachableFrom = overrides
	}
	return c, nil
}
