package observe

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/net/dns/dnsmessage"
)

func TestHealthReferenceDNSComparison(t *testing.T) {
	ip := netip.MustParseAddr("45.244.171.3")
	alt := netip.MustParseAddr("45.244.171.5")
	resolver := "45.244.171.4"
	task := spec.HealthTask{Scope: "public", Family: 4, CompareDNS: true, Endpoint: spec.HealthEndpoint{Kind: "public", Target: "youtube"}}
	for _, tc := range []struct {
		other []netip.Addr
		want  string
	}{
		{nil, "unknown"}, {[]netip.Addr{ip, ip}, "same"}, {[]netip.Addr{alt, ip}, "partial"}, {[]netip.Addr{alt}, "different"}, {[]netip.Addr{ip, netip.MustParseAddr("127.0.0.1")}, "unsafe"}, {[]netip.Addr{netip.MustParseAddr("::ffff:45.244.171.4")}, "unsafe"},
	} {
		if got := publicDNSDiff(task, []netip.Addr{ip}, tc.other); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP(resolver)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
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
	calls := 0
	dial := func(ctx context.Context, n, addr string) (net.Conn, error) {
		calls++
		if addr != "45.244.171.4:853" || n != "tcp" {
			t.Fatal("unapproved reference destination")
		}
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			conn := tls.Server(b, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}}})
			var size [2]byte
			if _, err := io.ReadFull(conn, size[:]); err != nil {
				return
			}
			raw := make([]byte, binary.BigEndian.Uint16(size[:]))
			if _, err := io.ReadFull(conn, raw); err != nil {
				return
			}
			var query dnsmessage.Message
			if query.Unpack(raw) != nil || len(query.Questions) != 1 {
				return
			}
			q := query.Questions[0]
			if q.Type != dnsmessage.TypeA || q.Name.String() != "www.youtube.com." {
				return
			}
			query.Response = true
			query.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, Type: q.Type}, Body: &dnsmessage.AResource{A: alt.As4()}}}
			body, err := query.Pack()
			if err != nil {
				return
			}
			conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(body))), body...))
		}()
		return a, nil
	}
	compare := func(addr string, pool *x509.CertPool) string {
		return comparePublicDNS(t.Context(), task, addr, []netip.Addr{ip}, dial, pool)
	}
	if got := compare(resolver, roots); got != "different" {
		t.Fatal(got)
	}
	if got := compare(resolver, x509.NewCertPool()); got != "unknown" {
		t.Fatal("untrusted resolver")
	}
	task.Protected = []string{resolver}
	if compare(resolver, roots) != "unknown" || compare("10.0.0.1", roots) != "unknown" || calls != 2 {
		t.Fatal("prohibited address was dialed")
	}
}

func TestHealthManagedSitePolicy(t *testing.T) {
	site := spec.HealthSite{Service: "web", Prefix: "https://status.example.test/health/", Address: "45.244.171.3"}
	policy := spec.HealthPermission{Version: 1, Managed: []spec.HealthSite{site}}
	ep := spec.HealthEndpoint{Kind: "https", Target: site.Prefix + "ready", Address: site.Address}
	l := spec.Listener{ID: "entry", ServiceID: "web", Role: "entry", NodeID: "a", Target: "status.example.test:443", Protocol: "tcp"}
	if policy.Validate() != nil || !policy.PermitsService("web", ep) || policy.PermitsService("", ep) || !l.ManagedSite("a", "web", ep) {
		t.Fatal("invalid delegation")
	}
	for _, target := range []string{site.Prefix + "../other", site.Prefix + "%2e%2e/x", site.Prefix + "?token=secret", site.Prefix + "a#b", site.Prefix + ";private", "https://status.example.test/healthz", "https://user@status.example.test/health/x", "https://127.0.0.1/health/", "http://status.example.test/health/", "https://status.example.test:444/health/"} {
		x := ep
		x.Target = target
		if policy.PermitsService("web", x) {
			t.Fatal("unapproved path", target)
		}
	}
	for _, addr := range []string{"127.0.0.1", "::1", "169.254.169.254", "10.0.0.1", "::ffff:127.0.0.1", "45.244.171.4"} {
		x := ep
		x.Address = addr
		if policy.PermitsService("web", x) {
			t.Fatal("pin changed")
		}
	}
	l.TargetFamily = "ipv6"
	if l.ManagedSite("a", "web", ep) {
		t.Fatal("address family ignored")
	}
	l.TargetFamily = "ipv4"
	l.WireGuard = "private"
	if l.ManagedSite("a", "web", ep) {
		t.Fatal("WireGuard bypass")
	}
	m := spec.HealthManifest{State: "ready", Policy: policy}
	task := spec.HealthTask{ID: "test", Scope: "service", Policy: m.Fingerprint(), Managed: "web", TimeoutMS: 1000, Expires: time.Now().Unix() + 5, Expected: 200, Endpoint: ep}
	if v := RunHealth(t.Context(), task, m, "a", spec.Assignment{}, nil, nil); v.Code != "authorization" {
		t.Fatal("missing applied assignment")
	}
}

func TestHealthManagedTLSLoopback(t *testing.T) {
	var calls atomic.Int32
	site := spec.HealthSite{Prefix: "https://example.com/health/", Address: "45.244.171.3", Service: "web"}
	local := spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Managed: []spec.HealthSite{site}}}
	listener := spec.Listener{ID: "listener", NodeID: "a", Role: "entry", ServiceID: "web", Protocol: "tcp", Target: "example.com:443"}
	job := healthRun{node: "a", local: local, assignment: spec.Assignment{Operation: "operation", Generation: 1, Listeners: []spec.Listener{listener}}, task: spec.HealthTask{
		ID: "job", Scope: "service", Policy: local.Fingerprint(), Managed: "web", Expected: 204, TimeoutMS: 1000, Endpoint: spec.HealthEndpoint{Kind: "https", Address: site.Address, Target: site.Prefix + "ready"},
	}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "HEAD" || r.Host != "example.com" || r.TLS.ServerName != "example.com" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected request")
		}
		if r.URL.Path == "/health/ready" {
			w.WriteHeader(204)
			return
		}
		http.Redirect(w, r, "https://127.0.0.1/internal", http.StatusFound)
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	dial := func(ctx context.Context, n, addr string) (net.Conn, error) {
		if n != "tcp" || addr != "45.244.171.3:443" {
			t.Error("wrong pinned target")
			return nil, spec.ErrHealthPermit
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	check := func(want string, count int32) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		if v := serviceHealthRequest(ctx, job, dial, roots); v.Code != want || calls.Load() != count {
			t.Fatal(v, calls.Load())
		}
	}
	check("reachable", 1)
	job.task.Endpoint.Target = site.Prefix + "redirect"
	check("status", 2)
	job.task.Protected = []string{site.Address}
	check("authorization", 2)
	job.task.Protected = nil
	job.assignment.Listeners[0].Target = "changed.example.test:443"
	check("authorization", 2)
}
