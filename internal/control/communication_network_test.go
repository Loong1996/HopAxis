package control

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestCommunicationRenewalAndWriteDeadline(t *testing.T) {
	s, _ := fixture(t)
	enrollment, e := s.registration("a", false)
	if e != nil {
		t.Fatal(e)
	}
	csr, key, e := identity.CSR("a", "")
	if e != nil {
		t.Fatal(e)
	}
	cert, e := s.enroll(spec.Enrollment{ID: "a", Token: enrollment["token"].(string), CSR: csr})
	if e != nil {
		t.Fatal(e)
	}
	clientCert, e := (identity.Pair{Key: key, Cert: cert}).TLS()
	if e != nil {
		t.Fatal(e)
	}
	peer := clientCert.Leaf
	if _, e = s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.CommunicationFeature}}}); e != nil {
		t.Fatal(e)
	}
	mux := httptest.NewUnstartedServer(s.Handler())
	mux.TLS = testTLSConfig(t, s)
	mux.Config.WriteTimeout = 500 * time.Millisecond
	mux.StartTLS()
	defer mux.Close()
	cfg, e := identity.Pin(s.Fingerprint())
	if e != nil {
		t.Fatal(e)
	}
	cfg.Certificates = []tls.Certificate{clientCert}
	tr := &http.Transport{TLSClientConfig: cfg}
	defer tr.CloseIdleConnections()
	c := http.Client{Transport: tr, Timeout: 6 * time.Second}
	response, e := c.Get(mux.URL + "/api/v2/node/events")
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	if response.Header.Get("X-Accel-Buffering") != "no" || !strings.Contains(response.Header.Get("Cache-Control"), "no-transform") {
		t.Fatal("proxy buffering not disabled")
	}
	rd := bufio.NewReader(response.Body)
	frame := func() string {
		var lines string
		for {
			line, e := rd.ReadString('\n')
			if e != nil {
				t.Fatal(e)
			}
			if line == "\n" {
				return lines
			}
			lines += line
		}
	}
	if frame() != "id: 0\ndata: ready\n" {
		t.Fatal("missing handshake")
	}
	time.Sleep(700 * time.Millisecond)
	s.wakeNode("a")
	if text := frame(); !strings.HasPrefix(text, "id: 1\ndata: ") || len(text) > 52 {
		t.Fatal("unexpected event size")
	}
	latest, e := s.renew(peer, csr)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = rd.ReadByte(); e != io.EOF {
		t.Fatal("renewed certificate left an old stream", e)
	}
	fresh, e := parse(latest)
	if e != nil {
		t.Fatal(e)
	}
	if s.canStream(peer) == nil || s.canStream(fresh) != nil {
		t.Fatal("leaf rotation did not replace the old grant")
	}
	if _, e = s.registration("a", true); e != nil || s.canStream(fresh) == nil {
		t.Fatal("revocation left stream authority", e)
	}
}

// Buffer the actual SSE handler behind an uncooperative reverse proxy. The
// captured bytes never reach the Node until it abandons the request.
type bufferedStream struct{ http.ResponseWriter }

func (w bufferedStream) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w bufferedStream) Write(p []byte) (int, error) { return len(p), nil }
func (w bufferedStream) Flush()                      {}

func TestCommunicationBufferedProxyAndIdleDisconnect(t *testing.T) {
	if testing.Short() {
		t.Skip("real SSE buffering watchdog")
	}
	s, _ := fixture(t)
	enrollment, e := s.registration("a", false)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	token := filepath.Join(dir, "enroll")
	if e = os.WriteFile(token, []byte(enrollment["token"].(string)), 0600); e != nil {
		t.Fatal(e)
	}
	handler := s.Handler()
	var streams, requests atomic.Int64
	test := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/node/events" {
			switch streams.Add(1) {
			case 1:
				handler.ServeHTTP(bufferedStream{w}, r)
				return
			case 2:
				ctx, cancel := context.WithTimeout(r.Context(), time.Second)
				defer cancel()
				handler.ServeHTTP(w, r.WithContext(ctx))
				return
			}
		}
		if r.URL.Path == "/api/v2/node/pulse" {
			requests.Add(1)
			time.Sleep(65 * time.Millisecond)
		}
		handler.ServeHTTP(w, r)
	}))
	test.TLS = testTLSConfig(t, s)
	test.EnableHTTP2 = true
	test.StartTLS()
	defer test.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- node.Run(ctx, node.Options{ID: "a", Controller: test.URL, Fingerprint: s.Fingerprint(), TokenFile: token, Version: "dev", Driver: driver.Options{DataDir: dir}})
	}()
	defer func() {
		cancel()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(4 * time.Second):
			t.Error("Node didn't exit")
		}
	}()
	at := time.Now()
	buffered, disconnected, restored := false, false, false
	for time.Since(at) < 28*time.Second {
		s.mu.Lock()
		b := s.traffic.nodes["a"]
		if b != nil && b.traffic != nil {
			sample := b.traffic
			if sample.Stream == "poll" && sample.Reason == "timeout" {
				buffered = true
			}
			if buffered && sample.Stream == "poll" && streams.Load() > 1 {
				disconnected = true
			}
			if disconnected && streams.Load() >= 3 && sample.Stream == "sse" && sample.Month.Reconnects >= 2 {
				restored = true
			}
		}
		s.mu.Unlock()
		if restored {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	t.Logf("buffered=%v idle_closed=%v restored=%v elapsed=%v attempts=%d pulses=%d", buffered, disconnected, restored, time.Since(at), streams.Load(), requests.Load())
	if !buffered || !disconnected || !restored || requests.Load() < 4 || requests.Load() > 24 {
		t.Fatal("fallback/reconnect failed or spun")
	}
	st, e := status(s.db, "a")
	if e != nil || !st.Online || st.Diverged {
		t.Fatal("online state lost", e)
	}
}
