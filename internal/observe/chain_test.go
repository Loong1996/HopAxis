package observe

import (
	"context"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDedicatedThreeNodePath(t *testing.T) {
	for _, kind := range []string{"tcp-chain-rate", "udp-chain-rate"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 13*time.Second)
			defer cancel()
			var ports []int
			var sockets []net.Listener
			for range 2 {
				ln, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				sockets = append(sockets, ln)
				ports = append(ports, ln.Addr().(*net.TCPAddr).Port)
			}
			// Release the ephemeral test ports before starting the actual receivers.
			for _, ln := range sockets {
				ln.Close()
			}
			start := func(c spec.ProbeCommand, l spec.Listener) func() spec.ProbeResult {
				out := make(chan spec.ProbeResult, 3)
				go Run(ctx, c, l.NodeID, []spec.Listener{l}, func(x spec.ProbeResult) { out <- x })
				return func() spec.ProbeResult {
					select {
					case result := <-out:
						return result
					case <-ctx.Done():
						t.Fatal(ctx.Err())
						return spec.ProbeResult{}
					}
				}
			}
			grant := strings.Repeat("a", 32)
			other := strings.Repeat("b", 32)
			x := spec.Listener{NodeID: "ix2", ID: "exit", Role: "transit", Bind: "127.0.0.1", Allow: []string{"127.0.0.1/32"}, Target: "127.0.0.1:20001"}
			receiver := spec.ProbeCommand{Kind: kind, Receive: true, Peer: "127.0.0.1", Port: ports[1], ListenerID: x.ID, Secret: grant, ID: "x"}
			t.Setenv("HOPAXIS_OBSERVE_PORT", strconv.Itoa(receiver.Port))
			finish := start(receiver, x)
			if r := finish(); r.Status != "ready" {
				t.Fatal(r)
			}
			x.ID, x.NodeID = "relay", "ix1"
			middle := spec.ProbeCommand{ID: "m", Kind: kind, ListenerID: x.ID, Receive: true, Peer: "127.0.0.1", Port: ports[0], Secret: other, NextPort: ports[1], Endpoint: "127.0.0.1:7777", NextSecret: grant}
			t.Setenv("HOPAXIS_OBSERVE_PORT", strconv.Itoa(middle.Port))
			if _, e := match(middle, x.NodeID, []spec.Listener{x}); e == nil {
				t.Fatal("relayed outside current assignment")
			}
			middle.Endpoint = x.Target
			relay := start(middle, x)
			if r := relay(); r.Status != "ready" {
				t.Fatal(r)
			}
			origin := spec.Listener{NodeID: "edge", ID: "entry", Role: "entry", Target: "127.0.0.1:20000"}
			source := start(spec.ProbeCommand{ID: "s", Kind: kind, ListenerID: origin.ID, Endpoint: origin.Target, Port: ports[0], Secret: other}, origin)
			a, b, c := source(), relay(), finish()
			if a.Status != "done" || b.Status != "done" || c.Status != "done" {
				t.Fatalf("source %+v relay %+v exit %+v", a, b, c)
			}
			for _, x := range []*spec.Throughput{a.Download, b.Download, b.Upload, c.Upload} {
				if x == nil || x.Bytes <= 0 || x.Mbps <= 0 {
					t.Fatal(x)
				}
			}
			t.Logf("three-node path %.2f Mbps up, %.2f Mbps down", c.Upload.Mbps, a.Download.Mbps)
		})
	}
}
