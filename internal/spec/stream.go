package spec

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

const StreamFeature = "nginx-stream-v1"

type StreamLink struct {
	Ref      string          `json:"ref"`
	Branches []ExitBranch    `json:"branches,omitempty"`
	Material *StreamMaterial `json:"material,omitempty"`
}
type StreamMaterial struct {
	ServerName  string            `json:"server_name,omitempty"`
	Certificate string            `json:"certificate,omitempty"`
	PrivateKey  string            `json:"private_key,omitempty"`
	Checks      map[string]string `json:"checks"`
}

// Stream permits an optional PROXY header in the original TCP payload.
// Own the outer TLS exclusively in StreamMaterial. Never reinterpret the
// next hop as an inbound trusted proxy, or enable a second TLS or WS layer.
func (t *Transport) StreamCompatible(protocol string) bool {
	return t == nil || protocol == "tcp" && t.Validate(protocol, "nginx") == nil &&
		!t.ProxyReceive && len(t.ProxyTrusted) == 0 && !t.FastOpen && t.TLSServerName == "" && t.WebSocketPath == ""
}

var streamDNS = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Verify leaf and chain order independently of the endpoint performing the
// nginx configuration test. No private bytes are included in an error.
func ValidateStreamPair(m StreamMaterial, server bool, at time.Time) (*x509.Certificate, error) {
	fail := errors.New("证书、域名、完整证书链或私钥不匹配")
	if m.ServerName == "" {
		if m.Certificate != "" || m.PrivateKey != "" {
			return nil, fail
		}
		return nil, nil
	}
	if len(m.ServerName) > 253 || len(m.Certificate) > 96<<10 || len(m.PrivateKey) > 32<<10 {
		return nil, fail
	}
	if _, e := netip.ParseAddr(m.ServerName); e == nil {
		return nil, fail
	}
	for _, label := range strings.Split(m.ServerName, ".") {
		if !streamDNS.MatchString(label) {
			return nil, fail
		}
	}
	var list []*x509.Certificate
	rest := strings.TrimSpace(m.Certificate)
	for rest != "" {
		if !strings.HasPrefix(rest, "-----BEGIN CERTIFICATE-----") || len(list) >= 9 {
			return nil, fail
		}
		p, tail := pem.Decode([]byte(rest))
		if p == nil || p.Type != "CERTIFICATE" || len(p.Headers) > 0 || strings.Count(rest[:len(rest)-len(tail)], "-----BEGIN ") != 1 {
			return nil, fail
		}
		c, e := x509.ParseCertificate(p.Bytes)
		if e != nil || at.Before(c.NotBefore) || !at.Before(c.NotAfter) {
			return nil, fail
		}
		if len(list) > 0 && list[len(list)-1].CheckSignatureFrom(c) != nil {
			return nil, fail
		}
		list = append(list, c)
		rest = strings.TrimSpace(string(tail))
	}
	if len(list) == 0 || list[0].VerifyHostname(m.ServerName) != nil || list[0].IsCA {
		return nil, fail
	}
	roots := x509.NewCertPool()
	roots.AddCert(list[len(list)-1])
	intermediates := x509.NewCertPool()
	for i := 1; i < len(list)-1; i++ {
		intermediates.AddCert(list[i])
	}
	if _, e := list[0].Verify(x509.VerifyOptions{DNSName: m.ServerName, Roots: roots, Intermediates: intermediates, CurrentTime: at}); e != nil {
		return nil, fail
	}
	if server {
		raw := strings.TrimSpace(m.PrivateKey)
		block, more := pem.Decode([]byte(raw))
		if block == nil || len(more) != 0 || !strings.HasPrefix(raw, "-----BEGIN ") || strings.Count(raw, "-----BEGIN ") != 1 || !strings.HasSuffix(block.Type, "PRIVATE KEY") {
			return nil, fail
		}
		if _, e := tls.X509KeyPair([]byte(m.Certificate), []byte(m.PrivateKey)); e != nil {
			return nil, fail
		}
	} else if m.PrivateKey != "" {
		return nil, fail
	}
	return list[0], nil
}
