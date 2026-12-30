package driver

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func fxpRules(t *testing.T, driver, protocol, target string) (spec.Listener, spec.Listener) {
	t.Helper()
	var key [32]byte
	rand.Read(key[:])
	link := spec.FXPLink{LinkID: "0123456789abcdef87654321", Protocol: protocol, Key: hex.EncodeToString(key[:])}
	exit := rule(t, link.LinkID, target)
	exit.Driver, exit.Protocol, exit.Role, exit.FXP = driver, protocol, "transit", &link
	if driver == "fxp-v2udp" {
		exit.Protocol = "udp"
	}
	peer := link
	peer.Endpoint = endpoint(exit)
	entry := rule(t, "entry", target)
	for entry.Port == exit.Port {
		entry.Port = freePort(t)
	}
	entry.Driver, entry.Protocol, entry.FXP = driver, protocol, &peer
	return entry, exit
}

func TestFXPValidation(t *testing.T) {
	t.Setenv("HOPAXIS_FXP_SHA256", "")
	for _, driver := range []string{"fxp-v1", "fxp-v2udp", "fxp-v3"} {
		m := &Manager{binaries: map[string]string{driver: "/local/fxp"}}
		protocol := "both"
		if driver == "fxp-v2udp" {
			for _, unsupported := range []string{"tcp", "both"} {
				entry, exit := fxpRules(t, driver, unsupported, "example.com:443")
				for _, s := range []spec.Listener{entry, exit} {
					if _, err := m.prepare(s); err == nil {
						t.Fatal("accepted unsupported FXP V2 UDP stream")
					}
				}
			}
			protocol = "udp"
		}
		entry, exit := fxpRules(t, driver, protocol, "example.com:443")
		for _, s := range []spec.Listener{entry, exit} {
			c, err := m.prepare(s)
			if err != nil || c.FXP == s.FXP {
				t.Fatal("assignment ownership", err)
			}
			data, err := fxpConfig(c, 12345, nil)
			var cfg map[string]any
			if err != nil || json.Unmarshal(data, &cfg) != nil {
				t.Fatal("worker config")
			}
			if cfg["listenHost"] != "127.0.0.1" || cfg["listenPort"] != float64(12345) ||
				cfg["key"] != s.FXP.Key || cfg["transportVersion"] != strings.TrimPrefix(driver, "fxp-") ||
				(cfg["v3Transport"] == "tls") != (driver == "fxp-v3") || cfg["protocol"] != s.Protocol {
				t.Fatal("invalid worker transport", driver, s.Role)
			}
			if s.Role == "entry" {
				if cfg["exitHost"] != exit.Bind || cfg["exitPort"] != float64(exit.Port) || cfg["role"] != "entry" {
					t.Fatal("missing exit")
				}
			} else if cfg["role"] != "exit" || cfg["udpTargets"] == nil || cfg["exitHost"] != nil {
				t.Fatal("invalid exit target")
			}
		}
		for _, change := range []func(*spec.Listener){
			func(s *spec.Listener) { s.Driver = "native" },
			func(s *spec.Listener) { s.FXP = nil },
			func(s *spec.Listener) { s.FXP.Endpoint = endpoint(*s) },
			func(s *spec.Listener) { s.FXP.Endpoint = "example.com:65536" },
			func(s *spec.Listener) { s.FXP.Endpoint = "" },
			func(s *spec.Listener) { s.FXP.LinkID = "1234" },
			func(s *spec.Listener) { s.FXP.LinkID = strings.Repeat("z", 24) },
			func(s *spec.Listener) { s.FXP.Key = strings.Repeat("X", 64) },
			func(s *spec.Listener) { s.FXP.Key = "" },
			func(s *spec.Listener) { s.FXP.Protocol = "tcp" },
			func(s *spec.Listener) { s.Tunnel = &spec.Tunnel{} },
			func(s *spec.Listener) { s.Targets = &spec.TargetPool{} },
			func(s *spec.Listener) { s.Role = "transit" },
			func(s *spec.Listener) { s.Target = "bad?host:80" },
		} {
			s := entry
			v := *s.FXP
			s.FXP = &v
			change(&s)
			if _, err := m.prepare(s); err == nil || strings.Contains(err.Error(), entry.FXP.Key) {
				t.Fatal("invalid FXP assignment accepted or leaked credentials")
			}
		}
		exit.Protocol = "tcp"
		if _, err := m.prepare(exit); err == nil {
			t.Fatal("wrong exit protocol accepted")
		}
	}
}

func TestFXPAuthorization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "untrusted")
	body := []byte("local test fixture")
	if err := os.WriteFile(path, body, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	pin := hex.EncodeToString(sum[:])
	for _, tc := range []struct {
		path, digest, trust string
		ok                  bool
	}{
		{"relative", pin, "yes", false},
		{path, "", "yes", false},
		{path, strings.Repeat("0", 64), "yes", false},
		{path, pin, "", false},
		{path, pin, "yes", runtime.GOOS == "linux"},
	} {
		t.Setenv("HOPAXIS_FXP", tc.path)
		t.Setenv("HOPAXIS_FXP_SHA256", tc.digest)
		t.Setenv("HOPAXIS_FXP_TRUSTED_PEERS", tc.trust)
		f, err := openFXP(tc.path)
		if err == nil {
			f.Close()
		}
		if (err == nil) != tc.ok {
			t.Fatal("local authorization mismatch")
		}
	}
	if runtime.GOOS == "linux" {
		link := path + "-link"
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOPAXIS_FXP", link)
		if f, err := openFXP(link); err == nil {
			f.Close()
			t.Fatal("followed a symbolic link")
		}
		t.Setenv("HOPAXIS_FXP", path)
		if err := os.Chmod(path, 0775); err != nil {
			t.Fatal(err)
		}
		if f, err := openFXP(path); err == nil {
			f.Close()
			t.Fatal("group-writable helper accepted")
		}
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if f, err := openFXP(path); err == nil {
		f.Close()
		t.Fatal("replaced worker accepted")
	}
}

func fxpServerFirst(t *testing.T, m *Manager, entry, exit spec.Listener) {
	t.Helper()
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	const banner = "server greeting"
	go func() {
		conn, err := server.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = io.WriteString(conn, banner)
			_, _ = io.Copy(io.Discard, conn)
		}
	}()
	entry.Target = server.Addr().String()
	exit.Target = entry.Target
	apply(t, m, exit, entry)
	conn := dial(t, "tcp", endpoint(entry))
	defer conn.Close()
	buf := make([]byte, len(banner))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != banner {
		t.Fatal("server-first TCP delivery", err)
	}
}

func fxpCheckDenied(t *testing.T, entry spec.Listener, reason string) {
	t.Helper()
	for _, network := range []string{"tcp", "udp"} {
		if entry.Protocol != "both" && network != entry.Protocol {
			continue
		}
		conn := dial(t, network, endpoint(entry))
		conn.SetDeadline(time.Now().Add(200 * time.Millisecond))
		if roundtrip(conn, []byte("denied")) == nil {
			t.Fatal("unauthorized traffic", reason, network)
		}
		conn.Close()
	}
}

func TestFXPWorkers(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_FXP") != "yes" {
		t.Skip("requires an isolated Linux namespace and an authorized external FXP binary")
	}
	for _, driver := range []string{"fxp-v1", "fxp-v2udp", "fxp-v3"} {
		for _, protocol := range []string{"tcp", "udp", "both"} {
			if driver == "fxp-v2udp" && protocol != "udp" && !fxpStreamAvailable() {
				continue
			}
			t.Run(driver+"/"+protocol, func(t *testing.T) {
				m := manager(t, Options{})
				if !slices.Contains(m.Capabilities(), driver) {
					t.Fatal("missing FXP capability")
				}
				entry, exit := fxpRules(t, driver, protocol, echo(t))
				apply(t, m, exit, entry)
				transfer := func() {
					for _, proto := range []string{"tcp", "udp"} {
						if protocol != "both" && proto != protocol {
							continue
						}
						c := dial(t, proto, endpoint(entry))
						defer c.Close()
						if err := roundtrip(c, []byte(strings.Repeat("hopaxis!", 512))); err != nil {
							t.Fatal(proto, err)
						}
					}
				}
				transfer()
				want := uint64(4096)
				if protocol == "both" {
					want *= 2
				}
				waitFor(t, func() bool {
					for _, s := range m.Stats() {
						if s.ID == entry.ID && s.RX == want && s.TX == want {
							return true
						}
					}
					return false
				}, time.Second)
				if protocol == "tcp" {
					fxpServerFirst(t, m, entry, exit)
					// Return from the one-shot banner service to the original echo fixture before the restart checks.
					if driver == "fxp-v2udp" {
						apply(t, m, exit, entry)
					}
				}
				if driver != "fxp-v2udp" && protocol != "both" {
					return
				}
				m.mu.Lock()
				p := m.running[entry.ID].child
				m.mu.Unlock()
				if !strings.HasPrefix(p.address, "127.0.0.1:") || strings.Contains(strings.Join(append(slices.Clone(p.cmd.Args), p.cmd.Env...), " "), entry.FXP.Key) {
					t.Fatal("worker address or credentials exposed")
				}
				if err := p.cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				<-p.done
				waitFor(t, func() bool { return m.Health() == nil }, 6*time.Second)
				transfer()
				entry.FXP.Key = strings.Repeat("0", 64)
				apply(t, m, entry, exit)
				fxpCheckDenied(t, entry, "key mismatch")
				entry.FXP.Key = exit.FXP.Key
				exit.Allow = []string{"192.0.2.0/24"}
				apply(t, m, entry, exit)
				fxpCheckDenied(t, entry, "exit ACL")
				exit.Allow = []string{"127.0.0.1/32"}
				entry.Allow = []string{"192.0.2.0/24"}
				apply(t, m, entry, exit)
				fxpCheckDenied(t, entry, "entry ACL")
				apply(t, m)
				if conn, err := net.DialTimeout("tcp", endpoint(entry), time.Second); err == nil {
					conn.Close()
					t.Fatal("entry listener leaked")
				}
			})
		}
	}
}
