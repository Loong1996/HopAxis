// Self-service authorization never changes the addressing rules for an
// operator-controlled transit hop. Only the final customer destination gets
// this constraint and a Node incapable of enforcing it cannot be scheduled.
package spec

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

const SelfTargetFeature = "self-target-v1"

type SelfRule struct {
	IX       bool               `json:"ix,omitempty"`
	Fronts   []string           `json:"fronts,omitempty"`
	Source   string             `json:"source"`
	Mode     string             `json:"mode"`
	Protocol string             `json:"protocol,omitempty"`
	Proxy    string             `json:"proxy,omitempty"`
	Managed  bool               `json:"managed,omitempty"`
	Override *SelfManagedLimits `json:"managed_limits,omitempty"`
	Stops    []string           `json:"stops,omitempty"`
	Created  time.Time          `json:"created"`
	Policy   *SelfDialPolicy    `json:"policy,omitempty"`
}

// Keep operator-entered ceilings separate from the effective Service limits.
// A renewal or a different number of active entries changes the latter.
// SelfRule is private controller metadata and is never part of a Node command.
type SelfManagedLimits struct {
	Up     int            `json:"up"`
	Down   int            `json:"down"`
	Limits *ServiceLimits `json:"limits,omitempty"`
}

type SelfPortRange struct {
	First uint16 `json:"first"`
	Last  uint16 `json:"last"`
}

// Ranges and Ports are the resource grant. Narrow and NarrowPorts are
// optional, additional template restrictions. Both sets must match. Public
// is explicit so omitting an allowlist never grants unrestricted access.
type SelfDialPolicy struct {
	// Group mode never sets Public or Ranges. Older Nodes therefore reject
	// the policy instead of accidentally accepting an unrestricted target.
	AccessGroup    string          `json:"access_group,omitempty"`
	AccessRevision string          `json:"access_revision,omitempty"`
	Public         bool            `json:"public,omitempty"`
	Ranges         []netip.Prefix  `json:"ranges,omitempty"`
	Narrow         []netip.Prefix  `json:"narrow,omitempty"`
	Ports          []SelfPortRange `json:"ports"`
	NarrowPorts    []SelfPortRange `json:"narrow_ports,omitempty"`
	Domains        []string        `json:"domains,omitempty"`
	Protected      []string        `json:"protected,omitempty"`
	Denied         []string        `json:"denied,omitempty"`
}

var ErrSelfTarget = errors.New("目标地址或端口不符合授权与安全策略")

// Exclude special-use destinations even in explicit-CIDR mode. For IPv6
// restrict unicast to the current global allocation, excluding transition
// mechanisms, documentation and protocol-assignment space.
var selfReserved = func() []netip.Prefix {
	var out []netip.Prefix
	for _, cidr := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"224.0.0.0/4", "240.0.0.0/4", "168.63.129.16/32",
		"2001::/23", "2001:db8::/32", "2002::/16", "2620:4f:8000::/48", "3fff::/20",
	} {
		out = append(out, netip.MustParsePrefix(cidr))
	}
	return out
}()

func PublicSelfIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.Zone() == "" && ip.IsGlobalUnicast() &&
		(ip.Is4() || ip.As16()[0]>>5 == 1) &&
		!slices.ContainsFunc(selfReserved, func(p netip.Prefix) bool { return p.Contains(ip) })
}

func ValidSelfPrefix(p netip.Prefix) bool {
	return p.IsValid() && p == p.Masked() && !p.Addr().Is4In6() && PublicSelfIP(p.Addr()) &&
		(!p.Addr().Is6() || p.Bits() >= 3) && !slices.ContainsFunc(selfReserved, p.Overlaps)
}

// SelfDomain accepts only ordinary ASCII DNS names. IP literals never enter
// this parser, including shorthand forms accepted by historical resolvers.
func SelfDomain(value string) (string, error) {
	if len(value) > 253 || len(value) < 3 || !strings.Contains(value, ".") {
		return "", ErrSelfTarget
	}
	for _, r := range value {
		if r > 127 {
			return "", ErrSelfTarget
		}
	}
	name := strings.ToLower(value)
	labels := strings.Split(name, ".")
	for _, part := range labels {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return "", ErrSelfTarget
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", ErrSelfTarget
			}
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 || tld[0] < 'a' || tld[0] > 'z' {
		return "", ErrSelfTarget
	}
	for _, suffix := range []string{"localhost", "local", "localdomain", "internal", "home.arpa", "onion", "in-addr.arpa", "ip6.arpa", "metadata.google.internal", "metadata.azure.internal"} {
		if name == suffix || strings.HasSuffix(name, "."+suffix) {
			return "", ErrSelfTarget
		}
	}
	return name, nil
}

func inSelfPorts(ranges []SelfPortRange, port int) bool {
	return slices.ContainsFunc(ranges, func(r SelfPortRange) bool { return int(r.First) <= port && int(r.Last) >= port })
}

func (p *SelfDialPolicy) Validate() error {
	if p == nil || len(p.Ports) == 0 || len(p.Domains) > 32 ||
		len(p.Protected) > 16384 || len(p.Denied) > 4096 {
		return ErrSelfTarget
	}
	if p.AccessGroup != "" {
		if p.Public || len(p.Ranges) != 0 || len(p.AccessGroup) > 64 {
			return ErrSelfTarget
		}
	} else if p.Public == (len(p.Ranges) > 0) || p.AccessRevision != "" {
		return ErrSelfTarget
	}
	for _, set := range [][]netip.Prefix{p.Ranges, p.Narrow} {
		if len(set) > 128 {
			return ErrSelfTarget
		}
		for _, r := range set {
			if !ValidSelfPrefix(r) {
				return ErrSelfTarget
			}
		}
	}
	for _, set := range [][]SelfPortRange{p.Ports, p.NarrowPorts} {
		if len(set) > 128 {
			return ErrSelfTarget
		}
		var end uint16
		for _, r := range set {
			if r.First <= end || r.Last < r.First {
				return ErrSelfTarget
			}
			end = r.Last
		}
	}
	for _, d := range p.Domains {
		if value, e := SelfDomain(d); e != nil || d != value {
			return ErrSelfTarget
		}
	}
	return nil
}

func (p *SelfDialPolicy) CheckIP(ip netip.Addr) error {
	if p == nil || !PublicSelfIP(ip) {
		return ErrSelfTarget
	}
	ip = ip.Unmap()
	matches := func(rangeSet []netip.Prefix) bool {
		return slices.ContainsFunc(rangeSet, func(r netip.Prefix) bool { return r.Contains(ip) })
	}
	// Group membership is dynamic. The final dialing Node checks it in
	// addition to this non-bypassable public-address and template filter.
	if p.AccessGroup == "" && !p.Public && !matches(p.Ranges) || len(p.Narrow) > 0 && !matches(p.Narrow) {
		return ErrSelfTarget
	}
	return nil
}

// Destination validates a literal or the original hostname. For a hostname
// the final Node must *also* check every address before dialing a literal.
func (p *SelfDialPolicy) Destination(host string, port int) (string, error) {
	if p == nil || port < 1 || port > 65535 || !inSelfPorts(p.Ports, port) || len(p.NarrowPorts) > 0 && !inSelfPorts(p.NarrowPorts, port) {
		return "", ErrSelfTarget
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		if p.CheckIP(ip) != nil {
			return "", ErrSelfTarget
		}
		host = ip.Unmap().String()
	} else {
		name, err := SelfDomain(host)
		if err != nil || !slices.ContainsFunc(p.Domains, func(suffix string) bool { return name == suffix || strings.HasSuffix(name, "."+suffix) }) {
			return "", ErrSelfTarget
		}
		host = name
	}
	value := net.JoinHostPort(host, strconv.Itoa(port))
	if SelfHostProtected(p.Protected, host) || slices.Contains(p.Denied, value) {
		return "", ErrSelfTarget
	}
	return value, nil
}

func (p *SelfDialPolicy) CheckAddress(target string) error {
	host, raw, e := net.SplitHostPort(target)
	port, parse := strconv.Atoi(raw)
	if e != nil || parse != nil {
		return ErrSelfTarget
	}
	value, err := p.Destination(host, port)
	if err != nil || value != target {
		return ErrSelfTarget
	}
	return nil
}

// SelfPortHold is controller-side inventory. The public plan and the Node
// assignments contain only the actual listeners consuming it.
type SelfPortHold struct {
	Owner       string
	First, Last int
	Ports       map[string][]EntryPort
}

// A wildcard in the management TLS certificate covers exactly one DNS label.
func SelfHostProtected(protected []string, host string) bool {
	if slices.Contains(protected, host) {
		return true
	}
	if _, e := netip.ParseAddr(host); e == nil {
		return false
	}
	_, suffix, ok := strings.Cut(host, ".")
	return ok && slices.Contains(protected, "*."+suffix)
}
