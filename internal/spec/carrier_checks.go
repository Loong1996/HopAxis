package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"time"
)

const CarrierFeature = "carrier-check-v1"

var ErrCarrierPermit = errors.New("临时承载路径、地址或专用端口与本机许可不匹配")

// All participants independently pin the same concrete branch. Each link
// has an exact source and a single destination, never an arbitrary URL or
// an unbounded source prefix. Sink is a one-off loopback receiver on the
// approved exit. All fields are non-secret and can be reviewed offline.
type CarrierPoint struct {
	ID      string `json:"id"`
	Bind    string `json:"bind"`
	Address string `json:"address"`
	Source  string `json:"source"`
	Port    int    `json:"port"`
}
type CarrierPath struct {
	FXPV3Options   *FXPV3Options  `json:"fxp_v3_options,omitempty"`
	Template       string         `json:"template"`
	Driver         string         `json:"driver"`
	Protocol       string         `json:"protocol"`
	Nodes          []CarrierPoint `json:"nodes"`
	Sink           int            `json:"sink"`
	WireGuard      string         `json:"wireguard,omitempty"`
	Carrier        string         `json:"carrier,omitempty"`
	FXPV3Transport string         `json:"fxp_v3_transport,omitempty"`
	Stream         string         `json:"stream_profile,omitempty"`
	Reverse        bool           `json:"reverse,omitempty"`
}

func (p CarrierPath) Digest() string {
	b, _ := json.Marshal(p)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func (p CarrierPath) Validate() error {
	if !WireGuardName(p.Template) || len(p.Nodes) < 2 || len(p.Nodes) > 10 || p.Sink < 1024 || p.Sink > 65535 || !slices.Contains([]string{"tcp", "udp", "both"}, p.Protocol) ||
		p.WireGuard != "" && !WireGuardName(p.WireGuard) || p.Stream != "" && !WireGuardName(p.Stream) || p.Reverse && (len(p.Nodes) != 2 || p.Driver != "gost" && p.Driver != "fxp-v2udp") {
		return ErrCarrierPermit
	}
	if e := p.FXPV3Options.Validate(p.Driver, p.Protocol, p.FXPV3Transport); e != nil {
		return e
	}
	switch {
	case FXPDriver(p.Driver):
		if p.Stream != "" || p.Carrier != "" {
			return ErrCarrierPermit
		}
		if _, e := NormalizeFXPV3(p.Driver, p.Protocol, p.FXPV3Transport); e != nil {
			return e
		}
	case p.Driver == "gost":
		if p.Stream != "" || p.FXPV3Transport != "" || p.Reverse && p.Carrier != "" {
			return ErrCarrierPermit
		}
	case p.Driver == "nginx":
		if p.Stream == "" || p.WireGuard != "" || p.Carrier != "" || p.FXPV3Transport != "" || len(p.Nodes) != 2 {
			return ErrCarrierPermit
		}
	case p.Driver == "native":
		if p.Stream != "" || p.WireGuard == "" || p.Carrier != "" || p.FXPV3Transport != "" || len(p.Nodes) != 2 {
			return ErrCarrierPermit
		}
	default:
		return ErrCarrierPermit
	}
	for i, v := range p.Nodes {
		if !WireGuardName(v.ID) || v.Port < 1024 || v.Port > 65535 || v.Port == p.Sink || slices.ContainsFunc(p.Nodes[:i], func(q CarrierPoint) bool { return q.ID == v.ID }) {
			return ErrCarrierPermit
		}
		for _, host := range []string{v.Bind, v.Address, v.Source} {
			ip, e := netip.ParseAddr(host)
			if e != nil || ip.Zone() != "" || ip.String() != host || ip.Is4In6() || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) || p.WireGuard != "" && !WireGuardIP(ip) {
				return ErrCarrierPermit
			}
		}
	}
	if p.Reverse && p.Nodes[0].Port == p.Nodes[1].Port {
		return ErrCarrierPermit
	}
	return nil
}
func (p CarrierPath) Index(node string) int {
	return slices.IndexFunc(p.Nodes, func(v CarrierPoint) bool { return v.ID == node })
}

type CarrierCommand struct {
	ID         string       `json:"id"`
	Path       string       `json:"path"`
	Protocol   string       `json:"protocol"`
	Mode       string       `json:"mode"`
	Generation int64        `json:"generation"`
	Operation  string       `json:"operation"`
	WGVersion  uint64       `json:"wg_version,omitempty"`
	Listeners  []Listener   `json:"listeners"`
	Profile    SpeedProfile `json:"profile"`
	Secret     string       `json:"secret,omitempty"`
	Start      bool         `json:"start,omitempty"`
	Expires    time.Time    `json:"expires"`
}
type CarrierResult struct {
	ID          string      `json:"id"`
	Phase       string      `json:"phase"`
	Code        string      `json:"code,omitempty"`
	Upload      *Throughput `json:"upload,omitempty"`
	Download    *Throughput `json:"download,omitempty"`
	HandshakeMS int64       `json:"handshake_ms,omitempty"`
}

func (c CarrierCommand) Kind() string { return c.Protocol + "-rate" }
func (c CarrierCommand) Budget() (int, int, error) {
	if c.Protocol != "tcp" && c.Protocol != "udp" || c.Mode != "speed" && c.Mode != "probe" || c.Profile.Mbps > 100 ||
		c.Mode == "probe" && (c.Profile.Mbps != 1 || c.Profile.Seconds != 1) {
		return 0, 0, ErrCarrierPermit
	}
	return c.Profile.Budget(c.Kind())
}
