package driver

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFXPV3RequestOptions(t *testing.T) {
	t.Setenv("HOPAXIS_FXP_SHA256", "65b00a52a62df1689c1cb69e5828fc5c003c668aa33818babff48f4e17efcca9")
	m := &Manager{binaries: map[string]string{"fxp-v3": "/dev/null"}}
	entry, _ := fxpRules(t, "fxp-v3", "tcp", "127.0.0.1:443")
	enabled := false
	t.Setenv("HOPAXIS_FXP_V3_PLAINTEXT", "yes")
	entry.FXP.V3Transport = "ws"
	entry.FXP.V3Options = &spec.FXPV3Options{Host: "edge.test:8443", Path: "/link", UserAgent: "HopAxis/2.4", Multiplex: &enabled}
	c, err := m.prepare(entry)
	if err != nil {
		t.Fatal(err)
	}
	enabled = true
	if *c.FXP.V3Options.Multiplex {
		t.Fatal("aliased request")
	}
	raw, e := fxpConfig(c, 12345, nil)
	if e != nil {
		t.Fatal(e)
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil || payload["v3Host"] != "edge.test:8443" || payload["v3Multiplex"] != false || payload["v3Path"] != "/link" || payload["v3UserAgent"] != "HopAxis/2.4" || payload["targetIp"] != "127.0.0.1" {
		t.Fatal("V3 metadata missing or changed dial target")
	}
	for _, bad := range []spec.FXPV3Options{{}, {Host: "user@edge.test"}, {Host: "edge.test\r\nx: 1"}, {Path: "//edge.test"}, {Path: "/line%0d%0a"}, {Path: "/token?q=key"}, {ServerName: "127.0.0.1"}, {UserAgent: "a\nb"}} {
		entry.FXP.V3Options = &bad
		if _, e := m.prepare(entry); e == nil {
			t.Fatal("unsafe request metadata accepted", bad)
		}
	}
}

func TestFXPMultihopLocal(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_FXP") != "yes" || !fxpKnownBuild() {
		t.Skip("isolated Linux only")
	}
	for _, driver := range []string{"fxp-v1", "fxp-v3", "fxp-v2udp"} {
		for _, proto := range []string{"tcp", "udp", "both"} {
			t.Run(driver+"-"+proto, func(t *testing.T) {
				m := manager(t, Options{})
				a, x := fxpRules(t, driver, proto, echo(t))
				if driver == "fxp-v3" && proto != "udp" {
					mux := proto == "both"
					x.FXP.V3Options = &spec.FXPV3Options{ServerName: "exit.test", Multiplex: &mux}
					a.FXP.V3Options = x.FXP.V3Options.Clone()
				}
				b := rule(t, strings.Repeat("c", 24), endpoint(x))
				b.Role = "transit"
				b.Protocol = x.Protocol
				a.FXP.Routed = true
				a.FXP.Endpoint = endpoint(b)
				a.FXP.Next = b.ID
				x.FXP.Routed = true
				a.Strategy = "failover"
				bad := *a.FXP
				bad.LinkID = strings.Repeat("a", 24)
				bad.Next = strings.Repeat("d", 24)
				bad.Endpoint = endpoint(rule(t, "unused", x.Target))
				a.FXPAlternates = []spec.FXPLink{*a.FXP}
				a.FXP = &bad
				if !slices.Contains(m.Capabilities(), a.FXPRouteCapability()) {
					t.Fatal("route capability missing")
				}
				apply(t, m, x, b, a)
				for _, network := range []string{"tcp", "udp"} {
					if proto != "both" && proto != network {
						continue
					}
					conn := dial(t, network, endpoint(a))
					defer conn.Close()
					if err := roundtrip(conn, bytes.Repeat([]byte("h"), 1024)); err != nil {
						t.Fatal("routed echo", network, err)
					}
					if v := m.ExitStatus(); len(v) != 1 || v[0].Branch != 1 {
						t.Fatal("unexpected selection", v)
					}
				}
				apply(t, m, x, a)
				time.Sleep(300 * time.Millisecond)
				for _, network := range []string{"tcp", "udp"} {
					if proto != "both" && proto != network {
						continue
					}
					conn := dial(t, network, endpoint(a))
					conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
					if roundtrip(conn, []byte("no direct")) == nil {
						t.Fatal("fixed hop was bypassed")
					}
					conn.Close()
				}
			})
		}
	}
}
