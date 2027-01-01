package planner

import (
	"fmt"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func validateTargetPool(s spec.Service, t spec.Template, primary string) (*spec.TargetPool, error) {
	p := *s.Targets
	if e := p.CheckProbes(t.Protocol, t.Driver, s.Self != nil); e != nil {
		return nil, e
	}
	if s.DestinationID != "" || t.Policy != nil && t.Policy.Strategy == "reverse" ||
		(t.Driver != "native" && t.Driver != "gost") || (t.Driver == "native" && (t.WireGuard != "" || t.Policy != nil)) {
		return nil, fmt.Errorf("目标组仅支持内置直连或正向 GOST 自管隧道，不能同时引用固定落地")
	}
	for _, path := range t.Paths {
		if path.Mapping != "" || (t.Driver == "native" && len(path.Hops) != 0) ||
			(t.Driver == "gost" && t.Policy == nil && len(path.Hops) == 0) {
			return nil, fmt.Errorf("目标组需要内置直连或正向 GOST 自管隧道，不能使用商家映射")
		}
	}
	switch p.Strategy {
	case "failover", "random", "ip_hash", "round_robin":
	default:
		return nil, fmt.Errorf("未知的落地调度方式")
	}
	if len(p.Addresses) < 2 || len(p.Addresses) > 11 {
		return nil, fmt.Errorf("请选择 2–11 个落地地址")
	}
	p.Addresses = slices.Clone(p.Addresses)
	for i, a := range p.Addresses {
		v, e := endpoint(a)
		if e != nil {
			return nil, fmt.Errorf("第 %d 个落地地址无效，%w", i+1, e)
		}
		if slices.Contains(p.Addresses[:i], v) {
			return nil, fmt.Errorf("落地地址重复")
		}
		p.Addresses[i] = v
	}
	if p.Addresses[0] != primary {
		return nil, fmt.Errorf("目标组首项必须与线路主落地一致")
	}
	return &p, nil
}

// Only the public business route is published. Validate every alternate
// destination against the same loop graph, including cross-service cycles.
func (b *builder) targetRoutes(routes []spec.Route) []spec.Route {
	extended := routes[:len(routes):len(routes)]
	for _, r := range routes {
		if p := b.listeners[r.ListenerIDs[0]].Targets; p != nil {
			for _, addr := range p.Addresses[1:] {
				alt := r
				alt.Target = addr
				extended = append(extended, alt)
			}
		}
	}
	return extended
}
