package observe

import (
	"context"
	"math"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSpeedBudgets(t *testing.T) {
	for _, tt := range []struct {
		kind         string
		p            *spec.SpeedProfile
		volume, rate int
	}{
		{"tcp-rate", nil, 8 << 20, 12500000},
		{"udp-rate", nil, 1200000, 1200000},
		{"tcp-chain-rate", &spec.SpeedProfile{Mbps: 500, Seconds: 2}, 125000000, 62500000},
		{"udp-chain-rate", &spec.SpeedProfile{Mbps: 1, Seconds: 1}, 124800, 125000},
		{"udp-rate", &spec.SpeedProfile{Mbps: 50, Seconds: 5}, 31249200, 6250000},
	} {
		volume, bps, e := tt.p.Budget(tt.kind)
		if e != nil || volume != tt.volume || bps != tt.rate {
			t.Errorf("%s volume=%d bps=%d err=%v", tt.kind, volume, bps, e)
		}
	}
	for _, p := range []spec.SpeedProfile{{}, {Mbps: 1, Seconds: 31}, {Mbps: 0.9, Seconds: 2}, {Mbps: 10.01, Seconds: 2}, {Mbps: math.NaN(), Seconds: 2}, {Mbps: 501, Seconds: 1}, {Mbps: 500, Seconds: 3}} {
		if _, _, err := p.Budget("tcp-rate"); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
	if _, _, err := (&spec.SpeedProfile{Mbps: 50.1, Seconds: 1}).Budget("udp-rate"); err == nil {
		t.Fatal("accepted UDP over budget")
	}
}

func TestSpeedAuthorizedBranches(t *testing.T) {
	t.Setenv("HOPAXIS_OBSERVE_PORT", "31000")
	x := spec.Tunnel{RelayID: "x", Endpoint: "127.0.0.1:20001"}
	y := spec.Tunnel{RelayID: "y", Endpoint: "127.0.0.1:20002"}
	m := spec.Tunnel{RelayID: "m", Endpoint: "127.0.0.1:20003"}
	b := spec.Tunnel{RelayID: "b", Endpoint: "127.0.0.1:20004"}
	l := spec.Listener{ID: "entry", NodeID: "a", Role: "entry", Driver: "gost", Strategy: "failover", Tunnel: &x, Alternatives: []spec.Tunnel{y}}
	c := spec.ProbeCommand{ID: "id", ListenerID: l.ID, Endpoint: y.Endpoint, Port: 31000, Kind: "tcp-rate", Speed: &spec.SpeedBinding{Operation: "op", Generation: 2, NextListener: y.RelayID}}
	check := func(want bool) {
		t.Helper()
		_, err := match(c, l.NodeID, []spec.Listener{l})
		if (err == nil) != want {
			t.Fatalf("expected allowed=%t, got %v for %+v", want, err, c)
		}
	}
	check(true)
	c.Speed.NextListener = "x"
	check(false)
	c.Speed.NextListener = "y"
	l.RelayChain = []spec.Tunnel{m}
	l.RelayPaths = []spec.RelayPath{{RelayChain: []spec.Tunnel{b}, Exits: []spec.Tunnel{x, y}}}
	check(false)
	c.Endpoint, c.Speed.NextListener = b.Endpoint, b.RelayID
	check(true)
	c.Endpoint, c.Speed.NextListener = y.Endpoint, y.RelayID
	l = spec.Listener{ID: "entry", NodeID: "a", Role: "transit", Allow: []string{"127.0.0.1/32"}, Tunnel: &spec.Tunnel{Protocol: "tcp", Targets: []string{y.Endpoint}}}
	check(false) // A terminal exit cannot probe a business destination.
	l.RelayHop = true
	check(true)
	c.Kind, c.Receive, c.Peer, c.NextPort, c.NextSecret = "tcp-chain-rate", true, "127.0.0.1", 32000, strings.Repeat("k", 32)
	check(true)
	c.Peer = "127.0.0.2"
	check(false)
	c.Peer = "127.0.0.1"
	l.Port = 31000
	check(false)
	l.Port = 20005
	l.WireGuard = "site"
	check(false)
	l.WireGuard = ""
	l.Strategy = "reverse-exit"
	check(false)
}

func TestSpeedLiveLoopback(t *testing.T) { speedLoopback(t, 1) }

func TestSpeedLongLoopback(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_LONG_SPEED") != "1" {
		t.Skip("set HOPAXIS_TEST_LONG_SPEED=1 for two 60-second loopback tests")
	}
	speedLoopback(t, 30)
}

func speedLoopback(t *testing.T, seconds int) {
	for _, kind := range []string{"tcp-rate", "udp-rate"} {
		t.Run(kind, func(t *testing.T) {
			var port int
			if kind == "udp-rate" {
				ln, e := net.ListenPacket("udp4", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				port = ln.LocalAddr().(*net.UDPAddr).Port
				ln.Close()
			} else {
				ln, e := net.Listen("tcp4", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				port = ln.Addr().(*net.TCPAddr).Port
				ln.Close()
			}
			t.Setenv("HOPAXIS_OBSERVE_PORT", strconv.Itoa(port))
			life := time.Duration(2*seconds+10) * time.Second
			ctx, cancel := context.WithTimeout(t.Context(), life)
			defer cancel()
			p := &spec.SpeedProfile{Mbps: 6.1, Seconds: seconds}
			volume, _, _ := p.Budget(kind)
			cmd := spec.ProbeCommand{ID: "dst", ListenerID: "dest", Kind: kind, Port: port, Receive: true, Peer: "127.0.0.1", Secret: strings.Repeat("a", 40), Expires: time.Now().Add(life), Speed: &spec.SpeedBinding{Generation: 1, Operation: "op", Profile: p}}
			dst := spec.Listener{ID: "dest", NodeID: "y", Role: "transit", Bind: "127.0.0.1", Allow: []string{"127.0.0.1/32"}}
			start := func(c spec.ProbeCommand, l spec.Listener) <-chan spec.ProbeResult {
				results := make(chan spec.ProbeResult, spec.MaxSpeedSamples+4)
				go func() {
					defer close(results)
					Run(ctx, c, l.NodeID, []spec.Listener{l}, func(x spec.ProbeResult) { results <- x })
				}()
				return results
			}
			up := start(cmd, dst)
			if ready := <-up; ready.Status != "ready" {
				t.Fatal(ready)
			}
			source := spec.Listener{ID: "src", NodeID: "a", Role: "entry", Target: "127.0.0.1:20001"}
			cmd.ID, cmd.ListenerID, cmd.Receive, cmd.Peer, cmd.Endpoint = "sender", source.ID, false, "", source.Target
			cmd.Speed = &spec.SpeedBinding{Generation: 2, Operation: "op2", Profile: p, NextListener: "dest"}
			down := start(cmd, source)
			check := func(ch <-chan spec.ProbeResult, upload bool) {
				t.Helper()
				count := 0
				var last []spec.SpeedSample
				done := false
				for r := range ch {
					v := r.Download
					if upload {
						v = r.Upload
					}
					if r.Status == "failed" || v == nil || len(v.Samples) < len(last) || !slices.Equal(last, v.Samples[:len(last)]) {
						t.Fatalf("invalid result %+v", r)
					}
					last = slices.Clone(v.Samples)
					if len(last) == 0 || last[len(last)-1].Bytes != v.Bytes || v.Bytes <= 0 || v.Bytes > int64(volume) {
						t.Fatal(v)
					}
					if r.Status == "done" {
						done = true
						if seconds > 5 && (len(last) < seconds*2 || v.Seconds < float64(seconds)-1) {
							t.Fatal("incomplete long direction", len(last), v.Seconds)
						}
						if len(last) < 3 || v.Mbps <= 0 || v.Jitter < 0 || v.Loss >= 100 || (kind == "tcp-rate" && v.Bytes != int64(volume)) {
							t.Fatal(v)
						}
						t.Logf("%s upload=%v, %.2f Mbit/s, %d/%d B, %d samples, %d live reports", kind, upload, v.Mbps, v.Bytes, volume, len(last), count)
					} else if r.Status == "running" {
						count++
					}
				}
				if !done || count < 2 {
					t.Fatalf("missing live or final reports: %d", count)
				}
			}
			check(up, true)
			check(down, false)
		})
	}
}

func TestSpeedUDPCountsAuthenticatedDistinctPackets(t *testing.T) {
	// Exercise loss and reordering entirely on two private loopback sockets.
	listen := func() net.PacketConn {
		t.Helper()
		pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pc.Close() })
		return pc
	}
	receiver, sender := listen(), listen()
	meter := &speedMeter{volume: 4 * packetSize, perSecond: 1200000}
	in := datagrams{conn: receiver, peer: sender.LocalAddr(), meter: meter, key: strings.Repeat("a", 32)}
	out := datagrams{conn: sender, peer: receiver.LocalAddr(), meter: meter, key: strings.Repeat("b", 32)}
	// Wrong grant, duplicate, out-of-budget, opposite direction, reordered.
	if err := out.write('u', 0, 0); err != nil {
		t.Fatal(err)
	}
	out.key = in.key
	for _, seq := range []int{2, 2, 4, 1} {
		if err := out.write('u', seq, time.Duration(seq)*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	if err := out.write('d', 3, 3*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	v, err := in.transfer(t.Context(), 'u', nil)
	if err != nil || v.Bytes != 2*packetSize || v.Loss != 50 || v.Jitter < 0 || math.IsNaN(v.Jitter) {
		t.Fatal(v, err)
	}
}
