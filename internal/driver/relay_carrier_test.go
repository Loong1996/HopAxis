package driver

import (
	"bytes"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func setRelayCarrier(l spec.Listener, carrier string) {
	l.Tunnel.Carrier = carrier
	set := func(tunnels []spec.Tunnel) {
		for i := range tunnels {
			tunnels[i].Carrier = carrier
		}
	}
	set(l.Alternatives)
	set(l.RelayChain)
	for _, p := range l.RelayPaths {
		set(p.Exits)
		set(p.RelayChain)
	}
}

func TestGOSTCarrierEcho(t *testing.T) {
	for _, mode := range []string{"tls", "wss", "mux-tls", "mux-wss"} {
		t.Run(mode, func(t *testing.T) {
			entry, exit := tunnelPair(t, "both")
			setRelayCarrier(entry, mode)
			setRelayCarrier(exit, mode)
			front, ix := manager(t, Options{}), manager(t, Options{})
			apply(t, ix, exit)
			apply(t, front, entry)
			const packetSize = 4096
			ping(t, endpoint(entry), packetSize)
			held := dial(t, "tcp", endpoint(entry))
			defer held.Close()
			payload := bytes.Repeat([]byte("binary"), 16000)
			if err := roundtrip(held, payload); err != nil {
				t.Fatal(err)
			}
			if err := held.(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			if n, err := held.Read(make([]byte, 1)); n != 0 || err != io.EOF {
				t.Fatal("did not propagate TCP FIN", n, err)
			}
			want := uint64(2*packetSize + len(payload))
			waitFor(t, func() bool {
				s := front.Stats()[0]
				return s.RX == want && s.TX == want
			}, time.Second)
			if s := ix.Stats()[0]; s.RX <= want || s.TX <= want {
				t.Fatal("unmetered carrier", s)
			}
		})
	}
}

func TestGOSTCarrierMultiplex(t *testing.T) {
	for _, mode := range []string{"mux-tls", "mux-wss"} {
		t.Run(mode, func(t *testing.T) {
			entry, exit := tunnelPair(t, "both")
			setRelayCarrier(entry, mode)
			setRelayCarrier(exit, mode)
			front, ix := manager(t, Options{}), manager(t, Options{})
			apply(t, ix, exit)
			apply(t, front, entry)
			const n = 12
			peers := make([]net.Conn, n)
			for i := range peers {
				peers[i] = dial(t, []string{"tcp", "udp"}[i%2], endpoint(entry))
				defer peers[i].Close()
			}
			var group sync.WaitGroup
			for i, peer := range peers {
				group.Go(func() {
					if err := roundtrip(peer, bytes.Repeat([]byte{byte(i + 1)}, 2000+i)); err != nil {
						t.Error(i, err)
					}
				})
			}
			group.Wait()
			// One accepted TCP socket plus one slot per Relay stream.
			if got := len(ix.slots.tcp); got != n+1 {
				t.Fatalf("%d streams used %d TCP slots", n, got)
			}
			peers[0].Close()
			if err := roundtrip(peers[1], []byte("sibling")); err != nil {
				t.Fatal(err)
			}
			apply(t, front)
			waitFor(t, func() bool { return len(ix.slots.tcp) == 0 && len(ix.slots.udp) == 0 }, 2*time.Second)
		})
	}
}

func TestGOSTCarrierBranchSelection(t *testing.T) {
	for _, mode := range []string{"wss", "mux-tls", "mux-wss"} {
		t.Run(mode, func(t *testing.T) {
			entry, hops, exits := backupRelayPair(t)
			entry.Target = taggedTarget(t, 'a')
			entry.Targets = &spec.TargetPool{Strategy: "round_robin", Addresses: []string{entry.Target, taggedTarget(t, 'b')}}
			for _, exit := range exits {
				exit.Tunnel.Targets = slices.Clone(entry.Targets.Addresses)
				setRelayCarrier(exit, mode)
			}
			for _, hop := range hops {
				setRelayCarrier(hop, mode)
			}
			setRelayCarrier(entry, mode)
			m, first, primary, backup := manager(t, Options{}), manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
			x, y := manager(t, Options{}), manager(t, Options{})
			apply(t, x, exits[0])
			apply(t, y, exits[1])
			apply(t, first, hops[0])
			apply(t, primary, hops[1])
			apply(t, backup, hops[2])
			apply(t, m, entry)
			probe := func(tag byte, branch, path int) {
				t.Helper()
				for _, network := range []string{"tcp", "udp"} {
					peer := dial(t, network, endpoint(entry))
					targetReply(t, peer, tag)
					peer.Close()
					if status := m.ExitStatus()[0]; status.Branch != branch || status.RelayPath != path {
						t.Fatalf("unexpected %s path %+v", network, status)
					}
				}
			}
			probe('a', 0, 0)
			probe('b', 1, 0)
			if first.Stats()[0].RX == 0 || primary.Stats()[0].RX == 0 || backup.Stats()[0].RX != 0 {
				t.Fatal("unexpected intermediate")
			}
			apply(t, primary)
			probe('a', 0, 1)
			m.SetBlockedRelays([]string{exits[1].ID})
			probe('b', 0, 1)
			// A healthy standby pool must not hide a restored primary.
			apply(t, primary, hops[1])
			m.SetBlockedRelays(nil)
			probe('a', 0, 0)
			apply(t, first)
			requireTargetBlocked(t, dial(t, "tcp", endpoint(entry)))
			requireTargetBlocked(t, dial(t, "udp", endpoint(entry)))
		})
	}
}
