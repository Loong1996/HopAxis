package driver

import (
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
	"net/netip"
	"testing"
	"time"
)

func TestWireGuardReverseColdStart(t *testing.T) {
	for _, proto := range []string{"tcp", "udp", "both"} {
		t.Run(proto, func(t *testing.T) {
			e, s, b := reversePair(t)
			k1, p1 := wgKeyPair(t)
			k2, p2 := wgKeyPair(t)
			outer := freePort(t)
			ip1, ip2 := netip.MustParseAddr("10.177.3.1"), netip.MustParseAddr("10.177.3.2")
			e.WireGuard = "reverse"
			s.WireGuard = "reverse"
			b.WireGuard = "reverse"
			e.Tunnel.Protocol, s.Tunnel.Protocol, b.Tunnel.Protocol = proto, proto, proto
			e.Protocol, b.Protocol = proto, proto
			s.Bind = ip1.String()
			s.Allow = []string{ip2.String()}
			e.Tunnel.Endpoint = endpoint(s)
			b.Tunnel.Endpoint = endpoint(s)
			front := wgManager(t, wgtunnel.Profile{Name: "reverse", PrivateKey: k1, Local: ip1, Peer: ip2, PeerKey: p2, ListenPort: uint16(outer), Accept: []uint16{uint16(s.Port)}})
			exit := wgManager(t, wgtunnel.Profile{Name: "reverse", PrivateKey: k2, Local: ip2, Peer: ip1, PeerKey: p1, Endpoint: netip.MustParseAddrPort(fmt.Sprintf("127.0.0.1:%d", outer)), Dial: []netip.AddrPort{netip.MustParseAddrPort(endpoint(s))}})
			apply(t, front, e, s)
			if front.running[s.ID].tcp != nil || front.running[s.ID].private == nil {
				t.Fatal("reverse carrier outside WG")
			}
			apply(t, exit, b)
			if exit.running[b.ID].tcp != nil || exit.running[b.ID].udp != nil {
				t.Fatal("exit opened inbound listener")
			}
			for i := 0; i < 2; i++ {
				waitFor(t, func() bool { return front.ExitStatus()[0].Connected }, 15*time.Second)
				for _, n := range []string{"tcp", "udp"} {
					if proto != "both" && proto != n {
						continue
					}
					c := dial(t, n, endpoint(e))
					c.SetDeadline(time.Now().Add(8 * time.Second))
					if err := roundtrip(c, []byte("verified via reverse WG")); err != nil {
						t.Fatal(err)
					}
					c.Close()
				}
				if i == 0 {
					apply(t, exit)
					waitFor(t, func() bool { return !front.ExitStatus()[0].Connected }, 5*time.Second)
					copy := b
					tunnel := *b.Tunnel
					copy.Tunnel = &tunnel
					copy.Tunnel.Endpoint = ip1.String() + ":21"
					if err := exit.Apply(t.Context(), []spec.Listener{copy}); err == nil {
						t.Fatal("unapproved port")
					}
					apply(t, exit, b)
				}
			}
		})
	}
}
