package assistant

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Managed endpoints are chosen from the console. Legacy deployment records
// keep their established policy, including any explicitly configured LAN.
var apiPath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)
var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
var excludedModelIPs = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func modelPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, block := range excludedModelIPs {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

func localModel(ip netip.Addr) bool {
	return ip == netip.MustParseAddr("127.0.0.1") || ip == netip.IPv6Loopback()
}

// ModelEndpoint accepts either an API base or the complete Chat Completions
// URL. A loopback listener needs both a literal, canonical IP and consent.
func ModelEndpoint(preset, endpoint string, local bool) (string, bool) {
	if preset != "" {
		if endpoint != "" || local {
			return "", false
		}
		endpoint = presets[preset]
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || len(u.Hostname()) > 253 || u.User != nil || len(endpoint) > 2000 ||
		strings.ContainsAny(endpoint, "?#%\\") || strings.HasSuffix(u.Host, ":") {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	ip, parse := netip.ParseAddr(host)
	if local {
		port, e := strconv.ParseUint(u.Port(), 10, 16)
		if parse != nil || !localModel(ip) || e != nil || port < 1024 || u.Scheme != "http" && u.Scheme != "https" {
			return "", false
		}
	} else {
		if u.Scheme != "https" || u.Port() != "" && u.Port() != "443" {
			return "", false
		}
		if parse == nil {
			if !modelPublic(ip) {
				return "", false
			}
		} else {
			parts := strings.Split(host, ".")
			if len(parts) < 2 || strings.Trim(parts[len(parts)-1], "0123456789") == "" {
				return "", false
			}
			for _, part := range parts {
				if !hostLabel.MatchString(part) {
					return "", false
				}
			}
		}
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path == "" {
		u.Path = "/v1"
	}
	if !apiPath.MatchString(u.Path) || path.Clean(u.Path) != u.Path {
		return "", false
	}
	if !strings.HasSuffix(u.Path, "/chat/completions") {
		u.Path += "/chat/completions"
	}
	return u.String(), true
}

// Validate the complete DNS answer immediately before each connection.
// Dial a checked literal without a second lookup; TLS verifies the original
// hostname. A DNS name is never a way to opt into loopback.
func modelDial(ctx context.Context, _ string, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, unavailable
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		if localModel(ip) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		}
		ips = []netip.Addr{ip}
	} else {
		ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
		if err != nil {
			return nil, unavailable
		}
	}
	if port != "443" || len(ips) == 0 || len(ips) > 64 {
		return nil, unavailable
	}
	for _, ip := range ips {
		if !modelPublic(ip) {
			return nil, unavailable
		}
	}
	for _, ip := range ips {
		conn, e := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), port))
		if e == nil {
			return conn, nil
		}
	}
	return nil, unavailable
}

func (p Provider) HasKey() bool  { return p.key != "" }
func (p Provider) Managed() bool { return p.managed }
func (p Provider) WithPrivate(keys []string) Provider {
	p.secrets = append(append([]string{}, p.secrets...), keys...)
	return p.validated()
}

// NewManaged uses a fresh opaque revision on credential changes. The
// external consent binding cannot be used as an offline API key verifier.
func NewManaged(id, revision, label, endpoint, key string, g Generation, local bool, keys []string) Provider {
	normalized, ok := ModelEndpoint("", endpoint, local)
	if !ok || normalized != endpoint || id == "" || revision == "" {
		return Provider{}
	}
	if key != "" && (key == os.Getenv("HOPAXIS_AI_API_KEY") || sharedProfileKey(key)) {
		return Provider{}
	}
	p := Provider{endpoint: endpoint, profile: id, key: key, revision: revision, managed: true, local: local}
	p.secrets = append([]string{}, keys...)
	for _, item := range os.Environ() {
		k, v, _ := strings.Cut(item, "=")
		if strings.HasPrefix(k, "HOPAXIS_AI_KEY_") || k == "HOPAXIS_AI_API_KEY" || k == "HOPAXIS_MCP_TOKEN" {
			p.secrets = append(p.secrets, v)
		}
	}
	if !p.safe(label) {
		return Provider{}
	}
	return p.Tune(g)
}

// Probe sends a fixed, minimal prompt and discards the provider's answer.
func (p Provider) Probe(ctx context.Context) error {
	if p.Binding() == "" {
		return unavailable
	}
	if p.temperature == nil {
		v := 0.3
		p.temperature = &v
	}
	p.maxTokens = 8
	_, err := p.explain(ctx, "Reply with OK.", []byte("OK"))
	return err
}
