//go:build linux && hopaxis_isolated

package control

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Run only inside scripts/test_linux_isolated.sh. Simulate an interface that
// disappears between the initial inventory and deployment. Neither the Linux
// sampler nor the forwarding path is stubbed.
func TestIsolatedLinuxOffline(t *testing.T) {
	s, err := Open(Options{DataDir: t.TempDir(), Password: "testing-credential-2026", Profile: "full", Version: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	handler := s.Handler()
	const iface = "qa-missing0"
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A negotiated pulse may replace the original inventory before
		// preview. Model the same missing NIC on both initial transports.
		if r.URL.Path == "/api/v2/node/pulse" {
			var body io.Reader = r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				reader, err := gzip.NewReader(body)
				if err != nil {
					t.Error(err)
					http.Error(w, "invalid gzip", 400)
					return
				}
				defer reader.Close()
				body = reader
				r.Header.Del("Content-Encoding")
			}
			var pulse spec.Pulse
			if err := json.NewDecoder(io.LimitReader(body, 16<<20)).Decode(&pulse); err != nil {
				t.Error(err)
				http.Error(w, "invalid pulse", 400)
				return
			}
			if pulse.Applied == 0 && pulse.Base != nil {
				pulse.Base.Status.Interfaces = append(pulse.Base.Status.Interfaces, iface)
			}
			raw, err := json.Marshal(pulse)
			if err != nil {
				t.Error(err)
				http.Error(w, "invalid pulse", 500)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
		}
		if r.URL.Path == "/api/v2/node/exchange" {
			var report spec.Report
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
				t.Error(err)
				http.Error(w, "invalid report", 400)
				return
			}
			if report.Applied == 0 {
				report.Status.Interfaces = append(report.Status.Interfaces, iface)
			}
			raw, err := json.Marshal(report)
			if err != nil {
				t.Error(err)
				http.Error(w, "invalid report", 500)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
		}
		handler.ServeHTTP(w, r)
	}))
	server.TLS = testTLSConfig(t, s)
	server.StartTLS()
	defer server.Close()
	admin := webClient{base: server.URL + "/api/v2", http: server.Client()}.login(t)

	listen := func() net.Listener {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	echo, entry := listen(), listen()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.Copy(c, c)
			}()
		}
	}()
	addr := entry.Addr().String()
	port := entry.Addr().(*net.TCPAddr).Port
	catalog := spec.Catalog{Nodes: []spec.Node{{ID: "edge", Address: "127.0.0.1", Bind: "127.0.0.1", Pool: strconv.Itoa(port)}}}
	base := submit(t, s, catalog, 0)
	reg, err := s.registration("edge", false)
	if err != nil {
		t.Fatal(err)
	}
	opts := node.Options{ID: "edge", Controller: server.URL, Fingerprint: s.Fingerprint(),
		TokenFile: filepath.Join(t.TempDir(), "token"), Driver: driver.Options{DataDir: t.TempDir()}}
	if err := os.WriteFile(opts.TokenFile, []byte(reg["token"].(string)), 0600); err != nil {
		t.Fatal(err)
	}
	start := func(o node.Options) func() {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- node.Run(ctx, o) }()
		return func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}
	stop := start(opts)
	defer func() { stop() }()
	wait := func(label string, timeout time.Duration, ready func(spec.State) bool) {
		t.Helper()
		for deadline := time.Now().Add(timeout); time.Now().Before(deadline); {
			raw, _ := admin.call(t, "GET /state", "", 200)
			var st spec.State
			if err := json.Unmarshal(raw, &st); err != nil {
				t.Fatal(err)
			}
			if len(st.Nodes) == 1 && ready(st) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %s", label)
	}
	wait("enrollment with initial NIC", 22*time.Second, func(st spec.State) bool { return st.Nodes[0].Online && slices.Contains(st.Nodes[0].Interfaces, iface) })
	catalog.Nodes[0].Limits = &spec.NodeLimits{MaxConnections: 1, Dynamic: &spec.DynamicLimit{
		Interface: iface, Direction: "max", BurstMS: 4, StepMbps: 2, TriggerMbps: 8, LimitMbps: 4,
		ReleaseMbps: 2, TriggerSeconds: 1, ReleaseSeconds: 2,
	}}
	catalog.Templates = []spec.Template{{ID: "local", Driver: "native", Protocol: "tcp", Meter: true,
		Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "edge"}}}}
	catalog.Services = []spec.Service{{ID: "echo", TemplateID: "local", Port: port, Target: echo.Addr().String()}}
	entry.Close()
	body, err := json.Marshal(map[string]any{"revision": base.Revision, "catalog": catalog})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := admin.call(t, "POST /plans", string(body), 200)
	var plan spec.Preview
	if err := json.Unmarshal(raw, &plan); err != nil || plan.ID == "" {
		t.Fatalf("invalid preview: %v", err)
	}
	raw, _ = admin.call(t, "POST /plans/"+plan.ID+"/apply", "{}", 200)
	var resp struct{ Job spec.Job }
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Job.Revision <= base.Revision {
		t.Fatalf("invalid job: %v", err)
	}
	wait("NIC protection report", 22*time.Second, func(st spec.State) bool {
		r := st.Nodes[0].Limits
		return st.Revision == resp.Job.Revision && r != nil && r.NIC != nil && r.NIC.Interface == iface &&
			r.NIC.State == "degraded" && r.NIC.Direction == "max" && r.NIC.CapMbps == 4 && r.NIC.BurstBytes == 2000
	})
	// Simulate an abrupt outage, including the long-lived notification
	// stream. httptest.Close alone waits indefinitely for active clients.
	_ = server.Config.Close()
	server.Close()
	if err := os.Remove(opts.TokenFile); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"disconnected", "offline restart"} {
		if phase == "offline restart" {
			stop()
			opts.TokenFile = ""
			stop = start(opts)
		}
		var c net.Conn
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			c, err = net.DialTimeout("tcp4", addr, time.Second)
			if err == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(phase, err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		payload := bytes.Repeat([]byte("echo"), 62500)
		started := time.Now()
		if _, err := c.Write(payload); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("%s echo failed: %v", phase, err)
		}
		elapsed := time.Since(started)
		t.Logf("%s: 500000 bytes combined, %.2f Mbit/s", phase, 4/elapsed.Seconds())
		if elapsed < 850*time.Millisecond {
			t.Fatal("lost NIC protection")
		}
		other, err := net.DialTimeout("tcp4", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		other.SetDeadline(time.Now().Add(time.Second))
		other.Write([]byte("x"))
		n, err := other.Read(got[:1])
		other.Close()
		if n != 0 || err == nil || os.IsTimeout(err) {
			t.Fatalf("%s: second connection was not rejected: %v", phase, err)
		}
		c.Close()
	}

	// Bring the same management endpoint back. The first pending batch may
	// already be sealed when the second transfer starts, so allow two reports.
	recovered := httptest.NewUnstartedServer(handler)
	recovered.Listener.Close()
	recovered.Listener, err = net.Listen("tcp4", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	recovered.TLS = testTLSConfig(t, s)
	recovered.StartTLS()
	defer recovered.Close()
	defer recovered.Config.Close()
	admin.http = recovered.Client()
	// The first sealed batch is replayed immediately. The second can wait
	// for the normal meter interval, currently 30 seconds on adaptive.
	policy, err := (spec.CommunicationPolicy{Mode: "adaptive"}).Resolve()
	if err != nil {
		t.Fatal(err)
	}
	var lastRX, lastTX uint64
	wait("offline usage upload", time.Duration(policy.Meter+20)*time.Second, func(st spec.State) bool {
		var rx, tx uint64
		for _, u := range st.Usage {
			if u.NodeID == "edge" && u.Role == "entry" && u.ServiceID == "echo" {
				rx += u.RX
				tx += u.TX
			}
		}
		if rx != lastRX || tx != lastTX {
			t.Logf("reconnect usage RX=%d TX=%d", rx, tx)
			lastRX, lastTX = rx, tx
		}
		return st.Nodes[0].Online && st.Nodes[0].Revision == resp.Job.Revision && rx == 500000 && tx == 500000
	})
	t.Log("mTLS reconnected, entry usage RX=500000 TX=500000")
}
