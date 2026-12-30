package driver

import (
	"bytes"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

func TestFXPWireGuardIsolation(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_FXP") != "yes" || !fxpKnownBuild() {
		t.Skip("requires an authorized FXP fixture on isolated Linux")
	}
	for _, driver := range []string{"fxp-v2udp", "fxp-v1", "fxp-v3"} {
		t.Run(driver, func(t *testing.T) {
			front, last := fxpRules(t, driver, "both", echo(t))
			relay := rule(t, strings.Repeat("c", 24), "")
			relay.Role = "transit"
			relay.FXPRelayNext = last.ID
			relay.Protocol = last.Protocol
			a, b, c := wgSiteFor(t, 1, front), wgSiteFor(t, 2, relay), wgSiteFor(t, 3, last)
			a.link(b)
			b.link(c)
			a.listener.FXP.Endpoint = endpoint(b.listener)
			a.listener.FXP.Next = b.listener.ID
			a.listener.FXP.Routed = true
			b.listener.Target = endpoint(c.listener)
			c.listener.FXP.Routed = true
			for _, s := range []*wgTestSite{c, b, a} {
				if s.outer != nil {
					s.outer.Close()
				}
				s.manager = wgManager(t, s.profile)
				if !slices.Contains(s.manager.Capabilities(), spec.FXPWGFeature) {
					t.Fatal("missing private capability")
				}
				apply(t, s.manager, s.listener)
				if s == a {
					continue
				}
				s.manager.mu.Lock()
				w := s.manager.running[s.listener.ID]
				_, ok := w.udp.(*wgtunnel.Datagram)
				inside := ok && w.tcp == nil && (s.listener.Protocol == "udp" || w.private != nil)
				s.manager.mu.Unlock()
				if !inside {
					t.Fatal("bound outside user-space WireGuard")
				}
			}
			// Private ports must remain unbound on the machine.
			guard, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: b.listener.Port})
			if err != nil {
				t.Fatal(err)
			}
			defer guard.Close()
			for _, network := range []string{"tcp", "udp"} {
				conn := dial(t, network, endpoint(a.listener))
				conn.SetDeadline(time.Now().Add(10 * time.Second))
				if err := roundtrip(conn, bytes.Repeat([]byte("g"), 1024)); err != nil {
					t.Fatal(network, err)
				}
				conn.Close()
			}
			wrong := a.listener
			link := *wrong.FXP
			wrong.FXP = &link
			link.Endpoint = endpoint(c.listener)
			if a.manager.Apply(t.Context(), []spec.Listener{wrong}) == nil {
				t.Fatal("unauthorized peer reached")
			}
			if b.manager.Apply(t.Context(), nil) != nil {
				t.Fatal("cannot stop transit")
			}
			time.Sleep(300 * time.Millisecond)
			for _, network := range []string{"tcp", "udp"} {
				conn := dial(t, network, endpoint(a.listener))
				conn.SetDeadline(time.Now().Add(1400 * time.Millisecond))
				if err := roundtrip(conn, []byte("blocked")); err == nil {
					t.Fatal("routed around required private hop")
				}
				conn.Close()
			}
			guard.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			if n, _, _ := guard.ReadFrom(make([]byte, 256)); n > 0 {
				t.Fatal("business used host fallback")
			}
			apply(t, b.manager, b.listener)
			time.Sleep(350 * time.Millisecond)
			ping(t, endpoint(a.listener), 1024)
		})
	}
}
