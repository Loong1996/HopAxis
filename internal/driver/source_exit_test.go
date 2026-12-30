package driver

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestSourceExitEndToEnd(t *testing.T) {
	for _, mode := range []string{"random", "ip_hash"} {
		t.Run(mode, func(t *testing.T) {
			entry, x := tunnelPair(t, "both")
			second, y := tunnelPair(t, "both")
			x.ID = "exit-A"
			y.ID = "exit-B"
			y.Tunnel.Targets = x.Tunnel.Targets
			entry.Tunnel.RelayID = x.ID
			second.Tunnel.RelayID = y.ID
			entry.Strategy = mode
			entry.Alternatives = []spec.Tunnel{*second.Tunnel}
			in, a, b := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
			apply(t, a, x)
			apply(t, b, y)
			apply(t, in, entry)
			live := dial(t, "tcp", endpoint(entry))
			defer live.Close()
			if err := roundtrip(live, []byte("start")); err != nil {
				t.Fatal(err)
			}
			index := func() int { return in.ExitStatus()[0].Branch }
			first := index()
			counts := [2]int{}
			for i := 0; i < 24; i++ {
				ping(t, endpoint(entry), 100+i)
				counts[index()]++
				if mode == "ip_hash" && index() != first {
					t.Fatal("port or transport changed the exit")
				}
			}
			if mode == "random" && (counts[0] == 0 || counts[1] == 0) {
				t.Fatal("no distribution", counts)
			}
			t.Log("confirmed TCP and UDP, successful UDP branch samples", counts)
			ids := []string{x.ID, y.ID}
			in.SetBlockedRelays([]string{ids[first]})
			ping(t, endpoint(entry), 210)
			if index() == first {
				t.Fatal("chose an excluded relay")
			}
			if err := roundtrip(live, []byte("kept")); err != nil {
				t.Fatal(err)
			}
			in.SetBlockedRelays(ids)
			blocked := dial(t, "tcp", endpoint(entry))
			defer blocked.Close()
			if roundtrip(blocked, []byte("must not bypass")) == nil {
				t.Fatal("mandatory exit bypassed")
			}
			in.SetBlockedRelays(nil)
			if mode == "ip_hash" {
				ping(t, endpoint(entry), 222)
				if index() != first {
					t.Fatal("did not recover original exit")
				}
				apply(t, []*Manager{a, b}[first])
				c := dial(t, "tcp", endpoint(entry))
				defer c.Close()
				if err := roundtrip(c, []byte("fallback")); err != nil {
					t.Fatal(err)
				}
				if index() == first || !in.ExitStatus()[0].Retried {
					t.Fatal("missing retry reason")
				}
			}
		})
	}
}
func TestSourceExitAddressAndRecovery(t *testing.T) {
	c := &config{Listener: spec.Listener{Strategy: "chain-backup-ip_hash", Tunnel: &spec.Tunnel{RelayID: "a"}}}
	for _, id := range []string{"b", "c"} {
		c.additional = append(c.additional, &config{Listener: spec.Listener{Tunnel: &spec.Tunnel{RelayID: id}}})
	}
	s := newExitSet(c)
	now := time.Now()
	addr := netip.MustParseAddr("192.0.2.1")
	primary := s.order("tcp", now, addr)
	if !slices.Equal(primary, s.order("udp", now, netip.MustParseAddr("::ffff:192.0.2.1"))) {
		t.Fatal("mapped IP diverged")
	}
	s.record("tcp", primary[0], time.Second, false, now)
	if s.order("tcp", now, addr)[0] != primary[1] || !slices.Equal(primary, s.order("tcp", now.Add(6*time.Second), addr)) {
		t.Fatal("recovery ranking")
	}
	first := s.order("tcp", now, netip.MustParseAddr("2001:db8::10"))
	if len(first) != 3 || len(s.order("tcp", now)) != 0 {
		t.Fatal("IPv6 identity handling")
	}
}
