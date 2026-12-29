package driver

import (
	"crypto/rand"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The first intermediate remains mandatory. Only the second may be
// replaced. Every peer and target also happens to be directly reachable.
func backupRelayPair(t *testing.T) (spec.Listener, []spec.Listener, []spec.Listener) {
	t.Helper()
	entry, hops, exits := multihopPair(t, 2)
	client, backup := tunnelPair(t, "tcp")
	backup.RelayHop, backup.ID = true, "standby-hop"
	client.Tunnel.RelayID, backup.Tunnel.RelayID = backup.ID, backup.ID
	backup.Tunnel.Targets = []string{endpoint(exits[0]), endpoint(exits[1])}
	hops[0].Tunnel.Targets = append(hops[0].Tunnel.Targets, endpoint(backup))
	entry.Strategy = "chain-backup-round_robin"
	entry.RelayPaths = []spec.RelayPath{{
		RelayChain: []spec.Tunnel{entry.RelayChain[0], *client.Tunnel},
		Exits:      []spec.Tunnel{*entry.Tunnel, entry.Alternatives[0]},
	}}
	return entry, append(hops, backup), exits
}

func TestRelayPathsAndTargetPoolSessions(t *testing.T) {
	entry, hops, exits := backupRelayPair(t)
	entry.Target = taggedTarget(t, 'a')
	entry.Targets = &spec.TargetPool{Strategy: "round_robin", Addresses: []string{entry.Target, taggedTarget(t, 'b')}}
	for _, exit := range exits {
		exit.Tunnel.Targets = slices.Clone(entry.Targets.Addresses)
	}
	m := manager(t, Options{})
	if !slices.Contains(m.Capabilities(), "gost-chain-v2") {
		t.Fatal("missing relay path capability")
	}
	apply(t, m, entry)
	first, primary, backup := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
	apply(t, first, hops[0])
	apply(t, primary, hops[1])
	apply(t, backup, hops[2])
	x, y := manager(t, Options{}), manager(t, Options{})
	apply(t, x, exits[0])
	apply(t, y, exits[1])
	probe := func(want byte, branch, path int) {
		t.Helper()
		for _, network := range []string{"tcp", "udp"} {
			c := dial(t, network, endpoint(entry))
			targetReply(t, c, want)
			targetReply(t, c, want)
			c.Close()
			if st := m.ExitStatus(); len(st) != 1 || st[0].Branch != branch || st[0].RelayPath != path {
				t.Fatalf("unexpected %s path %+v, want branch=%d path=%d", network, st, branch, path)
			}
		}
	}
	probe('a', 0, 0)
	if backup.Stats()[0].RX != 0 || y.Stats()[0].RX != 0 {
		t.Fatal("standby received unsolicited traffic")
	}
	apply(t, primary)
	probe('b', 1, 1)
	if backup.Stats()[0].RX == 0 || y.Stats()[0].RX == 0 {
		t.Fatal("lost standby hop or exit")
	}
	// Exit dispatch applies to the same ordered exits on every relay path.
	m.SetBlockedRelays([]string{exits[0].ID})
	probe('a', 1, 1)
	m.SetBlockedRelays([]string{exits[0].ID, exits[1].ID})
	requireTargetBlocked(t, dial(t, "tcp", endpoint(entry)))
	requireTargetBlocked(t, dial(t, "udp", endpoint(entry)))
	m.SetBlockedRelays(nil)
	apply(t, primary, hops[1])
	apply(t, first)
	for _, network := range []string{"tcp", "udp"} {
		requireTargetBlocked(t, dial(t, network, endpoint(entry)))
	}
	apply(t, first, hops[0])
	// Keep a live connection on the selected path. New sessions prefer
	// the restored primary. Existing ones retain their target and relay.
	apply(t, primary)
	held := dial(t, "tcp", endpoint(entry))
	defer held.Close()
	targetReply(t, held, 'b')
	apply(t, primary, hops[1])
	fresh := dial(t, "tcp", endpoint(entry))
	defer fresh.Close()
	targetReply(t, fresh, 'a')
	if st := m.ExitStatus(); st[0].RelayPath != 0 {
		t.Fatal("restored primary was skipped", st)
	}
	targetReply(t, held, 'b')
	apply(t, backup)
	requireTargetBlocked(t, held)
	targetReply(t, fresh, 'a')
}

func TestRelayPathsNoImplicitOrPartialFallback(t *testing.T) {
	entry, hops, _ := backupRelayPair(t)
	m := manager(t, Options{})
	for i, edit := range []func(*spec.Listener){
		func(v *spec.Listener) { v.Strategy = "chain-round_robin" },
		func(v *spec.Listener) { v.Strategy = "chain-backup-fixed" },
		func(v *spec.Listener) { v.Strategy = "backup-round_robin" },
		func(v *spec.Listener) { v.RelayPaths = nil },
		func(v *spec.Listener) { v.RelayPaths = make([]spec.RelayPath, spec.MaxRelayPaths) },
		func(v *spec.Listener) { v.RelayPaths[0].RelayChain = v.RelayPaths[0].RelayChain[1:] },
		func(v *spec.Listener) { v.RelayPaths[0].RelayChain = v.RelayChain },
		func(v *spec.Listener) { v.RelayPaths[0].RelayChain[0].RelayID = "unknown" },
		func(v *spec.Listener) { v.RelayPaths[0].RelayChain[0].CA = v.RelayChain[1].CA },
		func(v *spec.Listener) { v.RelayPaths[0].RelayChain[1].Key = hops[2].Tunnel.Key },
		func(v *spec.Listener) { v.RelayPaths[0].RelayChain[1].Endpoint = v.RelayChain[1].Endpoint },
		func(v *spec.Listener) { v.RelayPaths[0].RelayChain[1].RelayID = v.Alternatives[0].RelayID },
		func(v *spec.Listener) { v.RelayPaths[0].Exits = v.RelayPaths[0].Exits[1:] },
		func(v *spec.Listener) { v.RelayPaths[0].Exits[0].RelayID = "other" },
		func(v *spec.Listener) { v.RelayPaths[0].Exits[1].Password = rand.Text() },
		func(v *spec.Listener) { v.RelayPaths[0].Exits[1].Endpoint = "" },
		func(v *spec.Listener) { v.RelayPaths[0].Exits[0].Targets = []string{entry.Target} },
		func(v *spec.Listener) { v.RelayPaths[0].Exits[1].Protocol = "udp" },
		func(v *spec.Listener) { v.RelayPaths[0].Exits[1].CA = "" },
	} {
		v := entry
		v.RelayPaths = []spec.RelayPath{{RelayChain: slices.Clone(entry.RelayPaths[0].RelayChain), Exits: slices.Clone(entry.RelayPaths[0].Exits)}}
		edit(&v)
		if _, err := m.prepare(v); err == nil {
			t.Fatalf("accepted malformed standby path %d", i)
		}
	}
	cfg, err := m.prepare(entry)
	if err != nil {
		t.Fatal(err)
	}
	entry.RelayPaths[0].Exits[1].Password = "changed"
	entry.RelayPaths[0].RelayChain[1].Endpoint = "changed"
	if cfg.RelayPaths[0].Exits[1].Password == "changed" || cfg.additional[0].relayBackups[0].relayChain[1].Tunnel.Endpoint == "changed" {
		t.Fatal("driver retained mutable request data")
	}
}

func TestRelayPathsExitRejectionDoesNotReplayThroughBackup(t *testing.T) {
	entry, hops, exits := backupRelayPair(t)
	entry.Strategy = "chain-backup-fixed"
	entry.Alternatives = nil
	entry.RelayPaths[0].Exits = entry.RelayPaths[0].Exits[:1]
	allowed := taggedTarget(t, 'y')
	entry.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{entry.Target, allowed}}
	exits[0].Tunnel.Targets = []string{allowed}
	node, backup := manager(t, Options{}), manager(t, Options{})
	apply(t, backup, hops[2])
	apply(t, node, entry, hops[0], hops[1], exits[0])
	for _, network := range []string{"tcp", "udp"} {
		conn := dial(t, network, endpoint(entry))
		targetReply(t, conn, 'y')
		conn.Close()
	}
	if backup.Stats()[0].RX != 0 {
		t.Fatal("retried an explicit exit denial on another intermediate")
	}
}
