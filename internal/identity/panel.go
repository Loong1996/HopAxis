package identity

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"sync"
	"time"
)

const panelLifetime = 365 * 24 * time.Hour
const panelRenewBefore = 30 * 24 * time.Hour

func panelExpiry(start, rootEnd time.Time) time.Time {
	end := start.Add(panelLifetime)
	if rootEnd.Before(end) {
		return rootEnd
	}
	return end
}

// PanelServer issues a management-only HTTPS server leaf. Shortening this
// lifetime must not change the lifetime of Node or transit certificates.
func (ca Pair) PanelServer(name string, hosts ...string) (Pair, error) {
	return issue(name, &ca, nil, panelServer, hosts...)
}

func renewLeaf(c tls.Certificate, root tls.Certificate, now time.Time) (tls.Certificate, error) {
	old := c.Leaf
	if old == nil || root.Leaf == nil || old.IsCA || old.CheckSignatureFrom(root.Leaf) != nil ||
		len(old.ExtKeyUsage) != 1 || old.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		return tls.Certificate{}, errors.New("控制器证书和本机管理 CA 不匹配")
	}
	if !now.Before(root.Leaf.NotAfter) || now.Before(root.Leaf.NotBefore) {
		return tls.Certificate{}, errors.New("控制器管理 CA 不在有效期内，请检查本机时钟和证书")
	}
	if old.NotAfter.Sub(old.NotBefore) <= panelLifetime &&
		(old.NotAfter.After(now.Add(panelRenewBefore)) || old.NotAfter.Equal(root.Leaf.NotAfter)) {
		return c, nil
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	start := now.Add(-5 * time.Minute)
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: old.Subject.CommonName},
		NotBefore: start, NotAfter: panelExpiry(start, root.Leaf.NotAfter),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, DNSNames: old.DNSNames, IPAddresses: old.IPAddresses,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, root.Leaf, old.PublicKey, root.PrivateKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, Leaf: leaf, PrivateKey: c.PrivateKey}, nil
}

// RenewPanel keeps the controller key and all SANs across migration and renewal.
func (ca Pair) RenewPanel(server Pair, now time.Time) (Pair, error) {
	root, err := ca.TLS()
	if err != nil {
		return Pair{}, err
	}
	current, err := server.TLS()
	if err != nil {
		return Pair{}, err
	}
	next, err := renewLeaf(current, root, now)
	if err != nil {
		return Pair{}, err
	}
	if next.Leaf != current.Leaf {
		server.Cert = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: next.Certificate[0]}))
	}
	return server, nil
}

// RefreshPanelTLS refreshes the server leaf on demand, including connections
// to literal IPs without SNI. Never write to the database inside a handshake.
// Startup separately persists an updated leaf if the stored one needs renewal.
func RefreshPanelTLS(cfg *tls.Config, ca Pair, now func() time.Time) {
	// With no static fallback, crypto/tls calls GetCertificate for IPs too.
	// Leave ALPN, client auth and session tickets on net/http's live config.
	current := &cfg.Certificates[0]
	cfg.Certificates = nil
	var mu sync.Mutex
	var root tls.Certificate
	cfg.GetCertificate = func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		t := now()
		if current.Leaf.NotAfter.After(t.Add(panelRenewBefore)) {
			return current, nil
		}
		if root.Leaf == nil {
			issuer, err := ca.TLS()
			if err != nil {
				return nil, err
			}
			root = issuer
		}
		if current.Leaf.NotAfter.Equal(root.Leaf.NotAfter) && t.Before(root.Leaf.NotAfter) {
			return current, nil
		}
		next, err := renewLeaf(*current, root, t)
		if err != nil {
			return nil, err
		}
		// A concurrent handshake can still be reading the previous certificate.
		current = &next
		return current, nil
	}
}
