package planner

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Reserve one confirmed mapping per service and pool. Multiple authorized
// entries of the same service use that reservation. Rebuild from the last
// committed plan so a preview never consumes stock.
func (b *builder) reserveVendors(previous spec.Plan) error {
	if len(b.pools) == 0 {
		return nil
	}
	now := time.Now().Unix()
	prior := map[[2]string]string{}
	for _, r := range previous.Routes {
		for _, br := range r.Exits {
			if br.Mapping != "" {
				prior[[2]string{r.ServiceID, br.NodeID}] = br.Mapping
			}
		}
	}
	b.portsByExit = map[[2]string]spec.Mapping{}
	used := map[string]bool{}
	type need struct {
		key      [2]string
		template spec.Template
		target   string
		old      spec.Mapping
	}
	var waiting []need
	matches := func(m spec.Mapping, n need) bool {
		if !m.Confirmed || "@"+m.Pool != n.key[1] || m.Target != n.target || m.Protocol != "both" && m.Protocol != n.template.Protocol {
			return false
		}
		for _, p := range n.template.Paths {
			if len(m.Sources) > 0 && !slices.Contains(m.Sources, p.Entry) {
				return false
			}
		}
		return true
	}
	for _, s := range b.services {
		t := b.templates[s.TemplateID]
		if s.Disabled || t.Policy == nil {
			continue
		}
		for _, id := range t.Policy.Exits {
			if len(b.pools[id]) == 0 {
				continue
			}
			if s.Targets != nil || s.NextStage != "" || s.Self != nil && s.Self.Mode != "fixed" {
				return fmt.Errorf("商家池 %s 只支持单一固定落地", id)
			}
			var err error
			t, err = selfTemplate(t, s)
			if err != nil {
				return err
			}
			n := need{key: [2]string{s.ID, id}, template: t, target: s.Target}
			if m := b.vendors[prior[n.key]]; !used[m.ID] && matches(m, n) {
				if m.ExpiresAt == 0 || m.ExpiresAt > now {
					b.portsByExit[n.key] = m
					used[m.ID] = true
					continue
				}
				// Keep a disabled, expired branch only for existing reservations if
				// no replacement exists. Never make an expired port newly available.
				n.old = m
			}
			waiting = append(waiting, n)
		}
	}
	for _, pool := range b.pools {
		slices.SortFunc(pool, func(a, c spec.Mapping) int { return strings.Compare(a.ID, c.ID) })
	}
	for _, n := range waiting {
		var pick spec.Mapping
		for _, m := range b.pools[n.key[1]] {
			if used[m.ID] || m.ExpiresAt > 0 && m.ExpiresAt <= now || !matches(m, n) {
				continue
			}
			if pick.ID == "" || pick.Protocol == "both" && m.Protocol != "both" {
				pick = m
			}
			if pick.Protocol == n.template.Protocol {
				break
			}
		}
		if pick.ID == "" {
			pick = n.old
		}
		if pick.ID == "" || used[pick.ID] {
			return fmt.Errorf("线路 %s 在商家池 %s 无可用端口，请核对已确认库存、有效期、来源、协议与固定落地", n.key[0], n.key[1])
		}
		b.portsByExit[n.key] = pick
		used[pick.ID] = true
	}
	return nil
}
