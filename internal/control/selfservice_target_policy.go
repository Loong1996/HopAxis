package control

import (
	"net"
	"net/netip"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A previously approved customer hostname can have a new, prohibited DNS
// answer. Never try to guess the egress resolver's current answer here.
// Surface one example per rule if a newly prohibited address is possible
// with the rule's actual port and policy. Existing grant/automatic actions
// treat this as a possible conflict until a fresh egress policy is approved.
func (idx targetIndex) selfResolutionHit(v spec.Service) string {
	if v.Self == nil || v.Self.Policy == nil || len(v.Self.Policy.Domains) == 0 {
		return ""
	}
	p := v.Self.Policy
	checked := make(map[string]bool)
	candidate := func(raw string) string {
		host, port, e := net.SplitHostPort(raw)
		if e != nil || checked[port] {
			return ""
		}
		if _, e = netip.ParseAddr(host); e == nil {
			return ""
		}
		checked[port] = true
		for _, value := range idx.answers[port] {
			// Both sets are canonical and sorted on the controller. Avoid
			// expensive range checks for previously applied deny entries.
			if _, denied := slices.BinarySearch(p.Denied, value); denied {
				continue
			}
			if p.CheckAddress(value) == nil {
				return value
			}
		}
		return ""
	}
	if hit := candidate(v.Target); hit != "" {
		return hit
	}
	if v.Targets != nil {
		for _, raw := range v.Targets.Addresses {
			if hit := candidate(raw); hit != "" {
				return hit
			}
		}
	}
	return ""
}
