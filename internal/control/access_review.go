package control

import (
	"reflect"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Show potential exposure for a public default, even when no literal /0 is
// present on the listener. The label is a prompt to review, not a decision.
func broadSource(l spec.Listener, groups []spec.AccessGroup) bool {
	anyPrefix := func(v string) bool { return strings.HasSuffix(v, "/0") }
	if l.AccessGroup == "" {
		return slices.ContainsFunc(l.Allow, anyPrefix)
	}
	for _, g := range groups {
		if g.ID != l.AccessGroup {
			continue
		}
		return g.Default == "allow" || slices.ContainsFunc(g.Rules, func(r spec.AccessRule) bool { return r.Action == "allow" && slices.ContainsFunc(r.Sources, anyPrefix) })
	}
	return true
}

func accessChanges(old, next []spec.AccessGroup) []string {
	var changes []string
	prior := map[string]spec.AccessGroup{}
	for _, g := range old {
		prior[g.ID] = g
	}
	for _, g := range next {
		if before, exists := prior[g.ID]; !exists {
			changes = append(changes, "新增访问规则组 · "+g.Name)
		} else if !reflect.DeepEqual(before, g) {
			changes = append(changes, "更新访问规则组 · "+g.Name)
		}
		delete(prior, g.ID)
	}
	for _, g := range old {
		if _, ok := prior[g.ID]; ok {
			changes = append(changes, "删除访问规则组 · "+g.Name)
		}
	}
	return changes
}
