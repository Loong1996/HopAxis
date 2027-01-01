package control

import (
	"context"
	"crypto/tls"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestDedicatedManagementReuse(t *testing.T) {
	s, _ := fixture(t)
	enrollment, err := s.registration("a", false)
	if err != nil {
		t.Fatal(err)
	}
	csr, key, err := identity.CSR("a", "")
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := s.enroll(spec.Enrollment{ID: "a", Token: enrollment["token"].(string), CSR: csr})
	if err != nil {
		t.Fatal(err)
	}
	cert, err := (identity.Pair{Key: key, Cert: leaf}).TLS()
	if err != nil {
		t.Fatal(err)
	}
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	next := s.Handler()
	go func() {
		for {
			raw, e := server.Accept()
			if e != nil {
				return
			}
			ctx, slot := s.channels.enter(time.Now())
			if slot == nil {
				raw.Close()
				return
			}
			go s.serveSecure(context.WithValue(ctx, secureModeKey{}, "tcp"), slot, raw, next)
		}
	}()
	var dials atomic.Int32
	tr := &http.Transport{TLSClientConfig: &tls.Config{Certificates: []tls.Certificate{cert}}, DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		dials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, n, a)
	}}
	defer tr.CloseIdleConnections()
	if err = nodechannel.ConfigureSecure(tr, "https://lab.invalid", "tcp://"+server.Addr().String(), s.Fingerprint(), "a", "", nil); err != nil {
		t.Fatal(err)
	}
	cl := http.Client{Transport: tr, Timeout: 5 * time.Second}
	get := func(code int) {
		t.Helper()
		resp, err := cl.Get("https://lab.invalid/healthz")
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != code {
			t.Fatal(resp.StatusCode, err)
		}
	}
	for i := 0; i < 10; i++ {
		get(200)
	}
	if dials.Load() != 1 {
		t.Fatalf("10 sequential management requests required %d connections", dials.Load())
	}
	if _, err := s.registration("a", true); err != nil {
		t.Fatal(err)
	}
	get(403)
}
