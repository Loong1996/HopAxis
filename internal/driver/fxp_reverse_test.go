package driver

import (
	"fmt"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

func TestFXPReverseLocal(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_FXP") != "yes" || !fxpKnownBuild() {
		t.Skip("isolated Linux only")
	}
	for _, priv := range []bool{false, true} {
		t.Run(fmt.Sprint("private=", priv), func(t *testing.T) {
			a, s, b := reversePair(t)
			var f, m *Manager
			if priv {
				k1, p1 := wgKeyPair(t)
				k2, p2 := wgKeyPair(t)
				outer := freePort(t)
				ip1, ip2 := netip.MustParseAddr("10.177.11.1"), netip.MustParseAddr("10.177.11.2")
				a.WireGuard = "reverse"
				s.WireGuard = "reverse"
				b.WireGuard = "reverse"
				s.Bind = ip1.String()
				s.Allow = []string{ip2.String()}
				a.Tunnel.Endpoint = endpoint(s)
				b.Tunnel.Endpoint = endpoint(s)
				f = wgManager(t, wgtunnel.Profile{Name: "reverse", PrivateKey: k1, Local: ip1, Peer: ip2, PeerKey: p2, ListenPort: uint16(outer), Accept: []uint16{uint16(s.Port)}})
				m = wgManager(t, wgtunnel.Profile{Name: "reverse", PrivateKey: k2, Local: ip2, Peer: ip1, PeerKey: p1, Endpoint: netip.MustParseAddrPort(fmt.Sprintf("127.0.0.1:%d", outer)), Dial: []netip.AddrPort{netip.MustParseAddrPort(endpoint(s))}})
			} else {
				f = manager(t, Options{})
				m = manager(t, Options{})
			}
			entry, exit := fxpRules(t, "fxp-v2udp", "both", a.Target)
			a.Driver, b.Driver, b.ID = entry.Driver, exit.Driver, exit.ID
			a.Tunnel.Protocol, b.Tunnel.Protocol, s.Tunnel.Protocol, b.Protocol = "udp", "udp", "udp", "udp"
			a.FXP, b.FXP = entry.FXP, exit.FXP
			a.FXP.Endpoint = endpoint(s)
			apply(t, f, a, s)
			online := func() bool { return f.ExitStatus()[0].Connected }
			for i := 0; i < 2; i++ {
				apply(t, m, b)
				waitFor(t, online, 6*time.Second)
				m.mu.Lock()
				w := m.running[b.ID]
				if w.tcp != nil || w.udp != nil || w.private != nil || w.child == nil {
					m.mu.Unlock()
					t.Fatal("remote created unexpected business listener")
				}
				m.mu.Unlock()
				ping(t, endpoint(a), 720)
				apply(t, m)
				waitFor(t, func() bool { return !online() }, 5*time.Second)
				if i == 0 {
					apply(t, f)
					apply(t, f, a, s)
				}
			}
			if _, err := m.prepare(spec.Listener{ID: b.ID, Driver: b.Driver, Role: "transit", Strategy: "reverse-exit"}); err == nil {
				t.Fatal("unpaired connector accepted")
			}
		})
	}
}
