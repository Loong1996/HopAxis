package observe

import (
	"context"
	"crypto/x509"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// The transport is exercised against a real loopback TLS server. Only this
// test's dialer redirects the approved example IP to the local listener.
func TestHealthPinnedHTTP(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "HEAD" || r.Host != "example.com" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.TLS.ServerName != "example.com" {
			t.Error("ambient headers or lost host")
		}
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(204)
		case "/redirect":
			http.Redirect(w, r, "https://unreachable.invalid", 302)
		case "/timeout":
			<-r.Context().Done()
		default:
			w.WriteHeader(503)
		}
	}))
	defer srv.Close()
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "45.244.171.3:443" || network != "tcp" {
			t.Fatalf("unexpected dial %q", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	for _, tc := range []struct {
		path, code string
		trusted    bool
		count      int32
	}{
		{"/ok", "reachable", true, 1}, {"/other", "status", true, 2}, {"/redirect", "status", true, 3}, {"/ok", "certificate", false, 3}, {"/timeout", "timeout", true, 4},
	} {
		pool := roots
		if !tc.trusted {
			pool = x509.NewCertPool()
		}
		timeout := 3 * time.Second
		if tc.path == "/timeout" {
			timeout = 150 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		out := healthMeasure(ctx, spec.HealthEndpoint{Kind: "https", Target: "https://example.com" + tc.path, Address: "45.244.171.3"}, 204, dial, pool)
		cancel()
		if out.Code != tc.code || calls.Load() != tc.count {
			t.Fatalf("unexpected %s %+v, calls=%d", tc.path, out, calls.Load())
		}
	}
}
func TestHealthTaskDeniedWithoutLocalApproval(t *testing.T) {
	endpoint := spec.HealthEndpoint{Kind: "ping", Target: "45.244.171.3"}
	manifest := spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Checks: []spec.HealthEndpoint{endpoint}}}
	a := spec.HealthTask{ID: "event", Scope: "service", Policy: manifest.Fingerprint(), Endpoint: endpoint, Protected: []string{endpoint.Target}, TimeoutMS: 300, Expires: time.Now().Unix() + 10}
	denied := func(v spec.HealthTask, m spec.HealthManifest) {
		t.Helper()
		result := RunHealth(t.Context(), v, m, "a", spec.Assignment{}, nil, nil)
		if result.State != "unavailable" || result.Code != "authorization" {
			t.Fatal(result)
		}
	}
	denied(a, manifest)
	denied(a, spec.HealthManifest{})
	a.Protected = nil
	a.Endpoint.Target = "45.244.171.4"
	denied(a, manifest)
	a.Policy = ""
	denied(a, manifest)
}
