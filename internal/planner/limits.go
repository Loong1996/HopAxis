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
		services[s.ID] = s.Limits
	}
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		l.NodeLimits = nodes[l.NodeID]
		if l.Role == "entry" {
			l.Limits = services[l.ServiceID]
		}
		if kernelNAT(l.Driver) && l.NodeLimits != nil {
			return fmt.Errorf("节点 %s 使用 %s，不能设置动态限速或会话限制", l.NodeID, l.Driver)
		}
	}
	return nil
}
