package spec

import "errors"

const FXPReverseFeature = "fxp-v2-backhaul-v1"

func (l Listener) ReverseFXP() bool {
	return l.Driver == "fxp-v2udp" && (l.Strategy == "reverse" || l.Strategy == "reverse-exit")
}

const FXPWGFeature = "fxp-private-v1"

func (l Listener) PrivateFXP() bool {
	return !l.ReverseFXP() && l.WireGuard != "" && (FXPDriver(l.Driver) || l.FXPRelayNext != "")
}

const AddressFamilyFeature = "address-family-v1"

func ValidFamily(v string) bool    { return v == "" || v == "ipv4" || v == "ipv6" }
func (l Listener) HasFamily() bool { return l.ListenFamily != "" || l.TargetFamily != "" }

const TargetProbeFeature = "target-probe-v1"

func (p *TargetPool) Timed() bool {
	return p != nil && (p.ProbeSeconds != 0 || p.FailSeconds != 0 || p.RecoverSeconds != 0 || p.NoFailback || p.KeepSessions)
}
func (p *TargetPool) CheckProbes(protocol, driver string, managed bool) error {
	if !p.Timed() {
		return nil
	}
	if p.Strategy != "failover" || protocol != "tcp" || managed {
		return errors.New("主动探测和保留会话仅用于管理员配置的普通 TCP 主备落地")
	}
	if p.KeepSessions && driver != "native" && driver != "gost" {
		return errors.New("仅内置直连或正向 GOST 可在替换落地时保留已建立会话")
	}
	if p.ProbeSeconds == 0 && p.KeepSessions && p.FailSeconds == 0 && p.RecoverSeconds == 0 && !p.NoFailback {
		return nil
	}
	if p.ProbeSeconds < 5 || p.ProbeSeconds > 3600 || p.FailSeconds < 0 || p.FailSeconds > 86400 || p.RecoverSeconds < 0 || p.RecoverSeconds > 86400 {
		return errors.New("探测间隔应为 5–3600 秒，故障和恢复窗口应为 0–86400 秒")
	}
	return nil
}

// ManagedNAT uses a Netfilter redirect to an admission and accounting
// listener. Keeping the engine names distinct makes old nodes fail closed.
func ManagedNAT(driver string) bool {
	return driver == "nftables-managed" || driver == "iptables-managed"
}

const SocatUDPFeature = "socat-udp-v1"

// Requires24 is consulted before restoring any v2.3 assignment reader.
// An older Node must never acknowledge a policy it cannot enforce.
func (l Listener) Requires24() bool {
	return l.NodeLimits.ExtendedFilter() || l.UsesProductRate() || l.PrivateFXP() || l.ReverseFXP() || l.FXP != nil && (l.FXP.V3Options != nil || l.FXP.Routed && l.Driver != "fxp-v2udp") || ManagedNAT(l.Driver) || l.DrainService != "" || l.Targets.Timed() || l.HasFamily() || l.UsesAccess() || l.Driver == "socat" && l.Protocol != "tcp"
}
