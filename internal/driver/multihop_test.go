package driver

import (
	"crypto/rand"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Use distinct certificates and credentials at every hop. All listeners and
// the business target are reachable from the same loopback network so any
// accidental shortcut can succeed and is observable in these tests.
func multihopPair(t *testing.T, depth int) (spec.Listener, []spec.Listener, []spec.Listener) {
	t.Helper()
	entry, primary := tunnelPair(t, "both")
	other, standby := tunnelPair(t, "both")
	primary.ID, standby.ID = "first-exit", "second-exit"
	entry.Tunnel.RelayID, other.Tunnel.RelayID = primary.ID, standby.ID
	standby.Tunnel.Targets = []string{entry.Target}
	entry.Alternatives = []spec.Tunnel{*other.Tunnel}
	entry.Strategy = "chain-round_robin"
	entry.RelayChain = make([]spec.Tunnel, depth)
	hops := make([]spec.Listener, depth)
	targets := []string{endpoint(primary), endpoint(standby)}
	for i := depth - 1; i >= 0; i-- {
		client, server := tunnelPair(t, "tcp")
		server.RelayHop, server.ID = true, fmt.Sprintf("hop-%d", i)
		server.Tunnel.RelayID, client.Tunnel.RelayID = server.ID, server.ID
		server.Tunnel.Targets = targets
		hops[i], entry.RelayChain[i] = server, *client.Tunnel
		targets = []string{endpoint(server)}
	}
	return entry, hops, []spec.Listener{primary, standby}
}

func TestMultihopForwardingAndFailover(t *testing.T) {
	for _, mode := range []string{"failover", "round_robin", "latency"} {
		t.Run(mode, func(t *testing.T) {
			entry, hops, exits := multihopPair(t, 2)
			entry.Strategy = "chain-" + mode
			f, a, b := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
			x, y := manager(t, Options{}), manager(t, Options{})
			apply(t, x, exits[0])
			apply(t, y, exits[1])
			apply(t, b, hops[1])
			apply(t, a, hops[0])
			apply(t, f, entry)
			check := func(want int) {
				t.Helper()
				if st := f.ExitStatus(); len(st) != 1 || st[0].Branch != want {
					t.Fatalf("wanted branch %d, got %+v", want, st)
				}
			}
			check(-1)
			ping(t, endpoint(entry), 1400)
			check(0)
			for _, m := range []*Manager{a, b, x} {
				waitFor(t, func() bool {
					cs := m.Stats()
					return len(cs) == 1 && cs[0].RX > 2800 && cs[0].TX > 2800
				}, time.Second)
			}
			waitFor(t, func() bool {
				cs := f.Stats()
				return len(cs) == 1 && cs[0].RX == 2800 && cs[0].TX == 2800
			}, time.Second)
			if y.Stats()[0].RX != 0 {
				t.Fatal("idle exit received traffic")
			}
			ping(t, endpoint(entry), 713)
			if mode == "failover" {
				check(0)
			} else {
				check(1)
			}
			apply(t, x)
			ping(t, endpoint(entry), 1800)
			check(1)
			blocked := func(reason string) {
				t.Helper()
				conn := dial(t, "tcp", endpoint(entry))
				defer conn.Close()
				if roundtrip(conn, []byte("must follow the full route")) == nil {
					t.Fatalf("forwarded despite %s", reason)
				}
			}
			apply(t, b)
			blocked("missing fixed relay")
			apply(t, b, hops[1])
			entry.RelayChain[1].Password = rand.Text()
			apply(t, f, entry)
			blocked("wrong intermediate credential")
			entry.RelayChain[1].Password = hops[1].Tunnel.Password
			entry.RelayChain[1].CA = entry.RelayChain[0].CA
			apply(t, f, entry)
			blocked("wrong intermediate CA")
		})
	}
}

func TestMultihopEightRelays(t *testing.T) {
	entry, hops, exits := multihopPair(t, 8)
	m := manager(t, Options{})
	listeners := append([]spec.Listener{entry}, hops...)
	listeners = append(listeners, exits...)
	apply(t, m, listeners...)
	ping(t, endpoint(entry), 4096)
	ping(t, endpoint(entry), 123)
	if m.ExitStatus()[0].Branch != 1 {
		t.Fatal("standby not reached through all eight hops")
	}
}

func TestMultihopRejectsPartialOrInvalidChain(t *testing.T) {
	entry, hops, _ := multihopPair(t, 2)
	m := manager(t, Options{})
	for _, edit := range []func(*spec.Listener){
		func(l *spec.Listener) { l.RelayChain = nil },
		func(l *spec.Listener) { l.RelayChain = make([]spec.Tunnel, 9) },
		func(l *spec.Listener) { l.Strategy = "failover" },
		func(l *spec.Listener) { l.Strategy = "chain-reverse" },
		func(l *spec.Listener) { l.RelayHop = true },
		func(l *spec.Listener) { l.RelayChain[0].Endpoint = endpoint(*l) },
		func(l *spec.Listener) { l.RelayChain[0].RelayID = l.Tunnel.RelayID },
		func(l *spec.Listener) { l.RelayChain[1].RelayID = l.Alternatives[0].RelayID },
		func(l *spec.Listener) { l.RelayChain[1].RelayID = l.RelayChain[0].RelayID },
		func(l *spec.Listener) { l.RelayChain[1].Protocol = "udp" },
		func(l *spec.Listener) { l.RelayChain[1].CA = "" },
		func(l *spec.Listener) { l.RelayChain[1].Targets = []string{l.Target} },
		func(l *spec.Listener) { l.RelayChain[1].Key = hops[1].Tunnel.Key },
	} {
		bad := entry
		bad.RelayChain = slices.Clone(entry.RelayChain)
		edit(&bad)
		if _, err := m.prepare(bad); err == nil {
			t.Fatal("accepted invalid chain")
		}
	}
	hops[0].Tunnel.Protocol = "both"
	if _, err := m.prepare(hops[0]); err == nil {
		t.Fatal("allowed non-TCP payload at fixed relay")
	}
}

func TestMultihopReverseEntriesReconnectIndependently(t *testing.T) {
	a, carrierA, clientA := reversePair(t)
	b, carrierB, clientB := reversePair(t)
	carrierB.ID, clientB.ID = "carrier-b", "client-b"
	carrierB.Tunnel.RelayID, b.Tunnel.RelayID, clientB.Tunnel.RelayID = carrierB.ID, carrierB.ID, carrierB.ID
	b.Target, clientB.Target = a.Target, a.Target
	carrierB.Tunnel.Targets, clientB.Tunnel.Targets = []string{a.Target}, []string{a.Target}
	left, right, exit := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
	apply(t, left, a, carrierA)
	apply(t, right, b, carrierB)
	apply(t, exit, clientA, clientB)
	connected := func(m *Manager) bool { return m.ExitStatus()[0].Connected }
	waitFor(t, func() bool { return connected(left) && connected(right) }, 3*time.Second)
	ping(t, endpoint(a), 810)
	ping(t, endpoint(b), 815)
	held := dial(t, "tcp", endpoint(b))
	defer held.Close()
	if err := roundtrip(held, []byte("B before removal")); err != nil {
		t.Fatal(err)
	}
	apply(t, exit, clientB)
	waitFor(t, func() bool { return !connected(left) }, 3*time.Second)
	if err := roundtrip(held, []byte("B while A offline")); err != nil {
		t.Fatal(err)
	}
	apply(t, exit, clientA, clientB)
	waitFor(t, func() bool { return connected(left) && connected(right) }, 3*time.Second)
	ping(t, endpoint(a), 1031)
	if err := roundtrip(held, []byte("B after A reconnect")); err != nil {
		t.Fatal(err)
	}
}
