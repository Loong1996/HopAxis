package driver

import (
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func fixedRelayPair(t *testing.T, depth int) (spec.Listener, []spec.Listener, spec.Listener) {
	t.Helper()
	entry, hops, exits := multihopPair(t, depth)
	entry.Strategy, entry.Alternatives = "chain-fixed", nil
	hops[depth-1].Tunnel.Targets = []string{endpoint(exits[0])}
	return entry, hops, exits[0]
}

func TestFixedRelayBothTransportsRequireEveryHop(t *testing.T) {
	entry, hops, exit := fixedRelayPair(t, 2)
	f, a, b, x := manager(t, Options{}), manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
	apply(t, x, exit)
	apply(t, b, hops[1])
	apply(t, a, hops[0])
	apply(t, f, entry)
	ping(t, endpoint(entry), 1500)
	for _, m := range []*Manager{a, b, x} {
		waitFor(t, func() bool {
			stats := m.Stats()
			return len(stats) == 1 && stats[0].RX > 3000 && stats[0].TX > 3000
		}, time.Second)
	}
	if len(f.ExitStatus()) != 0 {
		t.Fatal("unexpected exit selection on fixed route")
	}
	// The echo, final exit and both relays are directly reachable on
	// loopback. Removing any one must still block both protocols.
	for i, m := range []*Manager{a, b, x} {
		apply(t, m)
		for _, network := range []string{"tcp", "udp"} {
			requireTargetBlocked(t, dial(t, network, endpoint(entry)))
		}
		apply(t, m, []spec.Listener{hops[0], hops[1], exit}[i])
		ping(t, endpoint(entry), 700)
	}
}

func TestFixedRelayRejectsIncompleteChain(t *testing.T) {
	entry, _, _ := fixedRelayPair(t, 2)
	m := manager(t, Options{})
	for _, edit := range []func(*spec.Listener){
		func(l *spec.Listener) { l.RelayChain = nil },
		func(l *spec.Listener) { l.Strategy = "" },
		func(l *spec.Listener) { l.Strategy = "fixed" },
		func(l *spec.Listener) { l.Alternatives = []spec.Tunnel{*l.Tunnel} },
		func(l *spec.Listener) { l.RelayChain[1].RelayID = l.Tunnel.RelayID },
		func(l *spec.Listener) { l.RelayChain[1].CA = "" },
		func(l *spec.Listener) { l.RelayChain[0].Endpoint = endpoint(*l) },
	} {
		v := entry
		v.RelayChain = slices.Clone(entry.RelayChain)
		edit(&v)
		if _, err := m.prepare(v); err == nil {
			t.Fatal("incomplete fixed chain accepted")
		}
	}
}
