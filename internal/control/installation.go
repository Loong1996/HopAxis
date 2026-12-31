package control

import (
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/bootstrap"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Install traces are public, short-lived correlation identifiers. A progress
// hint cannot mint credentials, claim an ID, confirm a deployment, set an
// online flag or mutate a catalog. Only the authenticated Node API can do that.
type installationTrace struct {
	Reason  string    `json:"reason,omitempty"`
	Stage   string    `json:"stage,omitempty"`
	Updated time.Time `json:"updated,omitzero"`
	expires time.Time
}
type installationProgress struct {
	sync.Mutex
	traces map[string]installationTrace
}

func (p *installationProgress) create(now time.Time) string {
	p.Lock()
	defer p.Unlock()
	if p.traces == nil {
		p.traces = map[string]installationTrace{}
	}
	for k, t := range p.traces {
		if !now.Before(t.expires) {
			delete(p.traces, k)
		}
	}
	if len(p.traces) >= 1024 {
		return ""
	}
	key := identity.Hash(identity.Random())[:32]
	p.traces[key] = installationTrace{expires: now.Add(45 * time.Minute)}
	return key
}
func (p *installationProgress) lookup(id, phase string, now time.Time) installationTrace {
	p.Lock()
	defer p.Unlock()
	t, ok := p.traces[id]
	if !ok || !now.Before(t.expires) {
		return installationTrace{}
	}
	if phase != "" && phase != t.Stage {
		switch phase {
		case "download", "verify", "install", "start", "enroll", "failed":
			t.Stage, t.Reason, t.Updated = phase, "", now
		case "outer-tls", "ws-403", "ws-404", "ws-502", "ws-upgrade", "inner-pin",
			"inner-validity", "claim-expired", "claim-denied", "claim-conflict", "version",
			"node-cert", "heartbeat", "drivers", "service", "check-files", "connection", "identity":
			t.Stage, t.Reason, t.Updated = "failed", phase, now
		default:
			return t
		}
		p.traces[id] = t
	}
	return t
}

// A console already reached through a trusted administrator session can
// carry the public, built-in CA to a new machine. Never return a key, use
// this for third-party sites or bypass host name / validity checks.
func (s *Server) installationCA(host string) map[string]string {
	if s.options.CertFile != "" || s.options.KeyFile != "" || s.tls == nil || len(s.tls.Certificates) == 0 {
		return nil
	}
	address := s.options.Advertise
	if address == "" {
		address = "https://" + host
	}
	u, e := url.Parse(address)
	if e != nil || u.User != nil || u.Host == "" || u.Scheme != "https" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil
	}
	public, _ := pem.Decode([]byte(s.auth.Root.Cert))
	if public == nil || public.Type != "CERTIFICATE" {
		return nil
	}
	ca, e := x509.ParseCertificate(public.Bytes)
	if e != nil || !ca.IsCA {
		return nil
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	leaf := s.tls.Certificates[0].Leaf
	if leaf == nil {
		return nil
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: u.Hostname()}); err != nil {
		return nil
	}
	return map[string]string{"origin": address, "pem": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}))}
}
func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.installAddressRoutes(mux)
		s.adminRoute(mux, "GET /installation-config", func(r *http.Request) (any, error) {
			now := time.Now().UTC()
			choices := []installationRelay{}
			if id := r.URL.Query().Get("node"); id != "" {
				s.mu.Lock()
				var err error
				choices, err = s.installationRelays(id)
				s.mu.Unlock()
				if err != nil {
					return nil, err
				}
				if r.URL.Query().Get("relays") == "1" {
					return map[string]any{"relays": choices}, nil
				}
			}
			address, err := s.installAddressView()
			if err != nil {
				return nil, err
			}
			trace := ""
			if len(choices) == 0 {
				trace = s.installations.create(now)
			}
			return map[string]any{"one_paste": map[string]string{"path": bootstrap.LoaderPath, "sha256": bootstrap.LoaderHash, "minimum": pasteMin}, "program": bootstrap.Program, "issued": now.Unix(), "trace": trace, "relays": choices, "download_ca": s.installationCA(r.Host), "join_address": address}, nil
		})
		s.adminRoute(mux, "GET /installation-stage/{trace}", func(r *http.Request) (any, error) {
			return s.installations.lookup(r.PathValue("trace"), "", time.Now().UTC()), nil
		})
		mux.HandleFunc("POST /api/v2/installation-stage", func(w http.ResponseWriter, r *http.Request) {
			// No resource creation on public requests and no way to enumerate
			// active traces. Ignore unsupported phases, including "online".
			if r.ContentLength >= 34 && r.ContentLength <= 48 {
				if b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 48)); e == nil {
					key, stage, ok := strings.Cut(strings.TrimSpace(string(b)), " ")
					if ok && len(key) == 32 {
						s.installations.lookup(key, stage, time.Now().UTC())
					}
				}
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}})
}
