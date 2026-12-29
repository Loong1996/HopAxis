package driver

import (
	"context"
	"crypto/rand"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestExplicitExitStrategies(t *testing.T) {
	for _, strategy := range []string{"failover", "round_robin", "latency"} {
		t.Run(strategy, func(t *testing.T) {
			entry, primary := tunnelPair(t, "both")
			alt, backup := tunnelPair(t, "both")
			primary.ID = "primary"
			backup.ID = "backup"
			backup.Tunnel.Targets = primary.Tunnel.Targets
			entry.Tunnel.RelayID = primary.ID
			alt.Tunnel.RelayID = backup.ID
			entry.Alternatives = []spec.Tunnel{*alt.Tunnel}
			entry.Strategy = strategy
			f, x, y := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
			apply(t, x, primary)
			apply(t, y, backup)
			apply(t, f, entry)
			check := func(index int) {
				t.Helper()
				status := f.ExitStatus()
				if len(status) != 1 || status[0].Branch != index {
					t.Fatalf("expected index %d got %+v", index, status)
				}
			}
			check(-1)
			ping(t, endpoint(entry), 150)
			check(0)
			ping(t, endpoint(entry), 150)
			if strategy == "failover" {
				check(0)
			} else {
				check(1)
			}
			apply(t, x)
			ping(t, endpoint(entry), 123)
			check(1)
			// Never send the user payload directly after losing every authorized
			// exit even though the echo server itself is reachable on this host.
			apply(t, y)
			c := dial(t, "tcp", endpoint(entry))
			defer c.Close()
			if err := roundtrip(c, []byte("no direct fallback")); err == nil {
				t.Fatal("bypassed mandatory exits")
			}
			entry.Strategy = ""
			if err := f.Apply(t.Context(), []spec.Listener{entry}); err == nil {
				t.Fatal("accepted alternatives without opt-in")
			}
		})
	}
}

func TestLatencyRerankAfterRealSamples(t *testing.T) {
	s := newExitSet(&config{Listener: spec.Listener{Strategy: "latency"}, additional: []*config{{}}})
	now := time.Now()
	s.record("tcp", 0, 40*time.Millisecond, true, now)
	s.record("tcp", 1, 5*time.Millisecond, true, now)
	if first := s.order("tcp", now)[0]; first != 1 {
		t.Fatal("did not prefer lower latency")
	}
	s.record("tcp", 1, 0, false, now)
	if first := s.order("tcp", now)[0]; first != 0 {
		t.Fatal("recent failure not deprioritized")
	}
	if first := s.order("tcp", now.Add(6*time.Second))[0]; first != 1 {
		t.Fatal("recovery not considered")
	}
	if first := s.order("tcp", now.Add(50*time.Second))[0]; first != 0 {
		t.Fatal("stale standby sample not revisited")
	}
}

func reversePair(t *testing.T) (spec.Listener, spec.Listener, spec.Listener) {
	t.Helper()
	e, s := tunnelPair(t, "both")
	e.Strategy = "reverse"
	e.Tunnel.RelayID = s.ID
	s.Strategy = "reverse-accept"
	s.Tunnel.RelayID = s.ID
	s.Meter = false
	tnl := *e.Tunnel
	tnl.Targets = []string{e.Target}
	back := spec.Listener{ID: "exit", Driver: "gost", NodeID: "exit-node", Role: "transit", Strategy: "reverse-exit", Target: e.Target, Protocol: e.Protocol, Bind: "0.0.0.0", Tunnel: &tnl, Meter: true}
	return e, s, back
}
func TestReverseTLSAuthorizationAndReconnect(t *testing.T) {
	e, s, b := reversePair(t)
	f, m := manager(t, Options{}), manager(t, Options{})
	if err := f.Apply(t.Context(), []spec.Listener{e}); err == nil {
		t.Fatal("orphaned reverse relay accepted")
	}
	apply(t, f, e, s)
	online := func() bool { x := f.ExitStatus(); return len(x) == 1 && x[0].Connected }
	apply(t, m, b)
	waitFor(t, online, 3*time.Second)
	if len(m.running) != 1 || m.running[b.ID].tcp != nil || m.running[b.ID].udp != nil {
		t.Fatal("connector opened a listening port")
	}
	ping(t, endpoint(e), 735)
	waitFor(t, func() bool { a := m.Stats(); return len(a) == 1 && a[0].RX > 1470 && a[0].TX > 1470 }, time.Second)
	// Connector authorization is dedicated to this one endpoint.
	worker := f.running[e.ID]
	bad := echo(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if stream, err := worker.dialReverse(ctx, "tcp", bad); err == nil {
		stream.Close()
		t.Fatal("relay allowed a foreign target")
	}
	c := dial(t, "tcp", endpoint(e))
	defer c.Close()
	if err := roundtrip(c, []byte("live")); err != nil {
		t.Fatal(err)
	}
	apply(t, m)
	waitFor(t, func() bool { return !online() }, 2*time.Second)
	apply(t, m, b)
	waitFor(t, online, 3*time.Second)
	ping(t, endpoint(e), 735)
	apply(t, f)
	apply(t, f, e, s)
	waitFor(t, online, 5*time.Second)
	ping(t, endpoint(e), 1147)
}

func TestReverseRejectsMismatchedClientAndSource(t *testing.T) {
	e, s, b := reversePair(t)
	f, m := manager(t, Options{}), manager(t, Options{})
	s.Allow = []string{"192.0.2.5/32"}
	apply(t, f, e, s)
	apply(t, m, b)
	invalid := func() {
		t.Helper()
		time.Sleep(250 * time.Millisecond)
		if f.ExitStatus()[0].Connected {
			t.Fatal("unauthorized session accepted")
		}
		conn := dial(t, "tcp", endpoint(e))
		defer conn.Close()
		if err := roundtrip(conn, []byte("blocked")); err == nil {
			t.Fatal("unauthorized traffic")
		}
	}
	invalid()
	apply(t, m)
	s.Allow = []string{"127.0.0.1/32"}
	apply(t, f, e, s)
	b.Tunnel.Password = rand.Text()
	apply(t, m, b)
	invalid()
	b.Tunnel.Password = e.Tunnel.Password
	b.Tunnel.ServerName = "other.test"
	apply(t, m, b)
	invalid()
}

func TestPolicyRejectsTampering(t *testing.T) {
	e, s, b := reversePair(t)
	f := manager(t, Options{})
	bad := func(l spec.Listener) {
		t.Helper()
		if _, err := f.prepare(l); err == nil {
			t.Fatalf("accepted malformed %q", l.Strategy)
		}
	}
	altered := b
	altered.Port = 1234
	bad(altered)
	altered = s
	altered.Role = "entry"
	bad(altered)
	altered = e
	altered.Driver = "native"
	bad(altered)
	altered = e
	altered.Strategy = "unknown"
	bad(altered)
	altered = e
	altered.Strategy = "round_robin"
	bad(altered)
	altered.Alternatives = []spec.Tunnel{*e.Tunnel}
	bad(altered)
	altered.Alternatives[0].RelayID = "new"
	bad(altered)
	altered.Alternatives[0].Endpoint = net.JoinHostPort("localhost", "30001")
	altered.Alternatives[0].CA = strings.Repeat("a", 64)
	bad(altered)
}
