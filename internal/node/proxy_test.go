package node

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestPinnedControllerThroughHTTPSProxy(t *testing.T) {
	// Use different identities on both TLS hops. The outer proxy explicitly
	// requests a certificate to check that a Node never authenticates to it.
	ca, err := identity.Authority("test only")
	if err != nil {
		t.Fatal(err)
	}
	controllerPair, err := ca.Server("controller", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	controllerCert, err := controllerPair.TLS()
	if err != nil {
		t.Fatal(err)
	}
	csr, key, err := identity.CSR("ix-1", "")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.Client("ix-1", csr)
	if err != nil {
		t.Fatal(err)
	}
	clientCert, err := (identity.Pair{Cert: cert, Key: key}).TLS()
	if err != nil {
		t.Fatal(err)
	}
	roots, err := ca.Root()
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.VerifiedChains) == 0 || r.TLS.PeerCertificates[0].Subject.CommonName != "ix-1" {
			t.Error("no authenticated node")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	origin.TLS = &tls.Config{Certificates: []tls.Certificate{controllerCert}, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert}
	origin.StartTLS()
	defer origin.Close()
	var tunnels atomic.Int32
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != origin.Listener.Addr().String() {
			t.Error("wrong destination")
			http.Error(w, "", 403)
			return
		}
		if len(r.TLS.PeerCertificates) > 0 {
			t.Error("Node certificate escaped")
		}
		inner, e := net.DialTimeout("tcp", origin.Listener.Addr().String(), 2*time.Second)
		if e != nil {
			t.Error(e)
			return
		}
		defer inner.Close()
		outer, rw, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		defer outer.Close()
		tunnels.Add(1)
		rw.WriteString("HTTP/1.1 200 Connection established\r\n\r\n")
		rw.Flush()
		go func() { io.Copy(inner, rw); inner.Close() }()
		io.Copy(outer, inner)
	}))
	proxy.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	proxy.StartTLS()
	defer proxy.Close()
	proxyRoots := x509.NewCertPool()
	proxyRoots.AddCert(proxy.Certificate())
	roundtrip := func(address, pin string, trusted bool, allowed bool) {
		t.Helper()
		cfg, e := identity.Pin(pin)
		if e != nil {
			t.Fatal(e)
		}
		cfg.Certificates = []tls.Certificate{clientCert}
		tr := &http.Transport{TLSClientConfig: cfg}
		defer tr.CloseIdleConnections()
		trust := x509.NewCertPool()
		if trusted {
			trust = proxyRoots
		}
		if e := proxyTransport(tr, origin.URL, address, trust); e != nil {
			t.Fatal(e)
		}
		c := http.Client{Transport: tr, Timeout: 5 * time.Second}
		res, e := c.Get(origin.URL)
		if e == nil {
			res.Body.Close()
		}
		if allowed != (e == nil) || e == nil && res.StatusCode != 204 {
			t.Fatalf("access=%v, err=%v", allowed, e)
		}
	}
	pin := identity.Fingerprint(origin.Certificate())
	roundtrip(proxy.URL, pin, true, true)
	roundtrip(proxy.URL, pin, false, false)
	roundtrip(proxy.URL, identity.Fingerprint(proxy.Certificate()), true, false)
	roundtrip("direct", pin, false, true)
	if tunnels.Load() != 2 {
		t.Fatal("proxy must reject untrusted connections", tunnels.Load())
	}
	for _, bad := range []string{"socks5h://127.0.0.1:65536", "https://example.org:0", "http://bad"} {
		if e := proxyTransport(&http.Transport{}, origin.URL, bad, nil); e == nil {
			t.Fatal("invalid proxy accepted")
		}
	}
}
