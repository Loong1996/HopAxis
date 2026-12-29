//go:build linux && hopaxis_isolated

package control

import (
	"context"
	"encoding/json"
	"io"
	"net"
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

// Requires the same offline container and validated 2.2.126 build as the
// driver suite. Run both Node loops, including enrollment and mTLS exchange.
func TestFXPV3ControllerToNodes(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_FXP") != "yes" || os.Getenv("HOPAXIS_FXP_V3_PLAINTEXT") != "yes" {
		t.Skip("requires an isolated FXP V3 runtime authorized on both peers")
	}
	s, _ := fixture(t)
	server := httptest.NewUnstartedServer(s.Handler())
	server.TLS = testTLSConfig(t, s)
	server.StartTLS()
	defer server.Close()
	admin := webClient{base: server.URL + "/api/v2", http: server.Client()}.login(t)
	reserve := func() net.Listener {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	target := reserve()
	go func() {
		for {
			conn, err := target.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	c := spec.Catalog{}
	ports := map[string]net.Listener{}
	for _, id := range []string{"a", "ix"} {
		ports[id] = reserve()
		port := ports[id].Addr().(*net.TCPAddr).Port
		c.Nodes = append(c.Nodes, spec.Node{ID: id, Address: "127.0.0.1", Bind: "127.0.0.1", Pool: strconv.Itoa(port)})
	}
	revision := submit(t, s, c, 1).Revision
	for _, n := range c.Nodes {
		reg, err := s.registration(n.ID, false)
		if err != nil {
			t.Fatal(err)
		}
		opts := node.Options{ID: n.ID, Controller: server.URL, Fingerprint: s.Fingerprint(),
			TokenFile: filepath.Join(t.TempDir(), "token"), Driver: driver.Options{DataDir: t.TempDir()}}
		if err := os.WriteFile(opts.TokenFile, []byte(reg["token"].(string)), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- node.Run(ctx, opts) }()
		defer func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}()
	}
	wait := func(ready func(spec.State) bool) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
			st, err := s.state("", true)
			if err != nil {
				t.Fatal(err)
			}
			if ready(st) {
				return
			}
			for _, j := range st.Jobs {
				if j.Status == "failed" || j.Status == "rolling_back" {
					t.Fatal(j.Error)
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("timeout waiting for FXP peers")
	}
	wait(func(st spec.State) bool {
		for _, n := range st.Nodes {
			if !n.Online || !slices.Contains(n.Drivers, spec.FXPV3HTTPFeature) || !slices.Contains(n.Drivers, spec.FXPV3WSFeature) {
				return false
			}
		}
		return len(st.Nodes) == 2
	})
	c.Templates = []spec.Template{{ID: "t", Driver: "fxp-v3", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}}}
	c.Services = []spec.Service{{ID: "one", TemplateID: "t", Target: target.Addr().String()}}
	entry := ports["a"].Addr().String()
	for _, l := range ports {
		l.Close()
	}
	for _, mode := range []string{"", "http", "ws", "tls"} {
		c.Templates[0].FXPV3Transport = mode
		b, err := json.Marshal(map[string]any{"revision": revision, "catalog": c})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := admin.call(t, "POST /plans", string(b), 200)
		var preview spec.Preview
		if err := json.Unmarshal(raw, &preview); err != nil || len(preview.Plan.Listeners) != 2 ||
			len(preview.Plan.Routes) != 1 || preview.Plan.Routes[0].Endpoint != entry {
			t.Fatal("wrong preview or changed entry endpoint")
		}
		expected := mode
		if mode == "tls" {
			expected = ""
		}
		for _, l := range preview.Plan.Listeners {
			if l.FXP == nil || l.FXP.Key != "" || l.FXP.V3Transport != expected {
				t.Fatal("incorrect public link")
			}
		}
		raw, _ = admin.call(t, "POST /plans/"+preview.ID+"/apply", "{}", 200)
		var response struct{ Job spec.Job }
		if err := json.Unmarshal(raw, &response); err != nil || !slices.Equal(response.Job.Nodes, []string{"ix", "a"}) {
			t.Fatal("incorrect deployment order")
		}
		revision = response.Job.Revision
		wait(func(st spec.State) bool { return st.Revision == revision })
		conn, err := net.DialTimeout("tcp4", entry, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(4 * time.Second))
		data := "local FXP " + mode
		if _, err := io.WriteString(conn, data); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		got := make([]byte, len(data))
		_, err = io.ReadFull(conn, got)
		conn.Close()
		if err != nil || string(got) != data {
			t.Fatal("FXP round trip failed", mode, err)
		}
		t.Logf("mode %q revision %d authenticated, acknowledged and echoed", mode, revision)
	}
}
