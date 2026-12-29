package driver

import (
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestTargetPoolValidation(t *testing.T) {
	m := &Manager{binaries: map[string]string{}}
	s := rule(t, "pool", "A.example:1234")
	s.Targets = &spec.TargetPool{Strategy: "random", Addresses: []string{"a.example:1234", "[0:0:0:0:0:0:0:1]:3000"}}
	c, err := m.prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	if c.Targets.Addresses[1] != "[::1]:3000" || s.Targets.Addresses[1] == c.Targets.Addresses[1] {
		t.Fatal("addresses not independently normalized")
	}
	reject := func(b spec.Listener) {
		t.Helper()
		if _, err := m.prepare(b); err == nil {
			t.Fatalf("accepted invalid %s pool %+v", b.Driver, b.Targets)
		}
	}
	for _, driver := range []string{"gost", "realm", "nginx", "socat", "nftables", "iptables"} {
		m.binaries[driver] = "unused"
		b := s
		b.Protocol, b.Driver = "tcp", driver
		reject(b)
	}
	for _, change := range []func(*spec.Listener){
		func(b *spec.Listener) { b.Role = "transit" },
		func(b *spec.Listener) { b.RelayChain = []spec.Tunnel{{}} },
		func(b *spec.Listener) { b.WireGuard = "wg0" },
		func(b *spec.Listener) { b.Targets.Strategy = "latency" },
		func(b *spec.Listener) { b.Targets.Addresses = []string{b.Target} },
		func(b *spec.Listener) { b.Targets.Addresses = []string{"other:80", b.Target} },
		func(b *spec.Listener) { b.Targets.Addresses = []string{b.Target, "a.example:1234"} },
		func(b *spec.Listener) { b.Targets.Addresses = []string{b.Target, "192.0.2.1:0"} },
		func(b *spec.Listener) { b.Targets.Addresses = []string{b.Target, endpoint(*b)} },
	} {
		b, p := s, *s.Targets
		b.Targets = &p
		change(&b)
		reject(b)
	}
	for i := 2; i < 11; i++ {
		s.Targets.Addresses = append(s.Targets.Addresses, "b.example:"+strconv.Itoa(i))
	}
	if _, err := m.prepare(s); err != nil {
		t.Fatal(err)
	}
	s.Targets.Addresses = append(s.Targets.Addresses, "b.example:11")
	reject(s)
}

func TestTargetPoolOrder(t *testing.T) {
	var cursor targetCursor
	p := &spec.TargetPool{Addresses: []string{"first", "second", "third"}}
	ip := netip.MustParseAddr("192.0.2.12")
	p.Strategy = "random"
	for range 100 {
		order := cursor.order(p, "udp", ip)
		slices.Sort(order)
		if !slices.Equal(order, []int{0, 1, 2}) {
			t.Fatal("random selection omitted or repeated a target", order)
		}
	}
	p.Strategy = "round_robin"
	var seen [3]atomic.Int64
	var wg sync.WaitGroup
	for range 300 {
		wg.Go(func() {
			order := cursor.order(p, "tcp", ip)
			seen[order[0]].Add(1)
		})
	}
	wg.Wait()
	for i := range seen {
		if got := seen[i].Load(); got != 100 {
			t.Fatalf("target %d selected %d times", i, got)
		}
	}
}

// Reply with a backend identifier for each byte (TCP) or packet (UDP).
func taggedTarget(t *testing.T, tag byte) string {
	t.Helper()
	tcp, udp := localPair(t)
	t.Cleanup(func() { tcp.Close(); udp.Close() })
	go func() {
		for {
			c, err := tcp.AcceptTCP()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var b [1]byte
				for {
					if _, err := io.ReadFull(c, b[:]); err != nil {
						return
					}
					if _, err := c.Write([]byte{tag}); err != nil {
						return
					}
				}
			}()
		}
	}()
	go func() {
		var buf [2048]byte
		for {
			_, peer, err := udp.ReadFromUDPAddrPort(buf[:])
			if err != nil {
				return
			}
			_, _ = udp.WriteToUDPAddrPort([]byte{tag}, peer)
		}
	}()
	return tcp.Addr().String()
}

func targetReply(t *testing.T, c net.Conn, want byte) {
	t.Helper()
	if _, err := c.Write([]byte{'?'}); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := io.ReadFull(c, b[:]); err != nil || b[0] != want {
		t.Fatalf("%s got target %q, want %q: %v", c.LocalAddr().Network(), b, want, err)
	}
}

func requireTargetBlocked(t *testing.T, c net.Conn) {
	t.Helper()
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(300 * time.Millisecond))
	_, _ = c.Write([]byte{'?'})
	var b [1]byte
	if n, err := c.Read(b[:]); n > 0 || err == nil {
		t.Fatalf("blocked client reached %q", b)
	}
}

func TestTargetPoolSessionsAndLivePolicy(t *testing.T) {
	m := manager(t, Options{})
	if !slices.Contains(m.Capabilities(), "targets-v1") {
		t.Fatal(m.Capabilities())
	}
	a, b, d := taggedTarget(t, 'a'), taggedTarget(t, 'b'), taggedTarget(t, 'd')
	s := rule(t, "pool", a)
	s.Targets = &spec.TargetPool{Strategy: "round_robin", Addresses: []string{a, b}}
	s.Limits = &spec.ServiceLimits{MaxConnections: 4}
	s.NodeUpMbps, s.DownMbps = 8, 4
	apply(t, m, s)
	// Mutating the request after Apply cannot change the active choices.
	s.Targets.Addresses[0], s.Targets.Strategy = d, "failover"
	open := func(network string, tag byte) net.Conn {
		t.Helper()
		c := dial(t, network, endpoint(s))
		t.Cleanup(func() { c.Close() })
		targetReply(t, c, tag)
		return c
	}
	ta := open("tcp", 'a')
	ua := open("udp", 'a')
	tb := open("tcp", 'b')
	open("udp", 'b')
	requireTargetBlocked(t, dial(t, "tcp", endpoint(s)))
	// An oversized packet must be dropped before it reaches the target.
	m.mu.Lock()
	m.running[s.ID].flow.up.node.SetBurst(128)
	m.mu.Unlock()
	if _, err := ua.Write(make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	s.Target = b
	s.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{b, a, d}}
	apply(t, m, s)
	targetReply(t, ta, 'a')
	targetReply(t, ua, 'a')
	tb.Close()
	waitFor(t, func() bool { return m.LimitReport().Entries[0].Connections == 3 }, time.Second)
	open("tcp", 'b')
	// Revoking a target retires old sessions, including the UDP mapping.
	s.Targets.Addresses = []string{b, d}
	apply(t, m, s)
	requireTargetBlocked(t, ta)
	targetReply(t, ua, 'b')
	waitFor(t, func() bool {
		stats := m.Stats()
		return len(stats) == 1 && stats[0].RX == 8 && stats[0].TX == 8
	}, time.Second)
}

func TestTargetPoolTCPFailoverWithoutReplay(t *testing.T) {
	m := manager(t, Options{})
	first, u := localPair(t)
	defer u.Close()
	defer first.Close()
	second, v := localPair(t)
	defer v.Close()
	defer second.Close()
	s := rule(t, "pool", first.Addr().String())
	s.Protocol = "tcp"
	s.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{s.Target, second.Addr().String()}}
	apply(t, m, s)
	connect := func(l *net.TCPListener) net.Conn {
		t.Helper()
		c := dial(t, "tcp", endpoint(s))
		t.Cleanup(func() { c.Close() })
		_ = l.SetDeadline(time.Now().Add(2 * time.Second))
		dst, err := l.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		defer dst.Close()
		_ = dst.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("once")); err != nil {
			t.Fatal(err)
		}
		var buf [4]byte
		if _, err := io.ReadFull(dst, buf[:]); err != nil || string(buf[:]) != "once" {
			t.Fatal(buf, err)
		}
		return c
	}
	c := connect(first)
	if n, err := c.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatal("connection was not closed by primary", err)
	}
	_ = second.SetDeadline(time.Now().Add(100 * time.Millisecond))
	if other, err := second.AcceptTCP(); err == nil {
		other.Close()
		t.Fatal("retried an established stream")
	}
	first.Close()
	connect(second)
}

func TestTargetPoolSilentUDP(t *testing.T) {
	m := manager(t, Options{})
	tcp, primary := localPair(t)
	defer tcp.Close()
	defer primary.Close()
	s := rule(t, "pool", primary.LocalAddr().String())
	s.Protocol = "udp"
	s.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{s.Target, taggedTarget(t, 'b')}}
	apply(t, m, s)
	c := dial(t, "udp", endpoint(s))
	defer c.Close()
	_ = primary.SetReadDeadline(time.Now().Add(2 * time.Second))
	var peer netip.AddrPort
	var buf [1]byte
	for i := range 2 {
		if _, err := c.Write([]byte{byte(i)}); err != nil {
			t.Fatal(err)
		}
		n, from, err := primary.ReadFromUDPAddrPort(buf[:])
		if err != nil || n != 1 || buf[0] != byte(i) || i > 0 && from != peer {
			t.Fatal("UDP mapping changed without a response", from, err)
		}
		peer = from
	}
	_ = c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := c.Read(buf[:]); err == nil || n != 0 {
		t.Fatal("sent a datagram to the backup", buf)
	}
}

func TestTargetPoolSharedQuota(t *testing.T) {
	db, err := persist.Open(t.TempDir(), "node", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m := manager(t, Options{LimitDB: db.DB})
	s := rule(t, "pool", taggedTarget(t, 'a'))
	s.Targets = &spec.TargetPool{Strategy: "round_robin", Addresses: []string{s.Target, taggedTarget(t, 'b')}}
	s.Limits = &spec.ServiceLimits{QuotaBytes: 4}
	s.Meter = false
	apply(t, m, s)
	for _, want := range []byte{'a', 'b'} {
		c := dial(t, "tcp", endpoint(s))
		defer c.Close()
		targetReply(t, c, want)
	}
	if usage := m.LimitReport().Entries[0]; usage.UsedBytes != 4 || usage.Paused != "quota" || len(m.Stats()) != 0 {
		t.Fatal("quota not shared independently of metering", usage)
	}
	requireTargetBlocked(t, dial(t, "tcp", endpoint(s)))
}

func TestTargetPoolHashTrustedSource(t *testing.T) {
	m := manager(t, Options{})
	s := rule(t, "pool", taggedTarget(t, 'a'))
	s.Protocol = "tcp"
	s.Allow = []string{"192.0.2.0/24"}
	s.Transport = &spec.Transport{ProxyReceive: true, ProxyTrusted: []string{"127.0.0.1"}}
	s.Targets = &spec.TargetPool{Strategy: "ip_hash", Addresses: []string{s.Target, taggedTarget(t, 'b')}}
	apply(t, m, s)
	open := func(from string) net.Conn {
		t.Helper()
		c := dial(t, "tcp", endpoint(s))
		t.Cleanup(func() { c.Close() })
		p := proxyInfo{netip.MustParseAddrPort(from), netip.MustParseAddrPort("203.0.113.2:80")}
		_, _ = c.Write(p.marshal("v2"))
		return c
	}
	requireTargetBlocked(t, open("198.51.100.1:1234"))
	targetReply(t, open("192.0.2.1:1234"), 'a')
	targetReply(t, open("192.0.2.1:5678"), 'a')
	targetReply(t, open("192.0.2.2:1234"), 'b')
}

func TestTargetPoolRelayAuthorization(t *testing.T) {
	entry, exit := tunnelPair(t, "both")
	entry.Tunnel.RelayID = exit.ID
	entry.Target = taggedTarget(t, 'a')
	backup := taggedTarget(t, 'b')
	entry.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{entry.Target, backup}}
	front, ix := manager(t, Options{}), manager(t, Options{})
	exit.Tunnel.Targets = []string{backup}
	apply(t, ix, exit)
	apply(t, front, entry)
	for _, network := range []string{"tcp", "udp"} {
		c := dial(t, network, endpoint(entry))
		defer c.Close()
		targetReply(t, c, 'b')
	}
	exit.Tunnel.Targets = append(exit.Tunnel.Targets, entry.Target)
	apply(t, ix, exit)
	c := dial(t, "tcp", endpoint(entry))
	defer c.Close()
	targetReply(t, c, 'a')
	// Locally reachable targets must remain unreachable without the IX.
	apply(t, ix)
	requireTargetBlocked(t, dial(t, "tcp", endpoint(entry)))
	requireTargetBlocked(t, dial(t, "udp", endpoint(entry)))
}
