//go:build !hopaxis_lite && (linux || darwin)

package openwrt

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Real Node, pinned TLS on loopback, ephemeral issuing authority, private
// database and local status socket. No system accounts or installed services.
func TestEnrollmentAndHeartbeat(t *testing.T) {
	d := fixture(t)
	t.Chdir(d.base)
	d.base = "."
	ca, err := identity.Authority("OpenWrt test")
	must(t, err)
	pool, err := ca.Root()
	must(t, err)
	var registrations, heartbeats atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || strings.Contains(r.RequestURI, synthetic) {
			t.Error("unexpected URL")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/api/v2/node/enroll":
			var req spec.Enrollment
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.ID != "router" || req.Token != synthetic {
				w.WriteHeader(403)
				return
			}
			cert, e := ca.Client(req.ID, req.CSR)
			if e != nil {
				t.Error(e)
				w.WriteHeader(400)
				return
			}
			registrations.Add(1)
			json.NewEncoder(w).Encode(map[string]string{"cert": cert})
		case "/api/v2/node/exchange":
			if len(r.TLS.VerifiedChains) == 0 || r.TLS.PeerCertificates[0].Subject.CommonName != "router" {
				w.WriteHeader(403)
				return
			}
			heartbeats.Add(1)
			io.Copy(io.Discard, r.Body)
			io.WriteString(w, "{}")
		default:
			w.WriteHeader(404)
		}
	}))
	srv.TLS = &tls.Config{ClientCAs: pool, ClientAuth: tls.VerifyClientCertIfGiven}
	srv.StartTLS()
	defer srv.Close()
	pin := identity.Fingerprint(srv.Certificate())
	d.node.Start = func(ctx context.Context, args []string) error {
		if len(args) != 10 || strings.Contains(strings.Join(args, " "), synthetic) {
			return fmt.Errorf("unexpected node arguments")
		}
		o := node.Options{Controller: args[3], ID: args[5], Fingerprint: args[7], TokenFile: args[9], LocalStatus: true, Version: "v2.4.0"}
		o.Driver.DataDir = args[1]
		return node.Run(ctx, o)
	}
	d.node.Heartbeat = func(dir, id, fingerprint string) string {
		phase, _ := node.CheckLocal(dir, node.LocalCheck{ID: id, Fingerprint: fingerprint})
		return phase
	}
	d.call(t, true, synthetic+"\n", "enroll")
	for pass := range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		done := make(chan error, 1)
		go func() {
			done <- d.execute(ctx, []string{"run", srv.URL, "router", pin}, bytes.NewReader(nil), io.Discard)
		}()
		var phase string
		for ctx.Err() == nil {
			phase = d.phase("router", pin)
			if phase == "online" {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		status := d.call(t, true, "", "status", "true", "false", "router", pin)
		mismatch := d.phase("other", pin)
		cancel()
		must(t, <-done)
		if phase != "online" || !strings.Contains(status, "\"phase\":\"online\"") || mismatch != "incompatible" ||
			registrations.Load() != 1 || heartbeats.Load() < int32(pass+1) {
			t.Fatalf("phase %s mismatch %s registered %d heartbeats %d", phase, mismatch, registrations.Load(), heartbeats.Load())
		}
		if pass == 0 {
			must(t, os.Remove(filepath.Join(d.base, tokenName)))
			d.call(t, false, synthetic, "enroll")
			d.call(t, true, "", "check")
		}
	}
}
