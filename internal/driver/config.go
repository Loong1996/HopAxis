package driver

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

// Each config is owned by the driver. No mutable data is shared with the
// request, the planner, or a subsequent revision.
type config struct {
	auditRevision int64
	// Ephemeral internal ports are only chosen after the original tuple
	// has been reserved. They never appear in assignments or reports.
	servicePorts [2]int
	fxpHTTPHost  string // runtime loopback bridge only; never a user-stream transform
	access       *access.Runtime
	targetAccess *access.Runtime
	selfPeers    *managementPeers
	streamEdge   spec.ExitBranch
	nativeEdge   *spec.ExitBranch
	vendorMeter  *counter
	wire         *wgtunnel.Network
	spec.Listener
	additional   []*config
	relayChain   []*config
	relayBackups []*config // ordered, complete chains for this same exit
	trusted      []netip.Prefix
	address      netip.AddrPort
	allow        []netip.Prefix
	hosts        map[netip.Addr]bool
	tls          *tls.Config
	mux          *relayMux
	targets      map[string]bool
	binary       string
}

func (c *config) accepts(addr netip.Addr) bool {
	addr = addr.Unmap()
	if c.AccessGroup != "" {
		return c.access.Match(c.AccessGroup, addr).Allow
	}
	if c.hosts[addr] {
		return true
	}
	for _, p := range c.allow {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Growing the set of authorized peers or targets must not evict existing
// users. Narrowing rights normally retires old sessions. Only explicit
// retention permits existing TCP streams on a dedicated target pool.
func (c *config) canKeep(next *config) bool {
	if c.Driver == "external" && !reflect.DeepEqual(c.targets, next.targets) {
		return false
	}
	a, b := c.Listener, next.Listener
	if reflect.DeepEqual(a, b) {
		return true
	}
	if c.Driver == "nftables" || c.Driver == "iptables" {
		return false
	}
	allowed := make(map[string]bool, len(b.Allow))
	for _, s := range b.Allow {
		allowed[s] = true
	}
	for _, s := range a.Allow {
		if !allowed[s] {
			return false
		}
	}
	a.Allow = b.Allow
	if (a.Targets != nil && a.Targets.ProbeSeconds > 0) != (b.Targets != nil && b.Targets.ProbeSeconds > 0) {
		return false
	}
	if b.Targets != nil && b.Targets.KeepSessions && (a.Driver == "native" || a.Driver == "gost") && a.Protocol == "tcp" && a.SelfTargets == nil && b.SelfTargets == nil {
		a.Target, a.Targets = b.Target, b.Targets
	} else if b.Targets != nil {
		previous := []string{a.Target}
		if a.Targets != nil {
			previous = a.Targets.Addresses
		}
		for _, target := range previous {
			if !slices.Contains(b.Targets.Addresses, target) {
				return false
			}
		}
		// New sessions read the current target pool from worker.policy.
		a.Target, a.Targets = b.Target, b.Targets
	}
	if c.exit() && next.exit() {
		for target := range c.targets {
			// New requests, including streams on an existing mux, always
			// authorize against the latest target set in w.policy.
			if !next.targets[target] && (a.DrainService == "" || a.DrainService != b.DrainService) {
				return false
			}
		}
		old := *a.Tunnel
		old.Targets = b.Tunnel.Targets
		a.Tunnel = &old
	}
	return reflect.DeepEqual(a, b)
}

func (c *config) exit() bool { return c.Tunnel != nil && c.Tunnel.Endpoint == "" }
func (c *config) tcp() bool  { return c.Protocol != "udp" || c.exit() }
func (c *config) udp() bool  { return c.Protocol != "tcp" && !c.exit() }

func (c *config) conflicts(other *config) bool {
	if c.Port == 0 || other.Port == 0 {
		return false
	}
	a, b := c.address.Addr(), other.address.Addr()
	return c.Port == other.Port && (c.tcp() && other.tcp() || c.udp() && other.udp()) &&
		a.BitLen() == b.BitLen() && (a == b || a.IsUnspecified() || b.IsUnspecified())
}

// Accept only canonical IP literals or DNS host labels. This also prevents
// external drivers from interpreting targets as flags, URI options or lists.
func parseTarget(target string) (string, int, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" || len(host) > 254 {
		return "", 0, errors.New("expected host:port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return "", 0, errors.New("invalid target port")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.IsUnspecified() || ip.Zone() != "" || ip.IsMulticast() || ip.Is4In6() || ip.String() == "255.255.255.255" {
			return "", 0, errors.New("expected a unicast address")
		}
		return ip.String(), n, nil
	}
	if len(strings.TrimSuffix(host, ".")) > 253 {
		return "", 0, errors.New("invalid DNS name")
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", 0, errors.New("invalid DNS name")
		}
		for _, r := range label {
			if !('0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || r == '-') {
				return "", 0, errors.New("invalid DNS name")
			}
		}
	}
	return strings.ToLower(host), n, nil
}

func (c *config) target(s string) (string, error) {
	host, n, err := parseTarget(s)
	if err != nil {
		return "", err
	}
	if n == c.Port {
		ip, err := netip.ParseAddr(host)
		if err == nil && c.localListener(ip) || host == "localhost" && (c.address.Addr().IsLoopback() || c.address.Addr().IsUnspecified()) {
			return "", errors.New("destination loops back to this listener")
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

func (c *config) localListener(ip netip.Addr) bool {
	bind := c.address.Addr()
	return bind == ip || bind.BitLen() == ip.BitLen() && bind.IsUnspecified() && isLocal(ip)
}

func isLocal(ip netip.Addr) bool {
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if p, err := netip.ParsePrefix(addr.String()); err == nil && p.Addr().Unmap() == ip {
			return true
		}
	}
	return false
}

func (m *Manager) prepare(s spec.Listener) (*config, error) {
	return m.prepareAccess(s, nil)
}
func (m *Manager) prepareAccess(s spec.Listener, groups *access.Runtime) (*config, error) {
	if s.DirectNAT() && m.slots != nil && m.slots.offline.policy.Restricted() {
		return nil, errors.New("直通 NAT 无法执行失联保护")
	}
	if s.DrainService != "" && (s.Driver != "gost" || s.Role != "transit" || s.RelayHop || s.Strategy != "" || s.Tunnel == nil || s.Tunnel.Endpoint != "" || s.Tunnel.Protocol != "tcp" || len(s.Tunnel.Targets) < 2 || len(s.Tunnel.Targets) > 11 || s.SelfTargets != nil) {
		return nil, errors.New("session retention requires a dedicated TCP relay exit")
	}
	c := &config{Listener: s}
	if s.AccessGroup != "" || s.AccessRevision != "" {
		if s.Role != "entry" || s.Driver == "nftables" || s.Driver == "iptables" || len(s.Allow) != 0 || !groups.Valid(s.AccessGroup, s.AccessRevision) {
			return nil, errors.New("入口访问规则组未就绪或版本不匹配")
		}
		c.access = groups
	}
	if p := s.SelfTargets; p != nil && (p.AccessGroup != "" || p.AccessRevision != "") {
		if !groups.Valid(p.AccessGroup, p.AccessRevision) || !((s.Driver == "native" || spec.ManagedNAT(s.Driver)) && s.WireGuard == "" || s.Driver == "gost" && s.Tunnel != nil) {
			return nil, errors.New("落地访问规则组未授权或此驱动不支持逐次核验")
		}
		c.targetAccess = groups
	}
	if err := m.prepareSelfDestination(c); err != nil {
		return nil, err
	}
	if e := prepareLimits(c); e != nil {
		return nil, e
	}
	for _, v := range []int{c.UpMbps, c.DownMbps, c.NodeUpMbps, c.NodeDownMbps} {
		if v < 0 || v > maxMbps {
			return nil, errors.New("bandwidth must be between 0 and 1000000 Mbit/s")
		}
	}
	if c.ID == "" || len(c.ID) > 256 || strings.ContainsAny(c.ID, "\x00\n\r\t") {
		return nil, errors.New("invalid listener ID")
	}
	if e := c.validateStrategy(); e != nil {
		return nil, e
	}
	if (c.Port < 1 && c.Strategy != "reverse-exit") || c.Port > 65535 || c.Protocol != "tcp" && c.Protocol != "udp" && c.Protocol != "both" {
		return nil, errors.New("invalid protocol or listener port")
	}
	ip, err := netip.ParseAddr(c.Bind)
	if err != nil || ip.Zone() != "" || ip.IsMulticast() || ip.Is4In6() || ip.String() == "255.255.255.255" {
		return nil, errors.New("bind must be a local IPv4 or IPv6 literal")
	}
	c.address = netip.AddrPortFrom(ip, uint16(c.Port))
	if err := c.validateFamilies(); err != nil {
		return nil, err
	}
	if err := prepareTransport(c); err != nil {
		return nil, err
	}
	c.Allow = slices.Clone(c.Allow)
	c.hosts = make(map[netip.Addr]bool)
	for _, s := range c.Allow {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, e := netip.ParseAddr(s)
			if e != nil || a.Zone() != "" {
				return nil, errors.New("allow must contain only IP addresses and CIDRs")
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		if p.Addr().Is4In6() || p.Masked() != p {
			return nil, errors.New("noncanonical source prefix")
		}
		if (c.Driver == "nftables" || c.Driver == "iptables" || spec.ManagedNAT(c.Driver)) && !p.Addr().Is4() {
			return nil, errors.New("kernel NAT requires IPv4 sources")
		}
		if c.Transport != nil && c.Transport.ProxyReceive || ip.BitLen() == p.Addr().BitLen() {
			if p.Bits() == ip.BitLen() {
				c.hosts[p.Addr()] = true
			} else {
				c.allow = append(c.allow, p)
			}
		}
	}
	if c.access == nil && len(c.allow) == 0 && len(c.hosts) == 0 && c.Strategy != "reverse-exit" {
		return nil, errors.New("no allowed sources for bind address family")
	}
	if c.Driver != "external" && c.ExternalProfile != "" {
		return nil, errors.New("unexpected external profile")
	}
	if err := m.prepareWG(c); err != nil {
		return nil, err
	}
	switch {
	case c.Native != nil:
		return c.prepareNative()
	case c.Stream != nil:
		return m.prepareStream(c)
	case c.FXP != nil || spec.FXPDriver(c.Driver):
		return m.prepareFXP(c)
	case c.Tunnel != nil:
		if c.Driver != "gost" {
			return nil, errors.New("relay tunnel requires the gost driver")
		}
		t := *c.Tunnel
		t.Targets = slices.Clone(t.Targets)
		c.Tunnel = &t
		if err := c.prepareTunnel(); err != nil {
			return nil, err
		}
		if e := c.prepareAlternatives(); e != nil {
			return nil, e
		}
	default:
		if c.Target, err = c.target(c.Target); err != nil {
			return nil, err
		}
	}
	if err := c.prepareTargets(); err != nil {
		return nil, err
	}
	if c.Tunnel != nil {
		return c, nil
	}
	switch c.Driver {
	case "native":
	case "external":
		if err := m.prepareExternal(c); err != nil {
			return nil, err
		}
	case "realm", "gost", "nginx", "socat":
		if c.Driver == "socat" && c.udp() && m.binaries[spec.SocatUDPFeature] == "" {
			return nil, errors.New("socat lacks verified UDP support")
		}
		c.binary = m.binaries[c.Driver]
		if c.binary == "" {
			return nil, fmt.Errorf("%s unavailable or unsupported version", c.Driver)
		}
	case "nftables-managed", "iptables-managed":
		if !m.natReady(strings.TrimSuffix(c.Driver, "-managed")) {
			return nil, errors.New("managed NAT needs local netfilter authorization")
		}
		addr := c.address.Addr()
		if c.Role != "entry" || !addr.Is4() || !addr.IsGlobalUnicast() || !isLocal(addr) || c.WireGuard != "" || c.Tunnel != nil || c.Stream != nil || c.FXP != nil || c.Strategy != "" {
			return nil, errors.New("managed NAT requires a specific local IPv4 entry")
		}
	case "iptables":
		if !m.natReady("iptables") {
			return nil, errors.New("iptables NAT is disabled")
		}
		if c.Meter && m.ipt != nil && !m.ipt.meterSupported {
			return nil, errors.New("iptables metering requires ipt-meter-v1")
		}
		if err := validateNAT(c); err != nil {
			return nil, err
		}
	case "nftables":
		if !m.natReady("nftables") {
			return nil, errors.New("nftables NAT is disabled")
		}
		if c.Meter && m.nft != nil && !m.nft.meterSupported {
			return nil, errors.New("nftables metering requires nft-meter-v1")
		}
		if err := validateNAT(c); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("unsupported driver")
	}
	return c, nil
}
