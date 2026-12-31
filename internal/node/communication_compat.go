package node

import (
	"reflect"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only the previous authenticated reply may authorize request extensions.
// Node capabilities describe support in the other direction.
func (n *Node) negotiated(feature string) bool { return slices.Contains(n.features, feature) }

func (n *Node) admissionReport(r *spec.Report) {
	if n.negotiated(spec.EntryGateFeature) {
		r.EntryGate = n.entryDigest
	}
	if n.negotiated(spec.SharedFeature) {
		n.sharedUsage(r)
	}
}
func (n *Node) admissionReply(reply spec.Reply) error {
	if n.negotiated(spec.EntryGateFeature) {
		if err := n.updateEntryGate(reply.EntryGate); err != nil {
			return err
		}
	}
	if n.negotiated(spec.SharedFeature) {
		return n.sharedReply(reply)
	}
	return nil
}

// The pre-extension controller can still receive the original bandwidth
// counters. Its strict decoder cannot interpret the new admission fields.
func legacyAccountFeedback(report *spec.AccountReport) *spec.AccountReport {
	if report == nil {
		return nil
	}
	v := *report
	v.Pools = slices.Clone(report.Pools)
	for i := range v.Pools {
		p := &v.Pools[i]
		p.AccountThresholds = spec.AccountThresholds{}
		p.MaxIPs, p.MaxConnections, p.IPs, p.Connections, p.Confirmed = 0, 0, 0, 0, 0
	}
	return &v
}

// A missing extension is not an instruction to revoke the last confirmed
// local admission limit. A matching legacy pause or tighter speed cap can
// still reduce the available service, but cannot lift a restriction.
func (n *Node) preserveAdmission(next []spec.AccountLimit) []spec.AccountLimit {
	out := slices.Clone(next)
	for _, current := range n.accountLimits {
		if current.MaxIPs == 0 && current.MaxConnections == 0 {
			continue
		}
		i := slices.IndexFunc(out, func(v spec.AccountLimit) bool { return v.Pool == current.Pool })
		if i < 0 {
			out = append(out, current)
			continue
		}
		incoming := out[i]
		current.Paused = current.Paused || incoming.Paused
		if current.Paused {
			current.BytesPerSecond = 0
		} else if incoming.BytesPerSecond != 0 && (current.BytesPerSecond == 0 || incoming.BytesPerSecond < current.BytesPerSecond) {
			current.BytesPerSecond = incoming.BytesPerSecond
		}
		out[i] = current
	}
	return out
}

// A legacy manager cannot safely modify listeners with unsupported durable
// restrictions. A pure removal is safe and remains available for shutdown.
func (n *Node) compatibleAdmission(next []spec.Listener) bool {
	gate := n.entryDigest != "" && !n.negotiated(spec.EntryGateFeature)
	credit := !n.negotiated(spec.ContinuityFeature) && slices.ContainsFunc(n.applied.Listeners, spec.Listener.UsesMeterCredit)
	shared := !n.negotiated(spec.SharedFeature) && slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool { return len(l.Shared) > 0 })
	sessions := !n.negotiated(spec.AccountSessionFeature) && slices.ContainsFunc(n.accountLimits, func(v spec.AccountLimit) bool { return v.MaxIPs != 0 || v.MaxConnections != 0 })
	bonus := !n.negotiated(spec.BonusFeature) && slices.ContainsFunc(n.applied.Listeners, spec.Listener.UsesBonus)
	managed := !n.negotiated(spec.ManagedWGFeature) && slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool { return l.WGVersion != 0 })
	filtered := !n.negotiated(spec.FilterFeature) && slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool { return l.NodeLimits.Filtering() })
	targets := !n.negotiated(spec.SelfTargetFeature) && slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool { return l.SelfTargets != nil })
	access := len(n.applied.AccessGroups) > 0 && !n.negotiated(spec.AccessFeature)
	products := !n.negotiated(spec.AccountPolicyFeature) && (slices.ContainsFunc(n.applied.Listeners, spec.Listener.UsesProductRate) || slices.ContainsFunc(n.accountLimits, func(v spec.AccountLimit) bool { return v.AccountThresholds != (spec.AccountThresholds{}) }))
	v24 := !n.negotiated(spec.ExtendedCapabilities) && slices.ContainsFunc(n.applied.Listeners, spec.Listener.Requires24)
	if !credit && !v24 && !products && !gate && !shared && !sessions && !bonus && !managed && !filtered && !targets && !access {
		return true
	}
	old := make(map[string]spec.Listener, len(n.applied.Listeners))
	for _, l := range n.applied.Listeners {
		old[l.ID] = l
	}
	for _, l := range next {
		if prior, ok := old[l.ID]; !ok || !reflect.DeepEqual(prior, l) {
			return false
		}
	}
	return true
}

// The legacy strict decoder knows the outer limit report but rejects
// optional fields added in later releases. Redact only the wire copy.
func (n *Node) compatibleLimits(raw *spec.LimitReport) *spec.LimitReport {
	if raw == nil {
		return nil
	}
	v := *raw
	if !n.negotiated(spec.ResponseFilterFeature) {
		v.ReplyDenied = 0
	}
	if !n.negotiated(spec.AccountPolicyFeature) && slices.ContainsFunc(v.Entries, func(l spec.LimitUsage) bool { return l.ProductLimited || l.ProductBPS != 0 }) {
		v.Entries = slices.Clone(v.Entries)
		for i := range v.Entries {
			v.Entries[i].ProductLimited = false
			v.Entries[i].ProductBPS = 0
		}
	}
	if !n.negotiated(spec.FilterFeature) {
		v.HTTPDenied, v.TLSDenied, v.SOCKSDenied, v.Unclassified = 0, 0, 0, 0
	}
	if !n.negotiated(spec.NICLimitFeature) {
		v.NIC = nil
	}
	if !n.negotiated(spec.BonusFeature) && slices.ContainsFunc(v.Entries, func(l spec.LimitUsage) bool { return l.Bonus != nil }) {
		v.Entries = slices.Clone(v.Entries)
		for i := range v.Entries {
			v.Entries[i].Bonus = nil
		}
	}
	return &v
}
