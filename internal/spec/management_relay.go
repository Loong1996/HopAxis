package spec

import (
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	ManagementRelayFeature      = "management-relay-v1"
	ManagementRelayFrontFeature = "management-relay-front-v1"
	// Negotiated separately so a legacy peer is never told to dial TCP as TLS.
	ManagementRelayTCPFeature = "management-relay-tcp-v1"
	// A locally fixed management route can still forward a different
	// node's TCP channel, but cannot accept route changes for itself.
	ManagementRelayTCPFrontOnly = "management-relay-tcp-front-v1"
	MaxManagementRelays         = 64
)

var managementNodeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
var managementRouteID = regexp.MustCompile(`^[A-Z2-7]{26}$`)
var managementDNS = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

type ManagementRelayRoute struct {
	ID              string `json:"id"`
	Node            string `json:"node"`
	Front           string `json:"front"`
	Mode            string `json:"mode"`
	Listen          string `json:"listen"`
	Source          string `json:"source,omitempty"`
	Endpoint        string `json:"endpoint"`
	SSHAddress      string `json:"ssh_address,omitempty"`
	HostFingerprint string `json:"host_fingerprint,omitempty"`
}

type ManagementEndpoint struct {
	ID       string `json:"id"`
	Endpoint string `json:"endpoint"`
}

// A front can only forward to the controller from its own startup options.
// The endpoints here are for the receiving IX, never front-side destinations.
type ManagementRelayConfig struct {
	// The controller fills this from its active management listener, never
	// from a route submitted by an operator or the connecting IX.
	TCPPort  uint16                 `json:"tcp_port,omitempty"`
	Failback bool                   `json:"failback,omitempty"`
	Revision int64                  `json:"revision"`
	Routes   []ManagementRelayRoute `json:"routes,omitempty"`
	Paths    []ManagementEndpoint   `json:"paths,omitempty"`
	Direct   string                 `json:"direct,omitempty"`
	Probe    int64                  `json:"probe,omitempty"`
}

type ManagementRelayStatus struct {
	ID          string `json:"id"`
	Ready       bool   `json:"ready"`
	PublicKey   string `json:"public_key,omitempty"`
	LatencyMS   int64  `json:"latency_ms"`
	Connections int    `json:"connections"`
	Accepted    int64  `json:"accepted"`
	Attempts    int64  `json:"attempts"`
	Error       string `json:"error,omitempty"`
}

type ManagementRelayReport struct {
	Revision  int64                   `json:"revision"`
	Routes    []ManagementRelayStatus `json:"routes,omitempty"`
	Active    string                  `json:"active,omitempty"`
	LatencyMS int64                   `json:"latency_ms"`
	Error     string                  `json:"error,omitempty"`
}

func ValidManagementRelayID(id string) bool { return managementRouteID.MatchString(id) }

func validManagementHost(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	if ip, err := netip.ParseAddr(s); err == nil {
		return ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast() && !ip.Is4In6()
	}
	for _, part := range strings.Split(s, ".") {
		if !managementDNS.MatchString(part) {
			return false
		}
	}
	return true
}

func ValidManagementEndpoint(value string) bool {
	if !strings.HasPrefix(value, "https://") || strings.ContainsAny(value, "%?#@\\") {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Path != "" || !validManagementHost(u.Hostname()) || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() != "" {
		p, err := strconv.ParseUint(u.Port(), 10, 16)
		return err == nil && p > 0
	}
	return true
}

// ValidManagementTCP is deliberately separate from ValidManagementEndpoint.
// Ordinary console, update and bootstrap URLs continue to require HTTPS.
func ValidManagementTCP(endpoint string) bool {
	addr, ok := strings.CutPrefix(endpoint, "tcp://")
	if !ok || !ValidManagementEndpoint("https://"+addr) {
		return false
	}
	host, port, err := net.SplitHostPort(addr)
	return err == nil && port != "" && len(port) <= 5 && net.JoinHostPort(host, port) == addr
}

func (r ManagementRelayRoute) TCP() bool { return strings.HasPrefix(r.Endpoint, "tcp://") }

func (r ManagementRelayRoute) Validate() error {
	if !ValidManagementRelayID(r.ID) || !managementNodeID.MatchString(r.Node) || !managementNodeID.MatchString(r.Front) || r.Node == r.Front {
		return errors.New("中继、前置或目标节点标识无效，不能向自身中继")
	}
	listen, err := netip.ParseAddrPort(r.Listen)
	if err != nil || listen.Port() < 1024 || !validManagementHost(listen.Addr().String()) || listen.String() != r.Listen {
		return errors.New("请使用明确的本机 IP 和 1024 至 65535 端口，禁止通配地址")
	}
	if !ValidManagementEndpoint(r.Endpoint) && !ValidManagementTCP(r.Endpoint) {
		return errors.New("请填写 IX 可达的 https:// 或 tcp:// 中继地址和端口")
	}
	switch r.Mode {
	case "listen":
		src, err := netip.ParseAddr(r.Source)
		if err != nil || !validManagementHost(r.Source) || src.String() != r.Source || r.SSHAddress != "" || r.HostFingerprint != "" {
			return errors.New("入站中继必须限定到单个 IX 来源 IP，不能附带 SSH 参数")
		}
		u, _ := url.Parse(r.Endpoint)
		if u.Port() == "" {
			return errors.New("请明确指定中继对外端口")
		}
	case "reverse_ssh":
		if listen.Addr().String() != "127.0.0.1" || (r.Endpoint != "https://"+r.Listen && r.Endpoint != "tcp://"+r.Listen) || r.Source != "" {
			return errors.New("反向 SSH 只允许在目标 IX 的 127.0.0.1 监听")
		}
		host, port, err := net.SplitHostPort(r.SSHAddress)
		n, e := strconv.ParseUint(port, 10, 16)
		if err != nil || e != nil || n == 0 || !validManagementHost(host) {
			return errors.New("请输入已授权 IX 的 SSH 主机和端口")
		}
		raw, err := base64.RawStdEncoding.Strict().DecodeString(strings.TrimPrefix(r.HostFingerprint, "SHA256:"))
		if err != nil || len(raw) != 32 || r.HostFingerprint != "SHA256:"+base64.RawStdEncoding.EncodeToString(raw) {
			return errors.New("请通过可信渠道核对 IX 的 SSH 主机 SHA256 指纹")
		}
	default:
		return errors.New("未知的管理中继模式")
	}
	return nil
}

func (r ManagementRelayRoute) SSHUser() string {
	if !ValidManagementRelayID(r.ID) || r.Mode != "reverse_ssh" {
		return ""
	}
	return "ha_r_" + strings.ToLower(r.ID[:20])
}
