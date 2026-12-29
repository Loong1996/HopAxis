package driver

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestExclusionUpdateOnLivePolicy(t *testing.T) {
	entry, a := tunnelPair(t, "both")
	other, b := tunnelPair(t, "both")
	a.ID = "primary"
	b.ID = "backup"
	b.Tunnel.Targets = a.Tunnel.Targets
	entry.Tunnel.RelayID = a.ID
	other.Tunnel.RelayID = b.ID
	entry.Strategy = "failover"
	entry.Alternatives = []spec.Tunnel{*other.Tunnel}
	x, y, z := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
	apply(t, y, a)
	apply(t, z, b)
	apply(t, x, entry)
	check := func(want int) {
		t.Helper()
		ping(t, endpoint(entry), 128)
		if state := x.ExitStatus(); len(state) != 1 || state[0].Branch != want {
			t.Fatal("wrong branch", state)
		}
	}
	check(0)
	conn := dial(t, "tcp", endpoint(entry))
	defer conn.Close()
	if err := roundtrip(conn, []byte("live")); err != nil {
		t.Fatal(err)
	}
	x.SetBlockedRelays([]string{"primary"})
	check(1)
	x.SetBlockedRelays([]string{"primary", "backup"})
	if err := roundtrip(conn, []byte("alive")); err != nil {
		t.Fatal("excluded an active stream", err)
	}
	c := dial(t, "tcp", endpoint(entry))
	defer c.Close()
	if err := roundtrip(c, []byte("no bypass")); err == nil {
		t.Fatal("bypassed excluded set")
	}
	x.SetBlockedRelays(nil)
	check(0)
}
