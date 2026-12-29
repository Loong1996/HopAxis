//go:build unix

package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestExternalServiceLoopbackLifecycle(t *testing.T) {
	for _, key := range []string{"PATH", "HOPAXIS_WG_FILE", "HOPAXIS_NGINX", "HOPAXIS_SOCAT", "HOPAXIS_FXP"} {
		t.Setenv(key, "")
	}
	listen := func() net.Listener {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	// Distinct local fixtures prove which endpoint actually received traffic.
	// An opt-in handshake connects and closes without sending a byte.
	backend := func(label string) string {
		l := listen()
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				c.SetDeadline(time.Now().Add(2 * time.Second))
				if _, err := io.ReadFull(c, make([]byte, 1)); err == nil {
					_, _ = io.WriteString(c, label)
				}
				c.Close()
			}
		}()
		return l.Addr().String()
	}
	a, b := backend("A"), backend("B")
	reserved := listen()
	addr := reserved.Addr().String()
	port := reserved.Addr().(*net.TCPAddr).Port
	f := newExternalServiceSite(t, port)
	path := filepath.Join(t.TempDir(), "grants.json")
	t.Setenv("HOPAXIS_TRANSPORT_FILE", path)
	m, err := driver.New(driver.Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_ = reserved.Close()
	write := func(local string) {
		t.Helper()
		raw := fmt.Sprintf(`[{"name":"site","protocol":"tcp","local":%q,"target":"fixed.example:443","health":"tcp"}]`, local)
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		f.report.ExternalServices = m.ExternalServices(t.Context())
		f.report.Status.Drivers = append(m.Capabilities(), spec.ExternalServiceFeature, spec.RestartFeature)
		f.heartbeat(t)
	}
	ping := func(want string) {
		t.Helper()
		c, err := net.DialTimeout("tcp4", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		var reply [1]byte
		if _, err := io.ReadFull(c, reply[:]); err != nil || string(reply[:]) != want {
			t.Fatalf("expected %q, got %q: %v", want, reply, err)
		}
	}
	run := func(action string) {
		t.Helper()
		body := f.previewLine(t, action)
		raw, _ := f.admin.call(t, externalApply, body, 200)
		var job spec.Job
		if json.Unmarshal(raw, &job) != nil || job.Actor != externalServiceActor || job.Status != "pending" {
			t.Fatal(string(raw))
		}
		f.admin.call(t, externalApply, body, 409)
		next := f.heartbeat(t)
		if next == nil || (action == "stop") != (len(next.Listeners) == 0) {
			t.Fatalf("wrong assignment %+v", next)
		}
		for _, l := range next.Listeners {
			if l.Port != port || l.Target != "fixed.example:443" || l.Protocol != "tcp" || l.Bind != "127.0.0.1" || !slices.Equal(l.Allow, []string{"127.0.0.1/32"}) || l.ExternalProfile != "site" || action == "reload" && l.RestartToken == "" {
				t.Fatalf("changed grant %+v", l)
			}
		}
		if err := m.Apply(t.Context(), next.Listeners); err != nil {
			t.Fatal(err)
		}
		f.report.Applied, f.report.Operation = next.Generation, next.Operation
		f.report.ExternalServices = m.ExternalServices(t.Context())
		if f.heartbeat(t) != nil {
			t.Fatal("unexpected retry")
		}
		cur, err := current(f.db)
		if err != nil || cur.Revision != job.Revision || cur.Catalog.Services[0].Disabled != (action == "stop") {
			t.Fatal(cur, err)
		}
	}
	write(a)
	run("enable")
	ping("A")
	write(b)
	if !f.report.ExternalServices.Profiles[0].Changed {
		t.Fatal("missing drift")
	}
	ping("A")
	run("reload")
	ping("B")
	write("invalid")
	run("stop")
	if c, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
		c.Close()
		t.Fatal("stopped listener accepted a connection")
	}
	write(a)
	run("enable")
	ping("A")
	logs, _ := f.admin.call(t, "GET /audit", "", 200)
	for _, key := range []string{"external_preview", "external_enable", "external_reload", "external_stop", "service=line", "job="} {
		if !strings.Contains(string(logs), key) {
			t.Fatalf("missing audit %s", key)
		}
	}
	for _, value := range []string{a, b, "tcp_open", path, f.report.ExternalServices.Profiles[0].Grant} {
		if strings.Contains(string(logs), value) {
			t.Fatalf("leaked audit value %q", value)
		}
	}
}
