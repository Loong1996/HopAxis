package node

import (
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const channelKey = "management-channel/v1"

// Only the connection policy and an optional public CA survive enrollment.
// The controller key remains pinned in the existing local identity.
type channelSettings struct {
	Mode string
	CA   string
}

func (c channelSettings) roots() (*x509.CertPool, error) {
	if c.Mode != "" && !nodechannel.Valid(c.Mode) {
		return nil, errors.New("管理方式须为 auto、direct 或 wss")
	}
	if c.CA == "" {
		return nil, nil
	}
	b, rest := pem.Decode([]byte(c.CA))
	if b == nil || len(rest) != 0 || b.Type != "CERTIFICATE" || len(c.CA) > 16384 {
		return nil, errors.New("外层 HTTPS 需要单一的受信 CA 证书")
	}
	ca, e := x509.ParseCertificate(b.Bytes)
	if e != nil || !ca.IsCA || !ca.BasicConstraintsValid {
		return nil, errors.New("外层 HTTPS 信任证书不是 CA")
	}
	roots, e := x509.SystemCertPool()
	if e != nil {
		roots = x509.NewCertPool()
	}
	roots.AddCert(ca)
	return roots, nil
}
func (n *Node) loadChannel() error {
	if err := persist.Load(n.db, channelKey, &n.channel); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if n.o.ManagementMode != "" {
		n.channel.Mode = n.o.ManagementMode
	}
	if n.o.ManagementCA != "" {
		st, e := os.Stat(n.o.ManagementCA)
		if e != nil || !st.Mode().IsRegular() || st.Size() > 16384 {
			return errors.New("管理通道 CA 文件不可用")
		}
		raw, e := os.ReadFile(n.o.ManagementCA)
		if e != nil {
			return e
		}
		n.channel.CA = string(raw)
	}
	_, e := n.channel.roots()
	return e
}
func (n *Node) routeTransport(t *http.Transport, origin, proxy string, c channelSettings) error {
	if err := proxyTransport(t, origin, proxy, nil); err != nil {
		return err
	}
	for _, p := range n.managementRelay.client.Paths {
		if p.Endpoint == origin {
			return nil
		} // Existing authorized raw TLS relays.
	}
	roots, e := c.roots()
	if e != nil {
		return e
	}
	return nodechannel.Configure(t, origin, c.Mode, roots)
}
func (n *Node) managementClient(pair identity.Pair, c channelSettings) (*http.Client, error) {
	config, e := identity.Pin(n.auth.Pin)
	if e != nil {
		return nil, e
	}
	if pair.Cert != "" {
		cert, e := pair.TLS()
		if e != nil {
			return nil, e
		}
		config.Certificates = []tls.Certificate{cert}
	}
	tr := &http.Transport{TLSClientConfig: config, IdleConnTimeout: 60 * time.Second, ForceAttemptHTTP2: true, DialContext: n.communication.counter.dial, MaxConnsPerHost: 6, MaxIdleConnsPerHost: 3}
	if e := n.routeTransport(tr, n.managementOrigin(), n.managementProxy(), c); e != nil {
		return nil, e
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}
