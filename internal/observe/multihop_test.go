package observe

import (
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestMultihopProbeOnlyVisitsAuthorizedNeighbors(t *testing.T) {
	t.Setenv("HOPAXIS_OBSERVE_PORT", "30001")
	check := func(l spec.Listener, cmd spec.ProbeCommand, want bool) {
		t.Helper()
		cmd.ListenerID = l.ID
		_, err := match(cmd, l.NodeID, []spec.Listener{l})
		if (err == nil) != want {
			t.Fatalf("listener %s to %q, wanted authorized=%t, got %v", l.ID, cmd.Endpoint, want, err)
		}
	}
	entry := spec.Listener{
		ID: "entry", NodeID: "A", Role: "entry", Target: "127.0.0.1:40001",
		RelayChain: []spec.Tunnel{{Endpoint: "127.0.0.1:20001"}, {Endpoint: "127.0.0.1:20002"}},
		Tunnel:     &spec.Tunnel{Endpoint: "127.0.0.1:20003"},
	}
	for _, ep := range []string{entry.RelayChain[0].Endpoint, entry.RelayChain[1].Endpoint, entry.Tunnel.Endpoint, entry.Target} {
		check(entry, spec.ProbeCommand{Kind: "tcp", Endpoint: ep}, ep == entry.RelayChain[0].Endpoint)
	}
	hop := spec.Listener{
		ID: "hop", NodeID: "B", Role: "transit", RelayHop: true, Allow: []string{"127.0.0.1/32"},
		Tunnel: &spec.Tunnel{Protocol: "tcp", Targets: []string{entry.RelayChain[1].Endpoint}},
	}
	cmd := spec.ProbeCommand{
		Kind: "tcp-chain-rate", Receive: true, Peer: "127.0.0.1", Port: 30001,
		Endpoint: hop.Tunnel.Targets[0], NextPort: 30002, NextSecret: strings.Repeat("k", 32),
	}
	check(hop, cmd, true)
	cmd.Endpoint = entry.Tunnel.Endpoint
	check(hop, cmd, false)
	cmd.Endpoint, cmd.Peer = hop.Tunnel.Targets[0], "127.0.0.2"
	check(hop, cmd, false)
	cmd.Peer, hop.RelayHop = "127.0.0.1", false
	check(hop, cmd, false)
}
