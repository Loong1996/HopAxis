//go:build unix

package driver

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func externalTestFile(t *testing.T) func(string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transport.json")
	t.Setenv("HOPAXIS_TRANSPORT_FILE", path)
	return func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func externalTestManager(t *testing.T) *Manager {
	t.Helper()
	// Manager startup must not probe an installed executable or open
	// a separately configured private network on the test machine.
	for _, key := range []string{"PATH", "HOPAXIS_FXP", "HOPAXIS_NGINX", "HOPAXIS_SOCAT", "HOPAXIS_WG_FILE"} {
		t.Setenv(key, "")
	}
	return manager(t, Options{})
}

func externalRecord(target, local string) string {
	return fmt.Sprintf(`{"name":"local-a","target":%q,"protocol":"both","local":%q}`, target, local)
}

func TestExternalProfileLoopback(t *testing.T) {
	write := externalTestFile(t)
	m := externalTestManager(t)
	if slices.Contains(m.Capabilities(), "external") {
		t.Fatal("advertised missing file")
	}
	// The nominal target is reserved but cannot echo. Only the authorized
	// service can complete the TCP and UDP round trips.
	tcp, udp := localPair(t)
	defer tcp.Close()
	defer udp.Close()
	target := tcp.Addr().String()
	a, b := echo(t), echo(t)
	s := rule(t, "external-front", target)
	s.Driver, s.ExternalProfile = "external", "local-a"
	write("[" + externalRecord(target, a) + "]")
	if !slices.Contains(m.Capabilities(), "external") {
		t.Fatal("missing external capability")
	}
	apply(t, m, s)
	ping(t, endpoint(s), 2048)
	old := dial(t, "tcp", endpoint(s))
	defer old.Close()
	if err := roundtrip(old, []byte("before")); err != nil {
		t.Fatal(err)
	}
	write("[" + externalRecord(target, b) + "]")
	apply(t, m, s)
	if err := roundtrip(old, []byte("after")); err == nil {
		t.Fatal("stale session after local endpoint change")
	}
	ping(t, endpoint(s), 2048)
	m.mu.Lock()
	active := m.desired[s.ID]
	m.mu.Unlock()
	if active.Target != b || !active.targets[target] || active.binary != "" {
		t.Fatal("unexpected dial policy")
	}
	write("[" + externalRecord(a, b) + "]")
	if err := m.Apply(t.Context(), []spec.Listener{s}); !errors.Is(err, errExternalGrant) {
		t.Fatalf("reloaded changed grant: %v", err)
	}
	if err := validateExternalListeners(map[string]*config{s.ID: active}); !errors.Is(err, errExternalGrant) {
		t.Fatalf("stale recovery accepted: %v", err)
	}
	changed := s
	changed.Target = a
	replacement, err := m.prepare(changed)
	if err != nil || active.canKeep(replacement) {
		t.Fatalf("business target change must retire existing sessions: %v", err)
	}
	write("[]")
	if slices.Contains(m.Capabilities(), "external") || m.Apply(t.Context(), []spec.Listener{s}) == nil {
		t.Fatal("invalid file silently accepted")
	}
	// A rejected revision preserves the last successful one. Removal
	// must remain possible even when the local manifest is broken.
	ping(t, endpoint(s), 256)
	apply(t, m)
}

func TestExternalProfileNoFallback(t *testing.T) {
	write := externalTestFile(t)
	m := externalTestManager(t)
	tcp, udp := localPair(t)
	local := tcp.Addr().String()
	defer tcp.Close()
	defer udp.Close()
	s := rule(t, "front", echo(t))
	s.Driver, s.ExternalProfile = "external", "local-a"
	write("[" + externalRecord(s.Target, local) + "]")
	apply(t, m, s)
	tcp.Close()
	udp.Close()
	conn := dial(t, "tcp", endpoint(s))
	defer conn.Close()
	if err := roundtrip(conn, []byte("must fail")); err == nil || os.IsTimeout(err) {
		t.Fatalf("expected prompt failure without direct fallback, got %v", err)
	}
	// Even a different managed listener must not occupy the service port.
	other := s
	other.ID, other.Driver, other.ExternalProfile = "other", "native", ""
	other.Port = tcp.Addr().(*net.TCPAddr).Port
	if err := m.Apply(t.Context(), []spec.Listener{s, other}); err == nil {
		t.Fatal("managed listener captured a reserved endpoint")
	}
}

func TestExternalProfileRejectsMismatch(t *testing.T) {
	write := externalTestFile(t)
	m := externalTestManager(t)
	local := echo(t)
	s := rule(t, "front", "target.example:443")
	s.Driver, s.ExternalProfile = "external", "local-a"
	write("[" + externalRecord(s.Target, local) + "]")
	for name, change := range map[string]func(*spec.Listener){
		"missing":   func(v *spec.Listener) { v.ExternalProfile = "" },
		"unknown":   func(v *spec.Listener) { v.ExternalProfile = "unknown" },
		"driver":    func(v *spec.Listener) { v.Driver = "native" },
		"role":      func(v *spec.Listener) { v.Role = "transit" },
		"host":      func(v *spec.Listener) { v.Target = "other.example:443" },
		"port":      func(v *spec.Listener) { v.Target = "target.example:444" },
		"protocol":  func(v *spec.Listener) { v.Protocol = "tcp" },
		"wireguard": func(v *spec.Listener) { v.WireGuard = "other" },
		"fxp":       func(v *spec.Listener) { v.FXP = &spec.FXPLink{} },
		"relay":     func(v *spec.Listener) { v.Tunnel = &spec.Tunnel{} },
		"pool":      func(v *spec.Listener) { v.Targets = &spec.TargetPool{} },
	} {
		bad := s
		change(&bad)
		if _, err := m.prepare(bad); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	s.Protocol = "tcp"
	write(strings.Replace("["+externalRecord(s.Target, local)+"]", "both", "tcp", 1))
	if _, err := m.prepare(s); err != nil {
		t.Fatal(err)
	}
	s.Transport = &spec.Transport{ProxySend: "v1"}
	if _, err := m.prepare(s); err == nil {
		t.Fatal("accepted transport override")
	}
	s.Transport, s.Protocol = nil, "both"
	write("[" + externalRecord(s.Target, endpoint(s)) + "]")
	if _, err := m.prepare(s); err == nil {
		t.Fatal("self forwarding allowed")
	}
}

func TestExternalProfileManifest(t *testing.T) {
	write := externalTestFile(t)
	row := externalRecord("target.example:443", "127.0.0.1:9000")
	valid := "[" + row + "]"
	write(valid)
	if !externalAvailable() {
		t.Fatal("valid manifest rejected")
	}
	for _, data := range []string{
		"", "null", "[]", valid + "{}", valid + strings.Repeat(" ", maxExternalBytes),
		"[" + row + "," + row + "]", "[" + row + "," + strings.Replace(row, "local-a", "b", 1) + "]",
		strings.Replace(valid, "{", `{"name":"b",`, 1),
		strings.Replace(valid, "{", `{"command":"invalid",`, 1),
		strings.Replace(valid, "name", "Name", 1),
		strings.Replace(valid, "local-a", "../local", 1),
		strings.Replace(valid, "both", "*", 1),
		strings.Replace(valid, "target.example", "*", 1),
		strings.Replace(valid, "target.example", "0.0.0.0", 1),
	} {
		write(data)
		if externalAvailable() {
			t.Errorf("accepted %.160s", data)
		}
	}
	for _, local := range []string{"localhost:9000", "0.0.0.0:9000", "127.0.0.1:0", "127.0.0.1:09000", "192.0.2.1:9000", "[::]:9000", "[::1%lo]:9000", "[::ffff:127.0.0.1]:9000"} {
		write("[" + externalRecord("target.example:443", local) + "]")
		if externalAvailable() {
			t.Errorf("accepted %q", local)
		}
	}
	write("[" + externalRecord("[2001:db8::1]:443", "[::1]:9000") + "]")
	path := os.Getenv("HOPAXIS_TRANSPORT_FILE")
	if err := os.Chmod(path, 0400); err != nil || !externalAvailable() {
		t.Fatalf("IPv6 manifest rejected: %v", err)
	}
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_TRANSPORT_FILE", path+".link")
	if externalAvailable() {
		t.Fatal("accepted symlink")
	}
	t.Setenv("HOPAXIS_TRANSPORT_FILE", path)
	if err := os.Chmod(path, 0644); err != nil || externalAvailable() {
		t.Fatalf("insecure mode: %v", err)
	}
}
