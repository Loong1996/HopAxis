package observe

import (
	"context"
	"net"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func datagramFixture(t *testing.T, network, ip string) (spec.Assignment, spec.ProbeCommand, spec.Assignment, spec.ProbeCommand) {
	t.Helper()
	l, e := net.ListenPacket(network, net.JoinHostPort(ip, "0"))
	if e != nil {
		if network == "udp6" {
			t.Skip(e)
		}
		t.Fatal(e)
	}
	port := l.LocalAddr().(*net.UDPAddr).Port
	l.Close()
	t.Setenv("HOPAXIS_OBSERVE_PORT", strconv.Itoa(port))
	endpoint := net.JoinHostPort(ip, "22123")
	gen := int64(8)
	expires := time.Now().Add(20 * time.Second)
	secret := strings.Repeat("t", 48)
	out := spec.Assignment{Operation: "send", Generation: gen, Listeners: []spec.Listener{{ID: "tx", NodeID: "a", Role: "entry", Driver: "native", Protocol: "udp", Target: endpoint}}}
	sender := spec.ProbeCommand{ID: "one", Kind: spec.DatagramKind, Secret: secret, Endpoint: endpoint, Port: port, ListenerID: "tx", Expires: expires, Datagram: &spec.DatagramBinding{Operation: "send", Generation: gen, NextListener: "rx", Family: "ipv4"}}
	bits := "/32"
	if network == "udp6" {
		sender.Datagram.Family = "ipv6"
		bits = "/128"
	}
	in := spec.Assignment{Operation: "recv", Generation: gen, Listeners: []spec.Listener{{ID: "rx", NodeID: "b", Role: "transit", Driver: "native", Protocol: "udp", Bind: ip, Port: 22123, Allow: []string{ip + bits}}}}
	receiver := spec.ProbeCommand{ID: "two", Kind: spec.DatagramKind, Receive: true, ListenerID: "rx", Secret: secret, Port: port, Peer: ip, Expires: expires, Datagram: &spec.DatagramBinding{Generation: gen, Operation: "recv"}}
	return out, sender, in, receiver
}

func TestDatagramDualStackAndExpiry(t *testing.T) {
	for network, host := range map[string]string{"udp4": "127.0.0.1", "udp6": "::1"} {
		t.Run(network, func(t *testing.T) {
			out, tx, in, rx := datagramFixture(t, network, host)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			replies := make(chan spec.ProbeResult, 2)
			go RunDatagram(ctx, rx, "b", in, func(v spec.ProbeResult) { replies <- v })
			if r := <-replies; r.Status != "ready" {
				t.Fatal(r)
			}
			// A packet for another task and an unsolicited response must both be ignored.
			c, e := net.Dial(network, net.JoinHostPort(host, strconv.Itoa(rx.Port)))
			if e != nil {
				t.Fatal(e)
			}
			c.Write(checkPacket("wrong-key", 'Q', 0, 0))
			c.Write(checkPacket(rx.Secret, 'R', 0, 0))
			c.SetReadDeadline(time.Now().Add(60 * time.Millisecond))
			if _, e = c.Read(make([]byte, 256)); !timeoutError(e) {
				t.Fatal("unexpected reply to unauthenticated packet", e)
			}
			c.Close()
			var send spec.ProbeResult
			RunDatagram(ctx, tx, "a", out, func(r spec.ProbeResult) { send = r })
			for _, v := range []spec.ProbeResult{send, <-replies} {
				m := v.Datagram
				if v.Status != "done" || m == nil || m.Verdict != "reply" || m.Sent != spec.DatagramCount || m.Received != m.Sent || m.Jitter < 0 {
					t.Fatal(v, m)
				}
			}
			if send.Datagram.RTT <= 0 {
				t.Fatal("missing RTT")
			}
			rebind, e := net.ListenPacket(network, net.JoinHostPort(host, strconv.Itoa(rx.Port)))
			if e != nil {
				t.Fatal(e)
			}
			rebind.Close()
		})
	}
}
func TestDatagramBoundaries(t *testing.T) {
	out, tx, in, rx := datagramFixture(t, "udp4", "127.0.0.1")
	check := func(c spec.ProbeCommand, id string, a spec.Assignment, want bool) {
		t.Helper()
		if _, ok := datagramListener(c, id, a); ok != want {
			t.Fatalf("allowed=%t want=%t", ok, want)
		}
	}
	check(tx, "a", out, true)
	check(rx, "b", in, true)
	check(rx, "a", in, false)
	bad := tx
	bad.Endpoint = "127.0.0.1:9999"
	check(bad, "a", out, false)
	bad = tx
	bad.Expires = time.Now().Add(-time.Second)
	check(bad, "a", out, false)
	bad = tx
	bad.Speed = &spec.SpeedBinding{}
	check(bad, "a", out, false)
	bad = rx
	bad.Port++
	check(bad, "b", in, false)
	bad = rx
	bad.Peer = "127.0.0.2"
	check(bad, "b", in, false)
	rx.Datagram.ExtraPeers = []string{"127.0.0.2"}
	check(rx, "b", in, false)
	in.Listeners[0].Allow = append(in.Listeners[0].Allow, "127.0.0.2/32")
	check(rx, "b", in, true)
	in.Listeners[0].Port = rx.Port
	check(rx, "b", in, false)
	out.Generation++
	check(tx, "a", out, false)
	out.Generation--
	out.Listeners[0].WireGuard = "private"
	check(tx, "a", out, false)
	out.Listeners[0].WireGuard = ""
	t.Setenv("HOPAXIS_OBSERVE_PORT", "0")
	check(tx, "a", out, false)
}

func TestDatagramDestinationVerdict(t *testing.T) {
	out, tx, _, _ := datagramFixture(t, "udp4", "127.0.0.1")
	ln, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	tx.Datagram.External = true
	tx.Datagram.NextListener = ""
	tx.Datagram.Family = ""
	tx.Secret = ""
	tx.Port = 0
	tx.Endpoint = ln.LocalAddr().String()
	out.Listeners[0].Target = tx.Endpoint
	request := func(verdict string) {
		t.Helper()
		var r spec.ProbeResult
		RunDatagram(t.Context(), tx, "a", out, func(x spec.ProbeResult) { r = x })
		if r.Status != "done" || r.Datagram == nil || r.Datagram.Sent != 1 || r.Datagram.Verdict != verdict {
			t.Fatal(verdict, r, r.Datagram)
		}
	}
	seen := make(chan int, 2)
	go func() {
		ln.SetReadDeadline(time.Now().Add(4 * time.Second))
		for i := range 2 {
			b := make([]byte, 256)
			n, addr, e := ln.ReadFrom(b)
			if e != nil {
				seen <- -1
				return
			}
			seen <- n
			if i == 0 {
				ln.WriteTo([]byte("ok"), addr)
			}
		}
	}()
	request("reply")
	request("silent")
	if <-seen != 0 || <-seen != 0 {
		t.Fatal("target received a nonempty payload")
	}
	ln.Close()
	if runtime.GOOS == "linux" {
		request("refused")
	}
	out.Listeners[0].SelfTargets = &spec.SelfDialPolicy{}
	if _, ok := datagramListener(tx, "a", out); ok {
		t.Fatal("self-managed destination bypass")
	}
	out.Listeners[0].SelfTargets = nil
	out.Listeners[0].Protocol = "tcp"
	if _, ok := datagramListener(tx, "a", out); ok {
		t.Fatal("TCP-only service accepted a UDP check")
	}
}

func TestDatagramLossJitterAndDuplicates(t *testing.T) {
	var a arrivals
	var m spec.DatagramMeasurement
	for _, item := range []struct {
		index int
		at    int
		want  bool
	}{{0, 1, true}, {0, 20, false}, {2, 109, true}, {3, 155, true}, {1, 160, true}} {
		b := checkPacket("fixture", 'R', item.index, time.Duration(item.index*50)*time.Millisecond)
		if a.add(b, time.Duration(item.at)*time.Millisecond, &m) != item.want {
			t.Fatal(item)
		}
	}
	if m.Received != 4 || m.Jitter != 6 {
		t.Fatal(m)
	}
}
