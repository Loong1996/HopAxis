package node

import "github.com/Loong1996/HopAxis/v2/internal/spec"

// Prefer the negotiated control protocol and the older controller's
// capabilities. Do not truncate the executable's actual capabilities, or
// lose the ability to negotiate the next full snapshot after a downgrade.
func legacyCapabilities(drivers []string) []string {
	if len(drivers) <= spec.LegacyCapabilityLimit {
		return drivers
	}
	out := make([]string, 0, spec.LegacyCapabilityLimit)
	// These fields have dependencies in the baseline and feedback records.
	rank := func(name string) int {
		switch name {
		case "native", "limits-v1", "updates-v1", "maint-v1",
			spec.CommunicationFeature, spec.ContinuityFeature, spec.AccessFeature, spec.AccountLimitFeature, spec.AccountSessionFeature, spec.AccountPolicyFeature,
			spec.EntryGateFeature, spec.SharedFeature, spec.GOSTWireGuardFeature, spec.ManagedWGFeature,
			spec.BonusFeature, spec.SelfTargetFeature, spec.FilterFeature, spec.NICLimitFeature, spec.StreamFeature:
			return 0
		case spec.NativeExitFeature, spec.StageFeature, spec.TargetProbeFeature, spec.AddressFamilyFeature,
			spec.SocatUDPFeature, spec.FXPReverseFeature, spec.FXPMultiFeature, spec.FXPOptionsFeature, spec.FXPWGFeature,
			spec.PluginBBRAdvanced, spec.IngressManaged, "nftables-managed", "iptables-managed":
			return 2
		}
		return 1
	}
	seen := map[string]bool{}
	for priority := range 3 {
		for _, d := range drivers {
			if !seen[d] && rank(d) == priority {
				seen[d] = true
				out = append(out, d)
				if len(out) == spec.LegacyCapabilityLimit {
					return out
				}
			}
		}
	}
	return out
}
