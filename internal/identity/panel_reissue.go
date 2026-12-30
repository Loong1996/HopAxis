package identity

import (
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"slices"
	"time"
)

// ReissuePanel adds an approved SAN to the built-in leaf while keeping
// every old SAN, the server key and the management authority unchanged.
func (ca Pair) ReissuePanel(server Pair, host string, now time.Time) (Pair, error) {
	root, err := ca.TLS()
	if err != nil {
		return Pair{}, err
	}
	current, err := server.TLS()
	if err != nil {
		return Pair{}, err
	}
	if _, err = renewLeaf(current, root, now); err != nil {
		return Pair{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return Pair{}, err
	}
	start := now.Add(-5 * time.Minute)
	old := current.Leaf
	leaf := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: old.Subject.CommonName},
		NotBefore: start, NotAfter: panelExpiry(start, root.Leaf.NotAfter),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, DNSNames: slices.Clone(old.DNSNames), IPAddresses: slices.Clone(old.IPAddresses),
	}
	if old.VerifyHostname(host) != nil {
		if ip := net.ParseIP(host); ip != nil {
			leaf.IPAddresses = append(leaf.IPAddresses, ip)
		} else {
			leaf.DNSNames = append(leaf.DNSNames, host)
		}
	}
	if len(leaf.DNSNames)+len(leaf.IPAddresses) > 128 {
		return Pair{}, errors.New("管理地址数量达到限制")
	}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, root.Leaf, old.PublicKey, root.PrivateKey)
	if err != nil {
		return Pair{}, err
	}
	server.Cert = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
	return server, nil
}
