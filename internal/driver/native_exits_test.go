package driver

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func nativeFixture(t *testing.T, strategy string) (spec.Listener, spec.Listener, spec.Listener) {
	t.Helper()
	target := echo(t)
	a, b := rule(t, "main", target), rule(t, "spare", target)
	entry := rule(t, "entry", "")
	entry.Strategy = strategy
	r := &spec.NativeRoute{Checks: map[string]string{}, DialTimeoutMS: 300, RetrySeconds: 1}
	entry.Native = r
	for _, l := range []*spec.Listener{&a, &b} {
		var raw [32]byte
		rand.Read(raw[:])
		key := hex.EncodeToString(raw[:])
		l.Role = "transit"
		l.NodeID = l.ID
		l.Native = &spec.NativeRoute{Checks: map[string]string{l.ID: key}}
		r.Checks[l.ID] = key
		r.Branches = append(r.Branches, spec.ExitBranch{NodeID: l.ID, ListenerID: l.ID, Endpoint: endpoint(*l)})
	}
	return entry, a, b
}

func TestNativeExitsLive(t *testing.T) {
	for _, mode := range []string{"failover", "latency", "round_robin", "ip_hash", "random"} {
		t.Run(mode, func(t *testing.T) {
			entry, a, b := nativeFixture(t, mode)
			front, x, y := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
			apply(t, x, a)
			apply(t, y, b)
			apply(t, front, entry)
			branch := func() int { return front.ExitStatus()[0].Branch }
			ping(t, endpoint(entry), 151)
			primary := branch()
			ping(t, endpoint(entry), 1024)
			if mode == "ip_hash" && primary != branch() || mode == "failover" && (primary != 0 || branch() != 0) || (mode == "round_robin" || mode == "latency") && primary == branch() {
				t.Fatal("selection", mode, primary, branch())
			}
			front.SetBlockedRelays([]string{b.ID})
			live := dial(t, "tcp", endpoint(entry))
			defer live.Close()
			if e := roundtrip(live, []byte("through A")); e != nil || branch() != 0 {
				t.Fatal("primary", branch(), e)
			}
			front.SetBlockedRelays([]string{a.ID})
			ping(t, endpoint(entry), 763)
			if branch() != 1 || roundtrip(live, []byte("still A")) != nil {
				t.Fatal("exclusion did not drain")
			}
			other := dial(t, "tcp", endpoint(entry))
			defer other.Close()
			if e := roundtrip(other, []byte("through B")); e != nil {
				t.Fatal(e)
			}
			front.StopNativeExits([]string{a.ID})
			live.SetReadDeadline(time.Now().Add(time.Second))
			if _, e := live.Read(make([]byte, 1)); e == nil || isTimeout(e) {
				t.Fatal("hard stop did not close A", e)
			}
			if e := roundtrip(other, []byte("still B")); e != nil {
				t.Fatal("unrelated exit lost", e)
			}
			front.SetBlockedRelays([]string{a.ID, b.ID})
			for _, network := range []string{"tcp", "udp"} {
				c := dial(t, network, endpoint(entry))
				c.SetDeadline(time.Now().Add(100 * time.Millisecond))
				if roundtrip(c, []byte("must not reach target")) == nil {
					t.Fatal("bypassed excluded exits")
				}
				c.Close()
			}
			front.SetBlockedRelays(nil)
			ping(t, endpoint(entry), 404)
		})
	}
}

func isTimeout(err error) bool { e, ok := err.(net.Error); return ok && e.Timeout() }

func TestNativeExitsFailureAndRecovery(t *testing.T) {
	for _, stay := range []bool{false, true} {
		entry, a, b := nativeFixture(t, "failover")
		entry.Native.NoFailback = stay
		front, x, y := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
		apply(t, y, b)
		apply(t, front, entry)
		check := func(want int) {
			t.Helper()
			for _, network := range []string{"udp", "tcp"} {
				c := dial(t, network, endpoint(entry))
				if e := roundtrip(c, []byte("exact payload")); e != nil || front.ExitStatus()[0].Branch != want {
					t.Fatal(network, e, front.ExitStatus())
				}
				c.Close()
			}
		}
		check(1)
		apply(t, x, a)
		time.Sleep(1100 * time.Millisecond)
		if stay {
			check(1)
		} else {
			check(0)
		}
		apply(t, y)
		check(0)
	}
}
func TestNativeExitsValidation(t *testing.T) {
	m := manager(t, Options{})
	for _, change := range []func(*spec.Listener){
		func(l *spec.Listener) { l.Strategy = "" },
		func(l *spec.Listener) { l.Driver = "gost" },
		func(l *spec.Listener) { l.Native.Branches[0].Endpoint = endpoint(*l) },
		func(l *spec.Listener) { l.Native.Branches[1] = l.Native.Branches[0] },
		func(l *spec.Listener) { l.Native.Checks["main"] = "" },
		func(l *spec.Listener) { l.Native.Checks["spare"] = strings.Repeat("g", 64) },
		func(l *spec.Listener) { l.Target = "127.0.0.1:8000" },
		func(l *spec.Listener) { l.Transport = &spec.Transport{TLSServerName: "example.org"} },
		func(l *spec.Listener) { l.Native = nil },
	} {
		entry, _, _ := nativeFixture(t, "failover")
		change(&entry)
		if _, err := m.prepare(entry); err == nil {
			t.Fatal("bad native branch accepted", entry)
		}
	}
}

func TestNativeSeparateHealth(t *testing.T) {
	entry, a, b := nativeFixture(t, "failover")
	front, x, y := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
	entry.Native.ProbeSeconds = 10
	apply(t, x, a)
	apply(t, y, b)
	apply(t, front, entry)
	check := func(network string, index int) {
		t.Helper()
		c := dial(t, network, endpoint(entry))
		defer c.Close()
		if e := roundtrip(c, []byte("native")); e != nil || front.ExitStatus()[0].Branch != index {
			t.Fatal(network, e, front.ExitStatus())
		}
	}
	check("tcp", 0)
	front.SetNativeTCPDown([]string{"main"})
	check("tcp", 1)
	check("udp", 0)
	if front.slots.dispatch.downstreamDown("main", time.Now().Add(time.Minute)) {
		t.Fatal("stale probe")
	}
	front.SetNativeTCPDown(nil)
	check("tcp", 0)
}

func TestNativeExitRoundRobinSkipsExcluded(t *testing.T) {
	entry, a, b := nativeFixture(t, "round_robin")
	third := rule(t, "third", a.Target)
	third.Role, third.NodeID = "transit", "third"
	key := strings.Repeat("c", 64)
	third.Native = &spec.NativeRoute{Checks: map[string]string{"third": key}}
	entry.Native.Branches = append(entry.Native.Branches, spec.ExitBranch{ListenerID: "third", NodeID: "third", Endpoint: endpoint(third)})
	entry.Native.Checks["third"] = key
	front := manager(t, Options{})
	for _, exit := range []spec.Listener{a, b, third} {
		apply(t, manager(t, Options{}), exit)
	}
	apply(t, front, entry)
	front.SetBlockedRelays([]string{b.ID})
	for _, want := range []int{0, 2, 0, 2, 0, 2} {
		ping(t, endpoint(entry), 82)
		if front.ExitStatus()[0].Branch != want {
			t.Fatal(front.ExitStatus())
		}
	}
}

func TestNativeExitUDPDrainAndStop(t *testing.T) {
	entry, a, b := nativeFixture(t, "failover")
	front := manager(t, Options{})
	apply(t, manager(t, Options{}), a)
	apply(t, manager(t, Options{}), b)
	apply(t, front, entry)
	client := dial(t, "udp", endpoint(entry))
	defer client.Close()
	payload := []byte("same UDP source")
	if err := roundtrip(client, payload); err != nil {
		t.Fatal(err)
	}
	front.SetBlockedRelays([]string{a.ID})
	if err := roundtrip(client, payload); err != nil || front.ExitStatus()[0].Branch != 0 {
		t.Fatal("old UDP flow moved early")
	}
	front.StopNativeExits([]string{a.ID})
	front.mu.Lock()
	w := front.running[entry.ID]
	front.mu.Unlock()
	waitFor(t, func() bool { w.sessionsMu.Lock(); defer w.sessionsMu.Unlock(); return len(w.sessions) == 0 }, time.Second)
	if err := roundtrip(client, payload); err != nil || front.ExitStatus()[0].Branch != 1 {
		t.Fatal("UDP did not reopen via backup", err)
	}
}

// An unmanaged loopback listener observes the first hop as a packet capture
// would: a server-first protocol must work without sending a negotiation frame.
func TestNativeExitRawTCP(t *testing.T) {
	entry, _, _ := nativeFixture(t, "failover")
	entry.Protocol = "tcp"
	entry.Native.Checks = nil
	srv, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	entry.Native.Branches[0].Endpoint = srv.Addr().String()
	front := manager(t, Options{})
	apply(t, front, entry)
	client := dial(t, "tcp", endpoint(entry))
	defer client.Close()
	if err := srv.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	server, err := srv.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.SetDeadline(time.Now().Add(2 * time.Second))
	raw := []byte{0x11, 0x00, 0x51, 0x89, 0xfa, 0x00, 0x0f, 0x13}
	for _, pair := range [][2]net.Conn{{server, client}, {client, server}} {
		if _, err := pair[0].Write(raw); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(raw))
		if _, err := io.ReadFull(pair[1], got); err != nil || !bytes.Equal(raw, got) {
			t.Fatalf("first-hop data differs, got=%x err=%v", got, err)
		}
	}
}

func TestNativeExitProbeWindow(t *testing.T) {
	var state nativeProbeWindow
	at := time.Now()
	for i, v := range []struct{ ok, down bool }{
		{false, false}, {false, false}, {true, false}, {false, false}, {false, false}, {false, true},
		{true, true}, {false, true}, {true, true}, {true, false},
	} {
		if state.update(at.Add(time.Duration(i)*time.Minute), time.Minute, v.ok, 3, 2) != v.down {
			t.Fatal(i, state)
		}
	}
	if state.update(at.Add(20*time.Minute), time.Minute, false, 1, 1) != true || state.update(at.Add(25*time.Minute), time.Minute, false, 3, 2) {
		t.Fatal("missed observations counted")
	}
}

func TestVendorNativeUsageAndExpiry(t *testing.T) {
	entry, a, b := nativeFixture(t, "failover")
	x := &entry.Native.Branches[0]
	x.Mapping, x.NodeID, x.Endpoint = "port1", "@hk", echo(t)
	delete(entry.Native.Checks, a.ID)
	front, spare := manager(t, Options{}), manager(t, Options{})
	apply(t, spare, b)
	apply(t, front, entry)
	ping(t, endpoint(entry), 321)
	if front.ExitStatus()[0].Branch != 0 {
		t.Fatal("failed raw TCP/UDP vendor")
	}
	front.SetBlockedRelays([]string{a.ID})
	ping(t, endpoint(entry), 64)
	waitFor(t, func() bool {
		got := map[string]spec.Counter{}
		for _, c := range front.Stats() {
			got[c.ID] = c
		}
		v, e := got["vendor/@hk"], got[entry.ID]
		return v.ServiceID == "" && v.Role == "transit" && v.RX == 642 && v.TX == 642 && e.RX == 770 && e.TX == 770
	}, time.Second)
	front.SetBlockedRelays(nil)
	x.ExpiresAt = 1
	apply(t, front, entry)
	ping(t, endpoint(entry), 73)
	if front.ExitStatus()[0].Branch != 1 {
		t.Fatal("expired branch")
	}
}

func TestVendorActivePortExpiry(t *testing.T) {
	entry, raw, managed := nativeFixture(t, "failover")
	br := &entry.Native.Branches[0]
	br.Mapping, br.NodeID, br.Endpoint = "port", "@east", echo(t)
	delete(entry.Native.Checks, raw.ID)
	front, spare := manager(t, Options{}), manager(t, Options{})
	apply(t, spare, managed)
	br.ExpiresAt = time.Now().Unix() + 2
	apply(t, front, entry)
	live := dial(t, "tcp", endpoint(entry))
	defer live.Close()
	if err := roundtrip(live, []byte("before expiry")); err != nil || front.ExitStatus()[0].Branch != 0 {
		t.Fatal("missing active provider session", err)
	}
	live.SetReadDeadline(time.Unix(br.ExpiresAt, 0).Add(2 * time.Second))
	if _, err := live.Read(make([]byte, 1)); err == nil || isTimeout(err) || time.Now().Unix() < br.ExpiresAt {
		t.Fatal("provider session did not retire at expiry", err)
	}
	ping(t, endpoint(entry), 32)
	if front.ExitStatus()[0].Branch != 1 {
		t.Fatal("managed standby not selected after expiry")
	}
}
