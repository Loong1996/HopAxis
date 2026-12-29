package planner

import (
	"fmt"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Candidates replace a single managed intermediate at its original depth.
// A fixed exit can only be made selectable by choosing an exit policy.
func (inv *inventory) validateHopCandidates(t spec.Template, p spec.Path) error {
	if len(p.HopCandidates) == 0 {
		return nil
	}
	if t.Driver != "gost" || t.Policy != nil && t.Policy.Strategy == "reverse" {
		return fmt.Errorf("中转候选仅支持正向 GOST 自管隧道")
	}
	if len(p.HopCandidates) > len(p.Hops) {
		return fmt.Errorf("中转候选层数不能超过已配置的中转层数")
	}
	for i, candidates := range p.HopCandidates {
		if len(candidates) == 0 {
			continue
		}
		if t.Policy == nil && i == len(p.Hops)-1 {
			return fmt.Errorf("最后一级为固定出口，如需备用出口请选择多出口策略")
		}
		if len(candidates) >= spec.MaxRelayPaths {
			return fmt.Errorf("每级最多配置 %d 个备用中转", spec.MaxRelayPaths-1)
		}
		for j, id := range candidates {
			if id == p.Hops[i] || slices.Contains(candidates[:j], id) {
				return fmt.Errorf("第 %d 级中转候选 %s 重复", i+1, id)
			}
		}
	}
	if relayPathCount(p) > spec.MaxRelayPaths {
		return fmt.Errorf("中转组合超过 %d 条，请减少备用中转", spec.MaxRelayPaths)
	}
	// Reuse the fixed-edge, source, protocol, loop and exit checks on every
	// reachable combination, even for paths of currently disabled services.
	for _, hops := range relayVariants(p)[1:] {
		v := spec.Path{Entry: p.Entry, Hops: hops, Mapping: p.Mapping}
		if err := inv.path(t, v); err != nil {
			return fmt.Errorf("中转候选 · %w", err)
		}
		t.Paths = []spec.Path{v}
		if err := inv.validatePolicy(t); err != nil {
			return fmt.Errorf("中转候选 · %w", err)
		}
	}
	return nil
}

func relayPathCount(p spec.Path) int {
	n := 1
	for _, choices := range p.HopCandidates {
		n *= 1 + len(choices)
		if n > spec.MaxRelayPaths {
			break
		}
	}
	return n
}

// Use the declared per-level priorities. Try all downstream alternatives
// before replacing an earlier hop. Never change the supplied catalog.
func relayVariants(p spec.Path) [][]string {
	paths := make([][]string, relayPathCount(p))
	paths[0] = p.Hops
	for i := 1; i < len(paths); i++ {
		paths[i] = slices.Clone(p.Hops)
		index := i
		for j := len(p.HopCandidates) - 1; j >= 0; j-- {
			choices := p.HopCandidates[j]
			if k := index % (len(choices) + 1); k != 0 {
				paths[i][j] = choices[k-1]
			}
			index /= len(choices) + 1
		}
	}
	return paths
}
