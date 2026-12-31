package nodechannel

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

const (
	FirstWindow  = 10 * time.Minute
	ResumeWindow = 45 * time.Minute
	LeasePrefix  = "lease."
	MaxLease     = 24 << 10
)

// Binding is checked against the administrator's saved decision, before any
// payload installation. Scope also commits to the package source, revision
// and allowed architectures, including an explicit fallback, if any.
type Binding struct {
	ExpectedKey string `json:"expected_key,omitempty"`
	ID          string `json:"id"`
	Controller  string `json:"controller"`
	Fingerprint string `json:"fingerprint"`
	Version     string `json:"version"`
	Digest      string `json:"digest"`
	Deploy      string `json:"deploy"`
	Mode        string `json:"mode"`
	Grants      string `json:"grants"`
	Drivers     bool   `json:"drivers"`
	Recovery    bool   `json:"recovery"`
}

type Claim struct {
	Binding
	Scope  string `json:"scope"`
	Arch   string `json:"arch"`
	Ticket string `json:"ticket"`
	CSR    []byte `json:"csr"`
}
type Activation struct {
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	Controller string `json:"controller"`
	Version    string `json:"version"`
	Mode       string `json:"mode"`
	CSR        []byte `json:"csr"`
}

// Lease stays inside the target's bootstrap process and the private local
// status socket. Never place it in the Node database, command or logs.
type Lease struct {
	Binding
	Scope string
	Pair  identity.Pair
	CA    string `json:",omitempty"`
}

func (l Lease) Encode() (string, error) {
	raw, e := json.Marshal(l)
	if e != nil {
		return "", e
	}
	defer clear(raw)
	value := LeasePrefix + base64.RawStdEncoding.EncodeToString(raw)
	if len(value) > MaxLease {
		return "", errors.New("续办凭据过长")
	}
	return value, nil
}
func DecodeLease(text string) (Lease, error) {
	var l Lease
	fail := errors.New("无效的接入续办凭据")
	if len(text) > MaxLease || !strings.HasPrefix(text, LeasePrefix) {
		return l, fail
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(text, LeasePrefix))
	defer clear(raw)
	if err != nil || json.Unmarshal(raw, &l) != nil || !Valid(l.Mode) || len(l.Scope) != 64 {
		return Lease{}, fail
	}
	cert, e := l.Pair.TLS()
	if e != nil || cert.Leaf == nil || cert.Leaf.Subject.CommonName != ClaimPrefix+l.ID || !time.Now().Before(cert.Leaf.NotAfter) {
		return Lease{}, fail
	}
	return l, nil
}

func PublicRoot(cert *x509.Certificate) string {
	if cert == nil || !cert.IsCA {
		return ""
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
}

func RefuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
