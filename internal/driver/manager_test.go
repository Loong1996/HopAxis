package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func manager(t *testing.T, opt Options) *Manager {
	t.Helper()
	if opt.DataDir == "" {
		opt.DataDir = t.TempDir()
	}
	m, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}

// Keep ephemeral fixture sockets from reusing a port picked for a listener
// between preparation and Apply, especially in multi-hop tests.
var pendingListenerPorts sync.Map

// Reserve both transports so that the test doesn't rely on a fixed port or
// accidentally overlap an unrelated local UDP service.
func localPair(t *testing.T) (*net.TCPListener, *net.UDPConn) {
	t.Helper()
	for range 12 {
		tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		port := tcp.Addr().(*net.TCPAddr).Port
		if _, reserved := pendingListenerPorts.Load(port); reserved {
			tcp.Close()
			continue
		}
		udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if err == nil {
			return tcp, udp
		}
		tcp.Close()
	}
	t.Fatal("no free loopback port")
	return nil, nil
}

func freePort(t *testing.T) int {
	tcp, udp := localPair(t)
	defer tcp.Close()
	defer udp.Close()
	port := tcp.Addr().(*net.TCPAddr).Port
	pendingListenerPorts.Store(port, true)
	t.Cleanup(func() { pendingListenerPorts.Delete(port) })
	return port
}

func echo(t *testing.T) string {
	t.Helper()
	tcp, udp := localPair(t)
	return echoOn(t, tcp, udp)
}

func echoOn(t *testing.T, tcp *net.TCPListener, udp *net.UDPConn) string {
	t.Helper()
	t.Cleanup(func() { tcp.Close(); udp.Close() })
	go func() {
		for {
			client, err := tcp.AcceptTCP()
			if err != nil {
				return
			}
			go func() { defer client.Close(); _, _ = io.Copy(client, client) }()
		}
	}()
	go func() {
		b := make([]byte, 65535)
		for {
			n, a, err := udp.ReadFromUDP(b)
			if err != nil {
				return
			}
			_, _ = udp.WriteToUDP(b[:n], a)
		}
	}()
	return tcp.Addr().String()
}

func rule(t *testing.T, id, target string) spec.Listener {
	return spec.Listener{ID: id, ServiceID: id, NodeID: "n", Driver: "native", Protocol: "both", Port: freePort(t), Target: target, Bind: "127.0.0.1", Allow: []string{"127.0.0.1/32"}, Meter: true, Role: "entry"}
}

func endpoint(s spec.Listener) string { return net.JoinHostPort(s.Bind, strconv.Itoa(s.Port)) }

func apply(t *testing.T, m *Manager, ss ...spec.Listener) {
	t.Helper()
	if err := m.Apply(t.Context(), ss); err != nil {
		t.Fatal(err)
	}
	if err := m.Health(); err != nil {
		t.Fatal(err)
	}
}

func dial(t *testing.T, network, address string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout(network, address, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(4 * time.Second))
	return c
}

func roundtrip(c net.Conn, payload []byte) error {
	if _, err := c.Write(payload); err != nil {
		return err
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(c, got); err != nil {
		return err
	}
	if !bytes.Equal(got, payload) {
		return errors.New("payload mismatch")
	}
	return nil
}

func ping(t *testing.T, addr string, limit int) {
	t.Helper()
	for _, proto := range []string{"tcp", "udp"} {
		c := dial(t, proto, addr)
		if err := roundtrip(c, bytes.Repeat([]byte{0x4a}, limit)); err != nil {
			c.Close()
			t.Fatalf("%s %s: %v", proto, addr, err)
		}
		c.Close()
	}
}

func waitFor(t *testing.T, fn func() bool, d time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(d); time.Now().Before(deadline); {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestNativeAndStats(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "front", echo(t))
	apply(t, m, a)
	for _, v := range []string{"native", "gost-relay"} {
		if !slices.Contains(m.Capabilities(), v) {
			t.Fatal(v)
		}
	}
	ping(t, endpoint(a), 4096)
	waitFor(t, func() bool { c := m.Stats(); return len(c) == 1 && c[0].RX == 8192 && c[0].TX == 8192 }, time.Second)
	c := m.Stats()[0]
	// A destination edit keeps the logical counter but a removed listener
	// must not merge the old traffic into a new lifetime.
	a.Target = echo(t)
	apply(t, m, a)
	if m.Stats()[0] != c {
		t.Fatal("lost counter on edit")
	}
	apply(t, m)
	if m.Stats()[0] != c {
		t.Fatal("missing final sample")
	}
	apply(t, m, a)
	if s := m.Stats(); len(s) != 2 || s[1].Epoch == c.Epoch || s[1].RX != 0 {
		t.Fatal(s)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if m.Apply(t.Context(), []spec.Listener{a}) == nil {
		t.Fatal("reopened closed manager")
	}
	if _, err := net.DialTimeout("tcp", endpoint(a), time.Second); err == nil {
		t.Fatal("socket leaked")
	}
}

func TestSourceAndPlanValidation(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "a", echo(t))
	a.Allow = []string{"192.0.2.0/24"}
	apply(t, m, a)
	a.Allow[0] = "0.0.0.0/0"
	for _, proto := range []string{"tcp", "udp"} {
		c := dial(t, proto, endpoint(a))
		c.SetDeadline(time.Now().Add(150 * time.Millisecond))
		if roundtrip(c, []byte("blocked")) == nil {
			t.Fatalf("source bypassed %s ACL", proto)
		}
		c.Close()
	}
	if c := m.Stats()[0]; c.RX != 0 || c.TX != 0 {
		t.Fatal(c)
	}
	for _, change := range []func(*spec.Listener){
		func(s *spec.Listener) { s.Allow = nil },
		func(s *spec.Listener) { s.Allow = []string{"::/0"} },
		func(s *spec.Listener) { s.Allow = []string{"127.0.0.0/8", "bogus"} },
		func(s *spec.Listener) { s.Driver = "unknown" },
		func(s *spec.Listener) { s.Driver = "nftables" },
		func(s *spec.Listener) { s.Protocol = "http" },
		func(s *spec.Listener) { s.Bind = "some.host" },
		func(s *spec.Listener) { s.Target = endpoint(*s) },
		func(s *spec.Listener) { s.Target = "my-host?option=1:80" },
		func(s *spec.Listener) { s.Target = "192.0.2.4:0" },
		func(s *spec.Listener) { s.Target = "example.com:65536" },
		func(s *spec.Listener) { s.UpMbps = -1 },
		func(s *spec.Listener) { s.NodeDownMbps = 1000001 },
		func(s *spec.Listener) { s.Tunnel = &spec.Tunnel{} },
	} {
		b := a
		change(&b)
		if m.Apply(t.Context(), []spec.Listener{b}) == nil {
			t.Fatalf("unexpectedly accepted %+v", b)
		}
	}
	if m.Apply(t.Context(), []spec.Listener{a, a}) == nil {
		t.Fatal("duplicate ID")
	}
	b := a
	b.ID = "other"
	b.Bind = "0.0.0.0"
	if m.Apply(t.Context(), []spec.Listener{a, b}) == nil {
		t.Fatal("wildcard overlap")
	}
	apply(t, m, a)
	ping(t, endpoint(a), 32)
}

func TestIncrementalRollbackAndHalfClose(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "a", echo(t))
	a.Meter = false
	apply(t, m, a)
	held := dial(t, "tcp", endpoint(a))
	defer held.Close()
	b := rule(t, "b", a.Target)
	b.Protocol = "tcp"
	occupied, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: b.Port})
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	apply(t, m, b, a)
	b.Protocol = "both" // external UDP listener conflicts only after TCP release
	if m.Apply(t.Context(), []spec.Listener{b, a}) == nil {
		t.Fatal("ignored conflict")
	}
	if err := m.Health(); err != nil {
		t.Fatal(err)
	}
	c := dial(t, "tcp", endpoint(b))
	defer c.Close()
	if err := roundtrip(c, []byte("rollback")); err != nil {
		t.Fatal(err)
	}
	if err := roundtrip(held, []byte("preserved")); err != nil {
		t.Fatal(err)
	}
	payload := []byte("reply even after FIN")
	if _, err := held.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := held.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(held); err != nil || !bytes.Equal(payload, got) {
		t.Fatalf("half close: %q %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if m.Apply(ctx, nil) == nil {
		t.Fatal("applied cancelled revision")
	}
	ping(t, endpoint(a), 1024)
}

func TestIPv6AndDNS(t *testing.T) {
	m := manager(t, Options{})
	tcp, err := net.ListenTCP("tcp6", &net.TCPAddr{IP: net.IPv6loopback})
	if err != nil {
		t.Skip("no IPv6 loopback")
	}
	a := rule(t, "v6", echo(t))
	a.Bind = "::1"
	a.Port = tcp.Addr().(*net.TCPAddr).Port
	tcp.Close()
	a.Allow = []string{"::1"}
	apply(t, m, a)
	ping(t, endpoint(a), 400)
	h, p, err := parseTarget("Echo.Example.org:443")
	if err != nil || h != "echo.example.org" || p != 443 {
		t.Fatalf("DNS: %q %d %v", h, p, err)
	}
	h, p, err = parseTarget("[2001:db8::1]:443")
	if err != nil || h != "2001:db8::1" || p != 443 {
		t.Fatalf("IPv6: %q %d %v", h, p, err)
	}
}

func TestConcurrentReconcileAndStats(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "hot", echo(t))
	apply(t, m, a)
	b := rule(t, "idle", a.Target)
	var wg sync.WaitGroup
	for i := range 8 {
		addr := endpoint(a)
		var proto = "tcp"
		if i%2 == 0 {
			proto = "udp"
		}
		c := dial(t, proto, addr)
		wg.Go(func() {
			defer c.Close()
			for n := range 24 {
				if err := roundtrip(c, []byte(fmt.Sprintf("%d/%d", i, n))); err != nil {
					t.Error(err)
					return
				}
				_ = m.Stats()
			}
		})
	}
	for range 8 {
		apply(t, m, a, b)
		apply(t, m, a)
	}
	wg.Wait()
}

func TestSharedLimits(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		up, down, nodeUp, nodeDown int
	}{
		{"upload", 4, 0, 0, 0},
		{"download", 0, 4, 0, 0},
		{"node-upload", 20, 0, 4, 0},
		{"node-download", 0, 20, 0, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t, Options{})
			a := rule(t, "a", echo(t))
			a.UpMbps, a.DownMbps, a.NodeUpMbps, a.NodeDownMbps = tc.up, tc.down, tc.nodeUp, tc.nodeDown
			a.Meter = false
			b := a
			b.ID = "b"
			b.Port = freePort(t)
			apply(t, m, a, b)
			conns := make([]net.Conn, 4)
			for i := range conns {
				addr := endpoint(a)
				if (a.NodeUpMbps > 0 || a.NodeDownMbps > 0) && i%2 == 0 {
					addr = endpoint(b)
				}
				conns[i] = dial(t, "tcp", addr)
			}
			start := time.Now()
			var wg sync.WaitGroup
			for _, c := range conns {
				wg.Go(func() {
					defer c.Close()
					if err := roundtrip(c, make([]byte, 100000)); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			d := time.Since(start)
			t.Logf("400,000 bytes across 4 connections in %v (%.2f Mbit/s)", d, 3.2/d.Seconds())
			if d < 600*time.Millisecond || d > 3*time.Second {
				t.Fatalf("shared limit ignored: %s", d)
			}
			if len(m.Stats()) != 0 {
				t.Fatal("shaping enabled per-rule metering")
			}
		})
	}
}

func TestPacketLimitAndCancellation(t *testing.T) {
	shared := makeCeilings(1, 0)
	a := newFlow(shared, 0, 0, nil)
	b := newFlow(shared, 0, 0, nil)
	if !a.up.packet(256) || b.up.packet(65535) || !a.down.packet(65535) {
		t.Fatal("unexpected UDP token accounting")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(b.up.wait(ctx, 1024), context.Canceled) {
		t.Fatal("wait did not cancel")
	}
	if !a.up.packet(0) {
		t.Fatal("zero datagram")
	}
	ip := netip.MustParseAddr("127.0.0.1")
	if !isLocal(ip) {
		t.Fatal("loopback")
	}
}

func TestLinuxExternal(t *testing.T) {
	dir := os.Getenv("HOPAXIS_TEST_BIN")
	if dir == "" {
		t.Skip("set HOPAXIS_TEST_BIN to a verified Linux Realm/GOST directory")
	}
	m := manager(t, Options{RealmPath: dir + "/realm", GOSTPath: dir + "/gost"})
	dest := echo(t)
	for _, name := range []string{"realm", "gost"} {
		t.Run(name, func(t *testing.T) {
			if !slices.Contains(m.Capabilities(), name) {
				t.Fatal(m.Capabilities())
			}
			s := rule(t, name, dest)
			s.Driver = name
			apply(t, m, s)
			ping(t, endpoint(s), 600)
			before := m.running[s.ID].child
			if err := before.cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return !before.alive() && m.Health() == nil }, 6*time.Second)
			ping(t, endpoint(s), 880)
			apply(t, m)
		})
	}
}
