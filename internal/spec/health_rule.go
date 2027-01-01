package spec

import (
	"net/netip"
	"slices"
	"strings"
)

// HealthEndpointAllowed narrows a customer test to an exact, active edge.
// A relay with multiple destinations never grants the customer a choice
// outside its controller-approved service, even if the relay is shared.
func (l Listener) HealthEndpointAllowed(b HealthBinding, target string) bool {
	if l.ID == "" || l.ID != b.Listener || b.Service == "" || l.Role == "entry" && l.ServiceID != b.Service || l.Role != "entry" && l.Role != "transit" {
		return false
	}
	if b.Role == "entry" {
		return l.Role == "entry" && b.Next == "" && target == "" && l.Port > 0
	}
	if target == "" || l.Driver == "external" || l.ExternalProfile != "" || l.WireGuard != "" || strings.HasPrefix(l.Strategy, "reverse") {
		return false
	}
	switch b.Role {
	case "link":
		if l.SelfTargets != nil {
			return false
		}
		ap, e := netip.ParseAddrPort(target)
		if e != nil || ap.Addr().Zone() != "" || ap.Addr().Is4In6() || ap.Port() == 0 || (!ap.Addr().IsGlobalUnicast() && !ap.Addr().IsLoopback()) || b.Next == "" || b.Next == l.ID {
			return false
		}
		if l.Stream != nil && len(l.Stream.Branches) > 0 {
			return slices.ContainsFunc(l.Stream.Branches, func(x ExitBranch) bool { return x.ListenerID == b.Next && x.Endpoint == target })
		}
		return l.SpeedEndpoint(b.Next, target)
	case "final":
		if b.Next != "" || l.Native != nil && l.Role == "entry" || l.RelayHop || l.FXP != nil && l.Role == "entry" || l.Stream != nil && len(l.Stream.Branches) > 0 {
			return false
		}
		if l.Tunnel != nil {
			return l.Role == "transit" && l.Tunnel.Endpoint == "" && slices.Contains(l.Tunnel.Targets, target)
		}
		return target == l.Target || l.Targets != nil && slices.Contains(l.Targets.Addresses, target)
	}
	return false
}

// A UDP-only service cannot be assessed by an unrelated TCP connection.
// Ping is explicitly labelled as a host-only check in the portal.
func (l Listener) HealthMethod(role string) string {
	if role == "entry" {
		return "listener"
	}
	if l.Protocol == "udp" || role == "link" && (l.Driver == "fxp-v2udp" || l.Tunnel != nil && l.Tunnel.Protocol == "udp") {
		return "ping"
	}
	return "tcping"
}
