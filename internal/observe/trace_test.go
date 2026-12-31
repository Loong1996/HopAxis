package observe

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestTraceLocalGrants(t *testing.T) {
	c := spec.ProbeCommand{ID: "job", Kind: "mtr", ListenerID: "src", Endpoint: "10.1.0.2:1234", Trace: &spec.TraceBinding{Generation: 1, Operation: "op", Node: "ix", Listener: "dst"}}
	l := spec.Listener{ID: "src", NodeID: "a", Role: "entry", Target: c.Endpoint}
	a := spec.Assignment{Operation: "op", Generation: 1, Listeners: []spec.Listener{l}}
	check := func(ok bool) {
		t.Helper()
		_, err := traceTarget(c, "a", a)
		if (err == nil) != ok {
			t.Fatalf("%+v %v", c, err)
		}
	}
	for _, v := range []string{"", "auto", "1"} {
		t.Setenv("HOPAXIS_OBSERVE_TRACE", v)
		check(true)
	}
	for _, v := range []string{"0", "off", "false", "typo", "other@ix@" + c.Endpoint} {
		t.Setenv("HOPAXIS_OBSERVE_TRACE", v)
		check(false)
	}
	t.Setenv("HOPAXIS_OBSERVE_TRACE", "src@ix@"+c.Endpoint)
	check(true)
	a.Generation++
	check(false)
	a.Generation--
	c.Kind = "sh"
	check(false)
	c.Kind = "traceroute"
	c.Peer = "-n"
	check(false)
	c.Peer = ""
	a.Listeners[0].WireGuard = "site"
	check(false)
	if _, err := match(c, "a", a.Listeners); err == nil {
		t.Fatal("WG")
	}
	a.Listeners[0] = l
	a.Listeners[0].Target = "other.test:443"
	check(false)
	a.Listeners[0].Strategy = "chain-failover"
	a.Listeners[0].RelayChain = []spec.Tunnel{{RelayID: "dst", Endpoint: c.Endpoint}}
	check(true)
	a.Listeners[0].RelayChain[0].Endpoint = "other.test:443"
	a.Listeners[0].Tunnel = &spec.Tunnel{Endpoint: c.Endpoint, RelayID: "dst"}
	check(false)
}
func TestTraceBounds(t *testing.T) {
	var b traceOutput
	if _, e := b.Write(make([]byte, spec.TraceOutputLimit)); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Write([]byte("more")); e == nil || !b.overflow || b.Len() != spec.TraceOutputLimit {
		t.Fatal("overflow")
	}
	var r TraceRunner
	now := time.Now()
	if !r.reserve(now) || r.reserve(now.Add(59*time.Second)) || !r.reserve(now.Add(time.Minute)) {
		t.Fatal("rate limit")
	}
	ip := netip.MustParseAddr("127.0.0.1")
	if !slices.Equal(traceArgs("traceroute", netip.IPv6Loopback()), []string{"-6", "-n", "-q", "1", "-w", "1", "-m", "12", "::1"}) {
		t.Fatal("traceroute arguments")
	}
	if !slices.Equal(traceArgs("mtr", ip), []string{"-4", "-n", "-r", "-c", "3", "-m", "12", "127.0.0.1"}) || traceArgs("other", ip) != nil {
		t.Fatal("arguments")
	}
}
