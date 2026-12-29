package planner

import (
	"fmt"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func kernelNAT(d string) bool { return d == "nftables" || d == "iptables" }

func applyTransport(c spec.Catalog, plan *spec.Plan) error {
	for _, l := range plan.Listeners {
		if kernelNAT(l.Driver) && (l.Limits != nil || l.NodeLimits != nil) {
			return fmt.Errorf("内核 NAT 不支持限额策略")
		}
	}
	opts := map[string]*spec.Transport{}
	for _, t := range c.Templates {
		if err := spec.ValidateWireGuard(t); err != nil {
			return fmt.Errorf("模板 %s · %w", t.ID, err)
		}
		if err := t.Transport.Validate(t.Protocol, t.Driver); err != nil {
			return fmt.Errorf("模板 %s · %w", t.ID, err)
		}
		opts[t.ID] = t.Transport
	}
	if err := validateWireGuardPlan(c, plan); err != nil {
		return err
	}
	svc := map[string]*spec.Transport{}
	for _, s := range c.Services {
		svc[s.ID] = opts[s.TemplateID]
	}
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		o := svc[l.ServiceID]
		if l.Role == "entry" && o != nil {
			v := *o
			v.ProxyTrusted = slices.Clone(o.ProxyTrusted)
			l.Transport = &v
		}
	}
	return nil
}
