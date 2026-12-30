package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
)

// HealthFeature has no v1 fallback. An absent or invalid local permission
// file never enables independent tests. A customer route test is separately
// bound to a single already-applied forwarding listener and generation.
const HealthFeature = "health-probes-v1"

var ErrHealthPermit = errors.New("本机检测许可无效，请核对单个目标、地址、端口和权限范围")

// URL probes pin Address to one operator-approved public IP. Preserve the
// original TLS server name and Host. No user info, queries, fragments,
// encoded paths or redirects are accepted.
type HealthEndpoint struct {
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Address string `json:"address,omitempty"`
}
type HealthStation struct {
	Address string   `json:"address"`
	Port    int      `json:"port,omitempty"`
	Methods []string `json:"methods"`
}
type HealthIperf struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	Client  string `json:"client"`
	Seconds int    `json:"seconds"`
	Mbps    int    `json:"mbps"`
	MiB     int    `json:"mib"`
}
type HealthPermission struct {
	Managed      []HealthSite     `json:"managed_https,omitempty"`
	ReferenceDNS string           `json:"reference_dns,omitempty"`
	Carriers     []CarrierPath    `json:"carriers,omitempty"`
	Version      int              `json:"version"`
	Checks       []HealthEndpoint `json:"checks,omitempty"`
	Stations     []HealthStation  `json:"stations,omitempty"`
	Iperf        []HealthIperf    `json:"iperf3,omitempty"`
	Public       []string         `json:"public_services,omitempty"`
}
type HealthManifest struct {
	State  string           `json:"state"`
	Policy HealthPermission `json:"policy"`
	Trace  bool             `json:"traceroute,omitempty"`
	MTR    bool             `json:"mtr,omitempty"`
	Iperf  bool             `json:"iperf3,omitempty"`
}

func (m HealthManifest) Fingerprint() string {
	b, _ := json.Marshal(m)
	digest := sha256.Sum256(b)
	return hex.EncodeToString(digest[:])
}

func HealthIP(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && !ip.Is4In6() && ip.String() == s && PublicSelfIP(ip)
}
func (t HealthEndpoint) Host() string {
	if t.Kind == "ping" {
		return t.Target
	}
	if t.Kind == "tcping" {
		host, _, _ := net.SplitHostPort(t.Target)
		return host
	}
	return t.Address
}
func (t HealthEndpoint) Validate() error {
	switch t.Kind {
	case "ping":
		if t.Address != "" || !HealthIP(t.Target) {
			return ErrHealthPermit
		}
	case "tcping":
		ip, err := netip.ParseAddrPort(t.Target)
		if t.Address != "" || err != nil || ip.Port() == 0 || ip.String() != t.Target || !HealthIP(ip.Addr().String()) {
			return ErrHealthPermit
		}
	case "http", "https":
		u, err := url.Parse(t.Target)
		if err != nil || len(t.Target) > 512 || u.Scheme != t.Kind || !strings.HasPrefix(t.Target, t.Kind+"://") || u.Opaque != "" || u.Host == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || u.String() != t.Target || strings.ContainsAny(t.Target, "#%\\") || !HealthIP(t.Address) {
			return ErrHealthPermit
		}
		if u.Path != "" && u.Path != "/" && path.Clean(u.Path) != strings.TrimSuffix(u.Path, "/") {
			return ErrHealthPermit
		}
		host := u.Hostname()
		if HealthIP(host) {
			if host != t.Address {
				return ErrHealthPermit
			}
		} else if name, e := SelfDomain(host); e != nil || host != name {
			return ErrHealthPermit
		}
		authority := host
		if strings.Contains(host, ":") {
			authority = "[" + host + "]"
		}
		if raw := u.Port(); raw != "" {
			port, e := strconv.Atoi(raw)
			if e != nil || port < 1 || port > 65535 || strconv.Itoa(port) != raw {
				return ErrHealthPermit
			}
			authority = net.JoinHostPort(host, raw)
		}
		if authority != u.Host {
			return ErrHealthPermit
		}
	default:
		return ErrHealthPermit
	}
	return nil
}
func (s HealthStation) Validate() error {
	if !HealthIP(s.Address) || len(s.Methods) < 1 || len(s.Methods) > 4 {
		return ErrHealthPermit
	}
	for i, v := range s.Methods {
		if !slices.Contains([]string{"ping", "tcping", "traceroute", "mtr"}, v) || slices.Contains(s.Methods[:i], v) {
			return ErrHealthPermit
		}
	}
	if slices.Contains(s.Methods, "tcping") {
		if s.Port < 1 || s.Port > 65535 {
			return ErrHealthPermit
		}
	} else if s.Port != 0 {
		return ErrHealthPermit
	}
	return nil
}
func (p HealthIperf) Validate() error {
	if !HealthIP(p.Address) || !HealthIP(p.Client) || p.Client == p.Address || strings.Contains(p.Address, ":") != strings.Contains(p.Client, ":") || p.Port < 1024 || p.Port > 65535 || p.Mbps < 1 || p.Mbps > 100 || p.Seconds < 10 || p.Seconds > 90 || p.MiB < 1 || p.MiB > 128 {
		return ErrHealthPermit
	}
	return nil
}
func HealthPublicIDs() []string {
	return []string{"netflix", "disney", "youtube", "spotify", "bilibili", "bahamut", "abema", "tiktok", "gemini", "grok", "chatgpt", "claude"}
}
func (p HealthPermission) Validate() error {
	if len(p.Managed) > 16 || p.ReferenceDNS != "" && (len(p.Public) == 0 || !HealthIP(p.ReferenceDNS)) {
		return ErrHealthPermit
	}
	for i, v := range p.Managed {
		if !v.Valid() || slices.Contains(p.Managed[:i], v) {
			return ErrHealthPermit
		}
	}
	if p.Version != 1 || len(p.Carriers) > 32 || len(p.Checks) > 32 || len(p.Stations) > 16 || len(p.Iperf) > 8 || len(p.Public) > len(HealthPublicIDs()) {
		return ErrHealthPermit
	}
	seen := map[string]bool{}
	for _, v := range p.Carriers {
		if v.Validate() != nil || seen[v.Digest()] {
			return ErrCarrierPermit
		}
		seen[v.Digest()] = true
	}
	for i, t := range p.Checks {
		if t.Validate() != nil || slices.Contains(p.Checks[:i], t) {
			return ErrHealthPermit
		}
	}
	for i, t := range p.Stations {
		if t.Validate() != nil || slices.ContainsFunc(p.Stations[:i], func(v HealthStation) bool { return t.Address == v.Address }) {
			return ErrHealthPermit
		}
	}
	for i, t := range p.Iperf {
		if t.Validate() != nil || slices.Contains(p.Iperf[:i], t) {
			return ErrHealthPermit
		}
	}
	for i, t := range p.Public {
		if !slices.Contains(HealthPublicIDs(), t) || slices.Contains(p.Public[:i], t) {
			return ErrHealthPermit
		}
	}
	return nil
}

// HealthTask is private to the authenticated control channel. The user never
// supplies any of its route references, argument vectors or timeout values.
type HealthBinding struct {
	Service    string `json:"service"`
	Operation  string `json:"operation"`
	Generation int64  `json:"generation"`
	Listener   string `json:"listener"`
	Next       string `json:"next,omitempty"`
	Role       string `json:"role"`
}
type HealthTask struct {
	Managed    string         `json:"managed,omitempty"`
	CompareDNS bool           `json:"compare_dns,omitempty"`
	ID         string         `json:"id"`
	Scope      string         `json:"scope"`
	Policy     string         `json:"policy,omitempty"`
	Expires    int64          `json:"expires"`
	TimeoutMS  int            `json:"timeout_ms"`
	Expected   int            `json:"expected,omitempty"`
	Endpoint   HealthEndpoint `json:"endpoint"`
	Binding    *HealthBinding `json:"binding,omitempty"`
	Iperf      *HealthIperf   `json:"iperf3,omitempty"`
	Family     int            `json:"family,omitempty"`
	Protected  []string       `json:"protected,omitempty"`
}
type HealthHop struct {
	Index     int     `json:"index"`
	Sent      int     `json:"sent"`
	Received  int     `json:"received"`
	MinMS     float64 `json:"min_ms"`
	AverageMS float64 `json:"average_ms"`
	MaxMS     float64 `json:"max_ms"`
	JitterMS  float64 `json:"jitter_ms"`
}
type HealthResult struct {
	DNS        string      `json:"dns,omitempty"`
	ID         string      `json:"id"`
	State      string      `json:"state"`
	Code       string      `json:"code"`
	HTTP       int         `json:"http,omitempty"`
	LatencyMS  int64       `json:"latency_ms"`
	Hops       []HealthHop `json:"hops,omitempty"`
	Bytes      int64       `json:"bytes,omitempty"`
	DurationMS int64       `json:"duration_ms,omitempty"`
	Region     string      `json:"region,omitempty"`
}
type HealthReport struct {
	Manifest *HealthManifest `json:"manifest,omitempty"`
	Result   *HealthResult   `json:"result,omitempty"`
}
type HealthCommand struct {
	Known string      `json:"known,omitempty"`
	Task  *HealthTask `json:"task,omitempty"`
}
