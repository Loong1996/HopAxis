// Package identity keeps the private keys for the management and transit planes separate.
package identity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"strings"
	"time"
)

func Random() string                         { return rand.Text() }
func Hash(text string) string                { s := sha256.Sum256([]byte(text)); return hex.EncodeToString(s[:]) }
func Fingerprint(c *x509.Certificate) string { return Hash(string(c.RawSubjectPublicKeyInfo)) }
func Matches(a, b string) bool               { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

type Pair struct {
	Cert string `json:"cert"`
	Key  string `json:"key"`
}

func key() (*ecdsa.PrivateKey, string, error) {
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, "", e
	}
	raw, e := x509.MarshalPKCS8PrivateKey(k)
	return k, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})), e
}

// withLeaf handles both the current X509KeyPair default and processes running
// with the compatibility setting GODEBUG=x509keypairleaf=0.
func withLeaf(c tls.Certificate, err error) (tls.Certificate, error) {
	if err == nil && c.Leaf == nil {
		c.Leaf, err = x509.ParseCertificate(c.Certificate[0])
	}
	return c, err
}

func (p Pair) TLS() (tls.Certificate, error) {
	return withLeaf(tls.X509KeyPair([]byte(p.Cert), []byte(p.Key)))
}

func LoadTLS(certFile, keyFile string) (tls.Certificate, error) {
	return withLeaf(tls.LoadX509KeyPair(certFile, keyFile))
}

func (p Pair) Root() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(p.Cert)) {
		return nil, errors.New("证书无效")
	}
	return pool, nil
}

type certificateUse uint8

const (
	authority certificateUse = iota
	nodeClient
	enrollmentClient
	relayServer
	panelServer
)

func issue(name string, ca *Pair, csrKey any, use certificateUse, hosts ...string) (Pair, error) {
	now := time.Now()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return Pair{}, err
	}
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(2, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true}
	k, priv, err := key()
	if err != nil {
		return Pair{}, err
	}
	pub := k.Public()
	if csrKey != nil {
		pub = csrKey
		priv = ""
	}
	var signer any = k
	parent := template
	if ca == nil {
		template.IsCA = true
		template.KeyUsage |= x509.KeyUsageCertSign
		template.NotAfter = now.AddDate(15, 0, 0)
	} else {
		root, e := ca.TLS()
		if e != nil {
			return Pair{}, e
		}
		parent = root.Leaf
		signer = root.PrivateKey
		if use == nodeClient || use == enrollmentClient {
			if use == enrollmentClient {
				template.NotAfter = now.Add(45 * time.Minute)
			}
			template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		} else {
			template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
			template.NotAfter = now.AddDate(5, 0, 0)
			if use == panelServer {
				template.NotAfter = panelExpiry(template.NotBefore, parent.NotAfter)
			}
			for _, v := range hosts {
				if ip := net.ParseIP(v); ip != nil {
					template.IPAddresses = append(template.IPAddresses, ip)
				} else if v != "" {
					template.DNSNames = append(template.DNSNames, v)
				}
			}
		}
	}
	raw, e := x509.CreateCertificate(rand.Reader, template, parent, pub, signer)
	if e != nil {
		return Pair{}, e
	}
	return Pair{string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})), priv}, nil
}

func Authority(name string) (Pair, error) { return issue(name, nil, nil, authority) }
func (ca Pair) Server(name string, hosts ...string) (Pair, error) {
	return issue(name, &ca, nil, relayServer, hosts...)
}
func CSR(id string, priv string) ([]byte, string, error) {
	var k *ecdsa.PrivateKey
	if priv == "" {
		var err error
		k, priv, err = key()
		if err != nil {
			return nil, "", err
		}
	} else {
		raw, _ := pem.Decode([]byte(priv))
		if raw == nil {
			return nil, "", errors.New("invalid Node key")
		}
		p, err := x509.ParsePKCS8PrivateKey(raw.Bytes)
		if err != nil {
			return nil, "", err
		}
		var ok bool
		k, ok = p.(*ecdsa.PrivateKey)
		if !ok {
			return nil, "", errors.New("expected ECDSA Node key")
		}
	}
	csr, e := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: id}}, k)
	return csr, priv, e
}
func (ca Pair) Client(id string, csr []byte) (string, error) {
	return ca.issueClient(id, csr, nodeClient)
}

// EnrollmentClient creates a short, non-Node TLS identity. The reserved
// prefix is not a legal Node ID. A controller also requires the exact
// certificate and an unrevoked state record for the activation endpoint.
func (ca Pair) EnrollmentClient(id string, csr []byte) (string, error) {
	return ca.issueClient("hopaxis-claim:"+id, csr, enrollmentClient)
}
func (ca Pair) issueClient(id string, csr []byte, use certificateUse) (string, error) {
	req, err := x509.ParseCertificateRequest(csr)
	if err != nil || req.CheckSignature() != nil || req.Subject.CommonName != id {
		return "", errors.New("节点签名请求无效")
	}
	pk, ok := req.PublicKey.(*ecdsa.PublicKey)
	if !ok || pk.Curve != elliptic.P256() {
		return "", errors.New("节点公钥格式错误")
	}
	pair, err := issue(id, &ca, pk, use)
	return pair.Cert, err
}

// Pin verifies the exact controller key obtained via a trusted channel. This
// also works over a private SSH tunnel whose address differs from the SAN.
var (
	ErrControllerPin      = errors.New("控制器公钥指纹不匹配")
	ErrControllerValidity = errors.New("控制器证书不在有效期内")
)

func Pin(fingerprint string) (*tls.Config, error) {
	pin := strings.ToLower(strings.ReplaceAll(fingerprint, ":", ""))
	if raw, err := hex.DecodeString(pin); err != nil || len(raw) != sha256.Size {
		return nil, errors.New("控制器公钥指纹应为 SHA-256 十六进制")
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, // replace DNS verification with mandatory SPKI pinning below
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !Matches(Fingerprint(cs.PeerCertificates[0]), pin) {
				return ErrControllerPin
			}
			leaf := cs.PeerCertificates[0]
			now := time.Now()
			if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
				return ErrControllerValidity
			}
			return nil
		}}, nil
}
