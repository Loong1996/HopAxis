package driver

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFXPV3Authorization(t *testing.T) {
	const pin = "65b00a52a62df1689c1cb69e5828fc5c003c668aa33818babff48f4e17efcca9"
	m := &Manager{binaries: map[string]string{"fxp-v3": "/local/fxp", "fxp-v1": "/local/fxp"}}
	for _, tc := range []struct {
		optIn, digest string
		ok            bool
	}{
		{"", pin, false}, {"true", pin, false}, {"yes", strings.Repeat("0", 64), false},
		{"yes", strings.ToUpper(pin), true},
	} {
		t.Setenv("HOPAXIS_FXP_V3_PLAINTEXT", tc.optIn)
		t.Setenv("HOPAXIS_FXP_SHA256", tc.digest)
		for _, feature := range []string{spec.FXPV3HTTPFeature, spec.FXPV3WSFeature} {
			if slices.Contains(m.Capabilities(), feature) != tc.ok || slices.Contains((&Manager{}).Capabilities(), feature) {
				t.Fatal("incorrect FXP V3 authorization", feature)
			}
		}
		for _, protocol := range []string{"tcp", "both"} {
			entry, exit := fxpRules(t, "fxp-v3", protocol, "127.0.0.1:443")
			for _, l := range []spec.Listener{entry, exit} {
				for _, mode := range []string{"", "tls", "http", "ws", "wss", "HTTP", "ws ", "tls\n"} {
					l.FXP.V3Transport = mode
					c, err := m.prepare(l)
					want := mode == "" || mode == "tls" || tc.ok && (mode == "http" || mode == "ws")
					if (err == nil) != want {
						t.Fatalf("unexpected V3 result for %q on %s: %v", mode, l.Role, err)
					}
					if err != nil {
						continue
					}
					b, err := fxpConfig(c, 12345, nil)
					var cfg map[string]any
					if err != nil || json.Unmarshal(b, &cfg) != nil {
						t.Fatal("worker rejected valid mode")
					}
					expected := mode
					if expected == "" {
						expected = "tls"
					}
					if cfg["v3Transport"] != expected || cfg["protocol"] != protocol {
						t.Fatal("worker mode was silently changed", mode)
					}
					for key := range cfg {
						if strings.HasPrefix(key, "v3") && key != "v3Transport" {
							t.Fatal("unexpected worker override", key)
						}
					}
					if mode == "http" || mode == "ws" {
						t.Setenv("HOPAXIS_FXP_V3_PLAINTEXT", "")
						if _, err := fxpConfig(c, 12345, nil); err == nil {
							t.Fatal("relaunched without authorization")
						}
						t.Setenv("HOPAXIS_FXP_V3_PLAINTEXT", tc.optIn)
					}
				}
			}
		}
	}
	for _, pair := range [][2]string{{"fxp-v1", "tcp"}, {"fxp-v3", "udp"}} {
		entry, exit := fxpRules(t, pair[0], pair[1], "127.0.0.1:443")
		for _, l := range []spec.Listener{entry, exit} {
			l.FXP.V3Transport = "http"
			if _, err := m.prepare(l); err == nil {
				t.Fatal("accepted inapplicable V3 configuration")
			}
		}
	}
}

func requireFXPV3Runtime(t *testing.T) {
	t.Helper()
	if os.Getenv("HOPAXIS_TEST_FXP") != "yes" || !fxpV3PlaintextAvailable() {
		t.Skip("requires an isolated, locally authorized FXP V3 runtime with plaintext outer connections enabled")
	}
}

// Inspect only the handshake sent to a disposable loopback listener. An
// echo alone could also pass if a runtime ignored the mode on both peers.
func TestFXPV3Handshake(t *testing.T) {
	requireFXPV3Runtime(t)
	for _, mode := range []string{"tls", "http", "ws"} {
		t.Run(mode, func(t *testing.T) {
			m := manager(t, Options{})
			server, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			entry, _ := fxpRules(t, "fxp-v3", "tcp", "127.0.0.1:443")
			entry.FXP.Endpoint = server.Addr().String()
			if mode != "tls" {
				entry.FXP.V3Options = &spec.FXPV3Options{Host: "service.test:8443", Path: "/pipe", UserAgent: "HopAxis-Test/2.4"}
				entry.FXP.V3Transport = mode
			}
			apply(t, m, entry)
			client := dial(t, "tcp", endpoint(entry))
			defer client.Close()
			if _, err := client.Write([]byte("local handshake test")); err != nil {
				t.Fatal(err)
			}
			server.SetDeadline(time.Now().Add(3 * time.Second))
			conn, err := server.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			r := bufio.NewReader(conn)
			if mode == "tls" {
				b, err := r.Peek(6)
				if err != nil || b[0] != 22 || b[1] != 3 || b[5] != 1 {
					t.Fatal("default outer connection did not send a TLS ClientHello")
				}
				return
			}
			req, err := http.ReadRequest(r)
			if err != nil || req.Method != "GET" || req.Proto != "HTTP/1.1" {
				t.Fatal("missing HTTP handshake")
			}
			defer req.Body.Close()
			if req.Host != "service.test:8443" || req.URL.Path != "/pipe" || req.UserAgent() != "HopAxis-Test/2.4" {
				t.Fatalf("V3 request metadata mismatch %q %q %q", req.Host, req.URL.Path, req.UserAgent())
			}
			upgrade := strings.EqualFold(req.Header.Get("Upgrade"), "websocket")
			if upgrade != (mode == "ws") {
				t.Fatal("unexpected WebSocket upgrade")
			}
		})
	}
}

func TestFXPV3OuterWorkers(t *testing.T) {
	requireFXPV3Runtime(t)
	for _, mode := range []string{"http", "ws"} {
		for _, protocol := range []string{"tcp", "both"} {
			t.Run(mode+"/"+protocol, func(t *testing.T) {
				m := manager(t, Options{})
				entry, exit := fxpRules(t, "fxp-v3", protocol, echo(t))
				entry.FXP.V3Transport, exit.FXP.V3Transport = mode, mode
				entry.FXP.V3Options = &spec.FXPV3Options{Host: "service.test:8443", Path: "/pipe", UserAgent: "HopAxis-Test/2.4"}
				exit.FXP.V3Options = entry.FXP.V3Options.Clone()
				if !slices.Contains(m.Capabilities(), entry.FXP.V3Feature()) {
					t.Fatal("missing selected V3 capability")
				}
				apply(t, m, exit, entry)
				if protocol == "both" {
					ping(t, endpoint(entry), 4096)
					waitFor(t, func() bool {
						for _, s := range m.Stats() {
							if s.ID == entry.ID && s.RX == 8192 && s.TX == 8192 {
								return true
							}
						}
						return false
					}, time.Second)
					m.mu.Lock()
					child := m.running[entry.ID].child
					m.mu.Unlock()
					if err := child.cmd.Process.Kill(); err != nil {
						t.Fatal(err)
					}
					<-child.done
					waitFor(t, func() bool { return m.Health() == nil }, 6*time.Second)
					ping(t, endpoint(entry), 4096)
				} else {
					c := dial(t, "tcp", endpoint(entry))
					if err := roundtrip(c, []byte(strings.Repeat("hopaxis!", 512))); err != nil {
						t.Fatal(err)
					}
					c.Close()
					fxpServerFirst(t, m, entry, exit)
					exit.FXP.V3Transport = ""
					if e := m.Apply(t.Context(), []spec.Listener{exit, entry}); e == nil {
						t.Fatal("TLS exit accepted leftover HTTP metadata")
					}
					exit.FXP.V3Options = nil
					apply(t, m, exit, entry)
					fxpCheckDenied(t, entry, "V3 outer connection mismatch")
					exit.FXP.V3Transport = mode
				}
				entry.FXP.Key = strings.Repeat("0", 64)
				apply(t, m, exit, entry)
				fxpCheckDenied(t, entry, "key mismatch")
				entry.FXP.Key = exit.FXP.Key
				exit.Allow = []string{"192.0.2.1/32"}
				apply(t, m, exit, entry)
				fxpCheckDenied(t, entry, "exit ACL")
				exit.Allow, entry.Allow = entry.Allow, exit.Allow
				apply(t, m, exit, entry)
				fxpCheckDenied(t, entry, "entry ACL")
			})
		}
	}
}
