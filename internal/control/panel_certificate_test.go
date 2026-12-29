package control

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Older releases issued a five-year control-plane leaf with the transit
// certificate helper. Exercise an existing node before and after migration.
func TestPanelCertificateUpgrade(t *testing.T) {
	t.Setenv("GODEBUG", "x509keypairleaf=0")
	o := Options{DataDir: t.TempDir(), Password: "temporary-controller-test", Advertise: "https://panel.example.org:9810"}
	var s *Server
	open := func() {
		t.Helper()
		if s != nil {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		s, err = Open(o)
		if err != nil {
			t.Fatal(err)
		}
		o.Password = ""
	}
	t.Cleanup(func() {
		if s != nil {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	open()
	submit(t, s, spec.Catalog{Nodes: []spec.Node{{ID: "edge", Address: "127.0.0.1"}}}, 0)
	reg, err := s.registration("edge", false)
	if err != nil {
		t.Fatal(err)
	}
	csr, priv, err := identity.CSR("edge", "")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := s.enroll(spec.Enrollment{ID: "edge", Token: reg["token"].(string), CSR: csr})
	if err != nil {
		t.Fatal(err)
	}
	node, err := (identity.Pair{Cert: cert, Key: priv}).TLS()
	if err != nil {
		t.Fatal(err)
	}
	original := s.auth
	original.Server, err = original.Root.Server("HopAxis", "localhost", "127.0.0.1", "::1", "controller", "panel.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if err := persist.Save(s.db, "auth", original); err != nil {
		t.Fatal(err)
	}
	legacy, err := original.Server.TLS()
	if err != nil {
		t.Fatal(err)
	}
	pin := identity.Fingerprint(legacy.Leaf)

	// With an operator-managed TLS pair, neither that pair nor the stored
	// built-in certificate should be migrated.
	ca, err := identity.Authority("private test issuer")
	if err != nil {
		t.Fatal(err)
	}
	configured, err := ca.Server("external", "panel.example.org")
	if err != nil {
		t.Fatal(err)
	}
	o.CertFile = filepath.Join(o.DataDir, "external.crt")
	o.KeyFile = filepath.Join(o.DataDir, "external.key")
	for file, value := range map[string]string{o.CertFile: configured.Cert, o.KeyFile: configured.Key} {
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	open()
	loaded, err := configured.TLS()
	if err != nil {
		t.Fatal(err)
	}
	if s.auth.Server != original.Server || s.TLSConfig().GetCertificate != nil ||
		s.Fingerprint() != identity.Fingerprint(loaded.Leaf) || VerifyHandoffTLS(s.Fingerprint(), o.CertFile, o.KeyFile) != nil {
		t.Fatal("changed operator-supplied identity")
	}

	o.CertFile, o.KeyFile = "", ""
	open()
	if s.auth.Server.Cert == original.Server.Cert || s.auth.Server.Key != original.Server.Key ||
		s.auth.Root != original.Root || s.Fingerprint() != pin {
		t.Fatal("migration changed a pinned key or CA or retained old certificate")
	}
	stored := s.auth.Server
	open()
	if s.auth.Server != stored || s.Fingerprint() != pin {
		t.Fatal("migration did not persist")
	}
	caPEM, err := os.ReadFile(filepath.Join(o.DataDir, "controller-ca.pem"))
	if err != nil || string(caPEM) != original.Root.Cert {
		t.Fatal("local CA changed", err)
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler(), TLSConfig: s.TLSConfig(), ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.ServeTLS(ln, "", "") }()
	defer func() {
		server.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	config, err := identity.Pin(pin)
	if err != nil {
		t.Fatal(err)
	}
	config.Certificates = []tls.Certificate{node}
	tr := &http.Transport{TLSClientConfig: config, ForceAttemptHTTP2: true}
	defer tr.CloseIdleConnections()
	client := webClient{base: "https://" + ln.Addr().String() + "/api/v2", http: &http.Client{Transport: tr, Timeout: 15 * time.Second}}
	_, resp := client.call(t, "POST /node/exchange", `{"status":{"id":"edge"}}`, 200)
	leaf := resp.TLS.PeerCertificates[0]
	if leaf.NotAfter.Sub(leaf.NotBefore) > 365*24*time.Hour || leaf.VerifyHostname("panel.example.org") != nil {
		t.Fatal("invalid migrated certificate")
	}
	client.call(t, "GET /state", "", 401)
}
