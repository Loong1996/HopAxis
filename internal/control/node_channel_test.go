package control

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/coder/websocket"
	"golang.org/x/net/http2"
)

const channelPath = "/api/v2/node/channel"

// The public HTTPS certificate deliberately belongs to a different key.
func testChannel(t *testing.T, s *Server, cert *tls.Certificate) (*httptest.Server, *http2.ClientConn) {
	t.Helper()
	proxy := httptest.NewTLSServer(s.Handler())
	t.Cleanup(proxy.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, proxy.URL+channelPath, &websocket.DialOptions{HTTPClient: proxy.Client(), Subprotocols: []string{"hopaxis.node.v1"}})
	if err != nil {
		t.Fatalf("WebSocket handshake %v: %v", resp, err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	cfg, _ := identity.Pin(s.Fingerprint())
	cfg.NextProtos = []string{"h2"}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	conn := tls.Client(websocket.NetConn(t.Context(), ws, websocket.MessageBinary), cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		t.Fatal(err)
	}
	cc, err := new(http2.Transport).NewClientConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return proxy, cc
}

func through(t *testing.T, cc *http2.ClientConn, method, path string, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "https://inner.test"+path, bytes.NewReader([]byte("{}")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Forwarded-Client-Cert", "fake")
	req.Header.Set("Content-Type", "application/json")
	res, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != want {
		t.Fatalf("%s %s: %d, want %d", method, path, res.StatusCode, want)
	}
}

func TestNodeChannelIsolation(t *testing.T) {
	s, _ := fixture(t)
	_, guest := testChannel(t, s, nil)
	through(t, guest, "POST", "/api/v2/node/exchange", 403)
	m, err := s.registration("a", false)
	if err != nil {
		t.Fatal(err)
	}
	csr, key, err := identity.CSR("a", "")
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := s.enroll(spec.Enrollment{ID: "a", Token: m["token"].(string), CSR: csr})
	if err != nil {
		t.Fatal(err)
	}
	cert, err := (identity.Pair{Key: key, Cert: leaf}).TLS()
	if err != nil {
		t.Fatal(err)
	}
	_, auth := testChannel(t, s, &cert)
	through(t, auth, "GET", "/healthz", 200)
	for _, path := range []string{"/", "/api/v2/login", "/api/v2/state", "/api/v2/apps", "/api/v2/node/enroll", "/api/v2/node/channel", "/api/v2/portal/state", "/assets/ui.js", "/releases/v2.6.3/install.sh", "/api/v2/node/../state"} {
		through(t, auth, "GET", path, 403)
	}
	through(t, auth, "POST", "/api/v2/node/renew", 400)
	if _, err = s.registration("a", true); err != nil {
		t.Fatal(err)
	}
	through(t, auth, "GET", "/healthz", 403)
}

func TestOnePasteRequiresAdmin(t *testing.T) {
	s, _ := fixture(t)
	c := testConsole(t, s)
	c.call(t, "POST /onboarding/a/one-paste", "{}", 401)
}

func TestChannelRefusesBrowserUpgrade(t *testing.T) {
	s, _ := fixture(t)
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); s.Handler().ServeHTTP(w, r) }))
	defer server.Close()
	_, resp, err := websocket.Dial(t.Context(), server.URL+channelPath, &websocket.DialOptions{HTTPClient: server.Client(), HTTPHeader: http.Header{"Origin": []string{"https://example.invalid"}}, Subprotocols: []string{"hopaxis.node.v1"}})
	if err == nil || resp == nil || resp.StatusCode != 403 || calls.Load() != 1 || strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatal(resp, err)
	}
}

func TestNodeChannelAutoLongLived(t *testing.T) {
	s, _ := fixture(t)
	enrollment, e := s.registration("a", false)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	token, roots := filepath.Join(dir, "token"), filepath.Join(dir, "test.pem")
	ca, err := identity.Authority("WSS test")
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := ca.Server("external", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := proxy.TLS()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(roots, []byte(ca.Cert), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(token, []byte(enrollment["token"].(string)), 0600); err != nil {
		t.Fatal(err)
	}
	var count, unexpected atomic.Int32
	handler := s.Handler()
	web := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != nodechannel.Path || r.URL.RawQuery != "" || r.ContentLength != 0 {
			unexpected.Add(1)
			http.Error(w, "wrong route", 403)
			return
		}
		count.Add(1)
		r.Header.Set("X-Forwarded-Client-Cert", "ignored")
		handler.ServeHTTP(w, r)
	}))
	web.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}
	web.StartTLS()
	defer web.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- node.Run(ctx, node.Options{ID: "a", Controller: web.URL, Fingerprint: s.Fingerprint(), Version: "dev",
			TokenFile: token, ManagementMode: "auto", ManagementCA: roots, Driver: driver.Options{DataDir: dir}})
	}()
	defer func() {
		cancel()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(5 * time.Second):
			t.Error("leaked node session")
		}
	}()
	started := time.Now()
	for time.Since(started) < 20*time.Second {
		s.mu.Lock()
		a := s.traffic.nodes["a"]
		ok := a != nil && a.traffic != nil && a.traffic.Stream == "sse" && a.traffic.Month.Wire.In > 0 && a.traffic.Month.Wire.Out > 0
		s.mu.Unlock()
		if ok && time.Since(started) > 11*time.Second {
			if unexpected.Load() != 0 || count.Load() != 2 {
				t.Fatalf("HTTP/2 not reused: channels=%d other=%d", count.Load(), unexpected.Load())
			}
			break
		}
		if time.Since(started) > 19*time.Second {
			t.Fatalf("missing stream, upgrades=%d, other=%d", count.Load(), unexpected.Load())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestNodeChannelBounds(t *testing.T) {
	s, _ := fixture(t)
	server := httptest.NewTLSServer(s.Handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, oversized := range []bool{true, false} {
		ws, _, err := websocket.Dial(ctx, server.URL+channelPath, &websocket.DialOptions{HTTPClient: server.Client(), Subprotocols: []string{nodechannel.Protocol}})
		if err != nil {
			t.Fatal(err)
		}
		if oversized {
			_ = ws.Write(ctx, websocket.MessageBinary, make([]byte, nodechannel.MaxMessage+1))
		}
		if _, _, err = ws.Read(ctx); err == nil || ctx.Err() != nil {
			t.Fatal("bad or idle connection not closed", err)
		}
		ws.CloseNow()
	}
	var pool channelPool
	now := time.Now()
	for i := 0; i < 96; i++ {
		_, slot := pool.enter(now)
		if slot == nil {
			t.Fatal(i)
		}
	}
	if _, slot := pool.enter(now); slot != nil {
		t.Fatal("unauthenticated slot limit missing")
	}
	pool.stop()
	if _, slot := pool.enter(now.Add(time.Minute)); slot != nil {
		t.Fatal("accepted after shutdown")
	}
}

func TestNodeChannelSeparateTrustAndNoRedirect(t *testing.T) {
	s, _ := fixture(t)
	var attempts, leaked atomic.Int32
	h := s.Handler()
	front := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path != channelPath || r.ContentLength != 0 || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" || len(r.TLS.PeerCertificates) != 0 {
			leaked.Add(1)
		}
		h.ServeHTTP(w, r)
	}))
	defer front.Close()
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, front.URL+channelPath, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	roots := front.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	for _, tc := range []struct {
		origin, mode, pin string
		trust             *x509.CertPool
		want              string
		count             int32
	}{
		{front.URL, "auto", s.Fingerprint(), x509.NewCertPool(), "outer-tls", 0},
		{front.URL, "wss", identity.Hash("wrong controller"), roots, "inner-pin", 1},
		{front.URL, "auto", identity.Hash("wrong pin"), roots, "inner-pin", 2},
		{redirect.URL, "wss", s.Fingerprint(), roots, "ws-upgrade", 2},
	} {
		pin, _ := identity.Pin(tc.pin)
		tr := &http.Transport{TLSClientConfig: pin}
		if err := nodechannel.Configure(tr, tc.origin, tc.mode, tc.trust); err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Transport: tr, Timeout: 4 * time.Second, CheckRedirect: nodechannel.RefuseRedirect}
		resp, err := client.Post(tc.origin+"/api/v2/node/claim", "application/json", strings.NewReader("private-body"))
		if resp != nil {
			resp.Body.Close()
		}
		tr.CloseIdleConnections()
		if err == nil || nodechannel.Diagnostic(err) != tc.want || attempts.Load() != tc.count || leaked.Load() != 0 {
			t.Fatalf("want %s, attempts %d, leaked %d: %v", tc.want, attempts.Load(), leaked.Load(), err)
		}
	}
}

func TestNodeChannelReconnectionAndUsage(t *testing.T) {
	s, _ := fixture(t)
	m, err := s.registration("a", false)
	if err != nil {
		t.Fatal(err)
	}
	csr, key, _ := identity.CSR("a", "")
	leaf, err := s.enroll(spec.Enrollment{ID: "a", Token: m["token"].(string), CSR: csr})
	if err != nil {
		t.Fatal(err)
	}
	cert, err := (identity.Pair{Cert: leaf, Key: key}).TLS()
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewTLSServer(s.Handler())
	defer proxy.Close()
	pin, _ := identity.Pin(s.Fingerprint())
	pin.Certificates = []tls.Certificate{cert}
	tr := &http.Transport{TLSClientConfig: pin}
	if err = nodechannel.Configure(tr, proxy.URL, "wss", proxy.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs); err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	defer tr.CloseIdleConnections()
	report := spec.Report{Status: spec.NodeStatus{ID: "a"}, Batch: &spec.Batch{ID: "unique-batch-01", Usage: []spec.Usage{
		{NodeID: "a", Role: "entry", ServiceID: "test", ListenerID: "entry", Day: time.Now().UTC().Format(time.DateOnly), RX: 1024, TX: 2048},
	}}}
	initial := runtime.NumGoroutine()
	for i := range 24 {
		if i == 23 {
			report.Batch.Usage[0].RX++
		}
		raw, _ := json.Marshal(report)
		res, err := c.Post(proxy.URL+"/api/v2/node/exchange", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		var reply spec.Reply
		err = json.NewDecoder(res.Body).Decode(&reply)
		res.Body.Close()
		if i == 23 {
			if res.StatusCode != 409 {
				t.Fatal("a changed batch was accepted", res.StatusCode)
			}
		} else if err != nil || res.StatusCode != 200 || reply.Ack != report.Batch.ID || res.ProtoMajor != 2 {
			t.Fatalf("exchange %d: %v %s ack %q", i, err, res.Status, reply.Ack)
		}
		tr.CloseIdleConnections()
	}
	st, e := status(s.db, "a")
	if e != nil || !st.ViaWSS || guardRollback(s.db, "v2.6.3") == nil || checkMaintenanceVersion(s.db, "a", "v2.6.3", &maintenanceChecks{}) == nil {
		t.Fatal("unsafe channel downgrade", e)
	}
	if guardRollback(s.db, pasteMin) != nil || checkMaintenanceVersion(s.db, "ix", "v2.6.3", &maintenanceChecks{}) != nil {
		t.Fatal("blocked compatible target or unrelated node")
	}
	var rx, tx int
	if err = s.db.QueryRow("SELECT rx,tx FROM usage WHERE node='a' AND service='test'").Scan(&rx, &tx); err != nil || rx != 1024 || tx != 2048 {
		t.Fatalf("replayed bytes: %d/%d %v", rx, tx, err)
	}
	for deadline := time.Now().Add(4 * time.Second); ; {
		s.channels.mu.Lock()
		total, pending := len(s.channels.active), s.channels.pending
		s.channels.mu.Unlock()
		n := runtime.NumGoroutine()
		if total == 0 && pending == 0 && n <= initial+4 {
			t.Logf("24 connections closed, in use %d pending %d goroutines before %d after %d", total, pending, initial, n)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slots %d pending %d, goroutines %d to %d", total, pending, initial, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
