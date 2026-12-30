package observe

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestHealthPublicEvidence(t *testing.T) {
	key := http.Header{"X-Country-Code": {"HK"}, "Content-Type": {"application/json"}}
	rows := []struct {
		code       int
		body, want string
	}{
		{200, "<html>Service homepage</html>", "public_reachable"},
		{200, `{"availableInRegion":true,"countryCode":"HK"}`, "public_available"},
		{200, `{"availableInRegion":false}`, "public_region"},
		{200, "This service is not available in your country.", "public_region"},
		{200, "Sign in to continue", "public_login"},
		{401, "", "public_login"}, {451, "", "public_region"}, {503, "", "public_unknown"},
		{403, "Verify you are human", "public_login"}, {200, "Watch, subscribe, play", "public_reachable"},
	}
	for _, row := range rows {
		v := publicVerdict(row.code, key, []byte(row.body))
		if v.Code != row.want || v.Region != "HK" {
			t.Fatal(row, v)
		}
	}
	if r := publicVerdict(302, http.Header{"Location": {"https://untrusted.invalid/login?private=1"}, "X-Country-Code": {"untrusted"}}, nil); r.Code != "public_login" || r.Region != "" {
		t.Fatal(r)
	}
}

// All 24 cases use one TLS loopback endpoint and an in-process DNS fixture.
// No host resolver or external service is used for this test.
func TestHealthPublicTLSSealed(t *testing.T) {
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true}
	for _, id := range spec.HealthPublicIDs() {
		cert.DNSNames = append(cert.DNSNames, publicHosts[id])
	}
	der, e := x509.CreateCertificate(rand.Reader, cert, cert, pub, priv)
	if e != nil {
		t.Fatal(e)
	}
	leaf, e := x509.ParseCertificate(der)
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	var calls atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/" || r.Method != "GET" || r.TLS.ServerName != r.Host || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("lost request boundary")
		}
		http.Redirect(w, r, "https://untrusted.invalid/signin", 302)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}}}
	srv.StartTLS()
	defer srv.Close()
	for _, id := range spec.HealthPublicIDs() {
		for _, family := range []int{4, 6} {
			test := spec.HealthTask{Family: family, Endpoint: spec.HealthEndpoint{Kind: "public", Target: id}}
			ip := netip.MustParseAddr("45.244.171.4")
			resolver, network := "ip4", "tcp4"
			if family == 6 {
				ip = netip.MustParseAddr("2a19:ab:12:e::4")
				resolver, network = "ip6", "tcp6"
			}
			lookup := func(_ context.Context, n, h string) ([]netip.Addr, error) {
				if n != resolver || h != publicHosts[id]+"." {
					t.Fatal("unapproved DNS request")
				}
				return []netip.Addr{ip}, nil
			}
			dial := func(ctx context.Context, n, addr string) (net.Conn, error) {
				if n != network || addr != net.JoinHostPort(ip.String(), "443") {
					t.Error("unapproved destination")
				}
				return (&net.Dialer{}).DialContext(ctx, "tcp4", srv.Listener.Addr().String())
			}
			result := publicHealthRequest(t.Context(), test, lookup, dial, roots)
			if result.Code != "public_login" || result.HTTP != 302 {
				t.Fatal(id, family, result)
			}
			none := func(_ context.Context, n, h string) ([]netip.Addr, error) { return nil, nil }
			if publicHealthRequest(t.Context(), test, none, dial, roots).Code != "family" {
				t.Fatal("unsupported family not detected")
			}
			mixed := func(_ context.Context, n, h string) ([]netip.Addr, error) {
				return []netip.Addr{ip, netip.MustParseAddr("127.0.0.1")}, nil
			}
			if publicHealthRequest(t.Context(), test, mixed, dial, roots).Code != "authorization" {
				t.Fatal("mixed addresses accepted")
			}
		}
	}
	if calls.Load() != 24 {
		t.Fatal("followed redirect", calls.Load())
	}
}
