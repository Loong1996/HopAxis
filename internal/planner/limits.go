package planner

import (
	"fmt"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Policies are applied after port reservation, before comparison. Changes to
// limits alter neither a listener's identity nor its preferred port.
func applyLimits(c spec.Catalog, plan *spec.Plan) error {
	nodes := make(map[string]*spec.NodeLimits)
	services := make(map[string]*spec.ServiceLimits)
	shared := map[string][]spec.SharedBinding{}
	grants := map[string]spec.SharedQuota{}
	templates := make(map[string]string)
	for _, t := range c.Templates {
		templates[t.ID] = t.Driver
	}
	for _, n := range c.Nodes {
		if err := n.Limits.Validate(); err != nil {
			return fmt.Errorf("节点 %s · %w", n.ID, err)
		}
		nodes[n.ID] = n.Limits.Clone()
	}
	for _, s := range c.Services {
		if err := s.Limits.Validate(); err != nil {
			return fmt.Errorf("线路 %s · %w", s.ID, err)
		}
		if s.Limits != nil && kernelNAT(templates[s.TemplateID]) {
			return fmt.Errorf("线路 %s 使用 %s，不能设置会话限制、有效期或流量额度", s.ID, templates[s.TemplateID])
		}
		for kind, q := range []*spec.SharedQuota{s.SharedQuota, s.GrantQuota} {
			if q == nil {
				continue
			}
			if err := q.Validate(kind == 1); err != nil || q.MeterCredit() || kernelNAT(templates[s.TemplateID]) || q.Raw() == 0 {
				return fmt.Errorf("线路 %s 的严格共享额度无效或内核无法执行", s.ID)
			}
			key := ServiceQuotaID(s.ID, s.Owner, q.Epoch)
			if kind == 1 {
				if s.Owner == "" || s.Self == nil {
					return fmt.Errorf("线路 %s 未绑定自助授权", s.ID)
				}
				key = GrantQuotaID(s.Owner, q.PoolID, q.Epoch)
				if old, ok := grants[key]; ok && !old.Equal(*q) {
					return fmt.Errorf("授权内各条线路的共享额度必须一致")
				}
				grants[key] = *q
			}
			copy := *q
			copy.PoolID = ""
			shared[s.ID] = append(shared[s.ID], spec.SharedBinding{ID: key, Policy: copy})
		}
		if b, ok := plan.MeterPools[s.MeterGrant()]; ok {
			driver := templates[s.TemplateID]
			if kernelNAT(driver) || driver == "external" || !b.Policy.MeterCredit() || b.Policy.Validate(false) != nil {
				return fmt.Errorf("线路 %s 必须使用能在本地执行离线额度的转发驱动", s.ID)
			}
			shared[s.ID] = append(shared[s.ID], b)
		}
		services[s.ID] = s.Limits
	}
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		l.NodeLimits = nodes[l.NodeID]
		if l.Role == "entry" {
			l.Limits = services[l.ServiceID]
			l.Shared = shared[l.ServiceID]
			if len(l.Shared) > 0 && !l.Meter {
				return fmt.Errorf("线路 %s 的严格共享额度要求入口计量", l.ServiceID)
			}
		}
		if kernelNAT(l.Driver) && l.NodeLimits != nil {
			return fmt.Errorf("节点 %s 使用 %s，不能设置动态限速或会话限制", l.NodeID, l.Driver)
		}
	}
	return nil
}

// ServiceQuotaID keeps a stopped rule tied to the same ledger while there
// is no active entry from which to read its shared binding.
func ServiceQuotaID(service, owner, epoch string) string {
	return identity("service-quota", service, owner, epoch)
}

// GrantQuotaID is also used by the entitlement ledger when every rule is paused.
func GrantQuotaID(owner, pool, epoch string) string {
	return identity("grant-quota", owner, pool, epoch)
}
