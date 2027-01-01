package spec

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Only a node operator may delegate a path subtree on a pinned managed origin.
// A checks entry remains exact and cannot be used to delegate other paths.
type HealthSite struct {
	Service string `json:"service"`
	Prefix  string `json:"prefix"`
	Address string `json:"address"`
}

var healthSitePath = regexp.MustCompile("^/([A-Za-z0-9_-][A-Za-z0-9_.-]*/)*[A-Za-z0-9_-][A-Za-z0-9_.-]*/?$")
var healthServiceName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$")

func (s HealthSite) Valid() bool {
	ep := HealthEndpoint{Kind: "https", Target: s.Prefix, Address: s.Address}
	if !healthServiceName.MatchString(s.Service) || ep.Validate() != nil || !strings.HasSuffix(s.Prefix, "/") {
		return false
	}
	u, _ := url.Parse(s.Prefix)
	// Never delegate an entire origin or a non-standard port.
	return u.Port() == "" && healthSitePath.MatchString(u.Path)
}
func (p HealthPermission) PermitsService(service string, ep HealthEndpoint) bool {
	if ep.Validate() != nil {
		return false
	}
	if service == "" {
		return slices.Contains(p.Checks, ep)
	}
	if ep.Kind != "https" {
		return false
	}
	u, _ := url.Parse(ep.Target)
	return healthSitePath.MatchString(u.Path) && slices.ContainsFunc(p.Managed, func(s HealthSite) bool {
		return s.Valid() && s.Service == service && s.Address == ep.Address && strings.HasPrefix(ep.Target, s.Prefix)
	})
}

// A per-service delegation must still correspond to a directly applied TCP
// destination. Customer, relay and private-network listeners cannot qualify.
func (l Listener) ManagedSite(node, service string, ep HealthEndpoint) bool {
	if ep.Kind != "https" || ep.Validate() != nil || service == "" || l.ID == "" || l.NodeID != node || l.ServiceID != service ||
		l.Role != "entry" || l.Protocol != "tcp" && l.Protocol != "both" || l.SelfTargets != nil || l.WireGuard != "" || l.ExternalProfile != "" ||
		l.Driver == "external" || l.RelayHop || l.Tunnel != nil || l.FXP != nil || strings.HasPrefix(l.Strategy, "reverse") || l.Targets != nil || len(l.RelayPaths) > 0 ||
		len(l.RelayChain) > 0 || len(l.Alternatives) > 0 || l.Native != nil || l.Stream != nil || l.DrainService != "" {
		return false
	}
	if !ValidFamily(l.TargetFamily) || l.TargetFamily != "" && (l.TargetFamily == "ipv6") != strings.Contains(ep.Address, ":") {
		return false
	}
	u, _ := url.Parse(ep.Target)
	return u.Port() == "" && (l.Target == net.JoinHostPort(u.Hostname(), "443") || l.Target == net.JoinHostPort(ep.Address, "443"))
}
