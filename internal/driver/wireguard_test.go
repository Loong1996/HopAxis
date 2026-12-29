package driver

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

func wgManager(t *testing.T, p wgtunnel.Profile) *Manager {
	t.Helper()
	file := filepath.Join(t.TempDir(), "wg.json")
	b, e := json.Marshal([]wgtunnel.Profile{p})
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(file, b, 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOPAXIS_WG_FILE", file)
	// gVisor sizes a TCP processor pool for each stack at creation.
	// Model a single-CPU Node per test manager. Restore normal parallelism
	// for forwarding so six simulated Nodes don't oversubscribe -race.
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	return manager(t, Options{})
}

func wgKeyPair(t *testing.T) (string, string) {
	t.Helper()
	priv, e := ecdh.X25519().GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	return base64.StdEncoding.EncodeToString(priv.Bytes()), base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())
}

func TestWireGuardPrivateRelay(t *testing.T) {
	secretA, pubA := wgKeyPair(t)
	secretB, pubB := wgKeyPair(t)
	first, exit := tunnelPair(t, "both")
	first.WireGuard = "site"
	exit.WireGuard = "site"
	localA := netip.MustParseAddr("10.233.255.1")
	localB := netip.MustParseAddr("10.233.255.2")
	exit.Bind = localB.String()
	exit.Allow = []string{localA.String()}
	first.Tunnel.Endpoint = endpoint(exit)
	outer := freePort(t)
	a := wgtunnel.Profile{Name: "site", Local: localA, Peer: localB, PrivateKey: secretA, PeerKey: pubB, Endpoint: netip.MustParseAddrPort(fmt.Sprintf("127.0.0.1:%d", outer)), Dial: []netip.AddrPort{netip.MustParseAddrPort(first.Tunnel.Endpoint)}}
	b := wgtunnel.Profile{Name: "site", Local: localB, Peer: localA, PrivateKey: secretB, PeerKey: pubA, ListenPort: uint16(outer), Accept: []uint16{uint16(exit.Port)}}
	e := wgManager(t, b)
	f := wgManager(t, a)
	apply(t, e, exit)
	apply(t, f, first)
	if e.running[exit.ID].tcp != nil || e.running[exit.ID].private == nil {
		t.Fatal("relay not isolated")
	}
	// The real host remains free to bind the relay's virtual TCP port.
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", exit.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// Instrumented gVisor under -race can take several seconds for an
	// initial handshake, especially while cross builds run concurrently.
	probe := func(length int) {
		for _, proto := range []string{"tcp", "udp"} {
			c := dial(t, proto, endpoint(first))
			c.SetDeadline(time.Now().Add(18 * time.Second))
			err := roundtrip(c, bytes.Repeat([]byte("a"), length))
			c.Close()
			if err != nil {
				t.Fatal(proto, err)
			}
		}
	}
	probe(2968)
	denied := first
	denied.Tunnel = &spec.Tunnel{}
	*denied.Tunnel = *first.Tunnel
	denied.Tunnel.Endpoint = netip.AddrPortFrom(localB, 9).String()
	if f.Apply(t.Context(), []spec.Listener{denied}) == nil {
		t.Fatal("unapproved private port accepted")
	}
	denied = first
	denied.WireGuard = "not-configured"
	if f.Apply(t.Context(), []spec.Listener{denied}) == nil {
		t.Fatal("unapproved profile accepted")
	}
	probe(128)
	exit.Allow = []string{"10.233.255.88"}
	if e.Apply(t.Context(), []spec.Listener{exit}) == nil {
		t.Fatal("incorrect peer ACL accepted")
	}
}

// Each site is a separate Node with one private file, ephemeral keys and
// only loopback UDP endpoints. The OS has no routes to the inner addresses.
type wgTestSite struct {
	profile  wgtunnel.Profile
	pub      string
	listener spec.Listener
	outer    *net.UDPConn
	manager  *Manager
}

func wgSiteFor(t *testing.T, num int, l spec.Listener) *wgTestSite {
	t.Helper()
	priv, pub := wgKeyPair(t)
	local := netip.MustParseAddr(fmt.Sprintf("10.233.254.%d", num))
	p := wgtunnel.Profile{Name: "test-mesh", Local: local, PrivateKey: priv}
	l.WireGuard = p.Name
	s := &wgTestSite{profile: p, pub: pub, listener: l}
	if l.Role == "transit" {
		socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { socket.Close() })
		s.outer = socket
		s.profile.ListenPort = socket.LocalAddr().(*net.UDPAddr).AddrPort().Port()
		s.listener.Bind = local.String()
		s.listener.Allow = nil
	}
	return s
}

func (s *wgTestSite) link(to *wgTestSite) {
	addr := netip.MustParseAddrPort(endpoint(to.listener))
	s.profile.Peers = append(s.profile.Peers, wgtunnel.Peer{
		Peer: to.profile.Local, PeerKey: to.pub, Dial: []netip.AddrPort{addr},
		Endpoint: to.outer.LocalAddr().(*net.UDPAddr).AddrPort(),
	})
	to.profile.Peers = append(to.profile.Peers, wgtunnel.Peer{
		Peer: s.profile.Local, PeerKey: s.pub, Accept: []uint16{addr.Port()},
	})
	to.listener.Allow = append(to.listener.Allow, s.profile.Local.String()+"/32")
}

func (s *wgTestSite) run(t *testing.T) {
	t.Helper()
	if s.outer != nil {
		s.outer.Close()
	}
	s.manager = wgManager(t, s.profile)
	apply(t, s.manager, s.listener)
	if !slices.Contains(s.manager.Capabilities(), "wireguard-mesh-v1") {
		t.Fatal("missing WireGuard mesh capability")
	}
	if s.listener.Role == "transit" {
		w := s.manager.running[s.listener.ID]
		if w.private == nil || w.tcp != nil || w.udp != nil {
			t.Fatal("relay escaped the private network")
		}
	}
}

func (s *wgTestSite) testBranch(t *testing.T, branch int) {
	t.Helper()
	for _, proto := range []string{"tcp", "udp"} {
		c := dial(t, proto, endpoint(s.listener))
		c.SetDeadline(time.Now().Add(18 * time.Second))
		err := roundtrip(c, bytes.Repeat([]byte("mesh"), 601))
		c.Close()
		if err != nil {
			t.Fatal(s.listener.ID, proto, err)
		}
		if st := s.manager.ExitStatus(); len(st) != 1 || st[0].Branch != branch {
			t.Fatalf("%s %s wanted branch %d, got %+v", s.listener.ID, proto, branch, st)
		}
	}
}

func TestWireGuardMultipleEntriesHopsAndExits(t *testing.T) {
	entry, hops, exits := multihopPair(t, 2)
	x, y := wgSiteFor(t, 5, exits[0]), wgSiteFor(t, 6, exits[1])
	c, d := wgSiteFor(t, 3, hops[0]), wgSiteFor(t, 4, hops[1])
	c.listener.Tunnel.Targets = []string{endpoint(d.listener)}
	d.listener.Tunnel.Targets = []string{endpoint(x.listener), endpoint(y.listener)}
	entry.RelayChain[0].Endpoint, entry.RelayChain[1].Endpoint = endpoint(c.listener), endpoint(d.listener)
	entry.Tunnel.Endpoint, entry.Alternatives[0].Endpoint = endpoint(x.listener), endpoint(y.listener)
	a := wgSiteFor(t, 1, entry)
	entry.ID, entry.Port, entry.Strategy, entry.RelayChain = "entry-b", freePort(t), "round_robin", nil
	b := wgSiteFor(t, 2, entry)

	// A must traverse both fixed relays. B can reach both exits directly.
	a.link(c)
	c.link(d)
	d.link(x)
	d.link(y)
	b.link(x)
	b.link(y)
	for _, site := range []*wgTestSite{x, y, d, c, a, b} {
		site.run(t)
	}
	a.testBranch(t, 0)
	if y.manager.Stats()[0].RX != 0 {
		t.Fatal("standby received primary traffic")
	}
	for _, site := range []*wgTestSite{c, d, x} {
		if site.manager.Stats()[0].RX == 0 {
			t.Fatal("lost fixed relay", site.listener.ID)
		}
	}
	b.testBranch(t, 0)
	a.testBranch(t, 1)
	b.testBranch(t, 1)

	// Rejected updates leave the running assignments intact. Validate
	// direct alternatives, nested alternatives, fixed edges and every ACL.
	reject := func(site *wgTestSite, change func(*spec.Listener)) {
		t.Helper()
		bad := site.listener
		tunnel := *bad.Tunnel
		bad.Tunnel = &tunnel
		bad.RelayChain = slices.Clone(bad.RelayChain)
		bad.Alternatives = slices.Clone(bad.Alternatives)
		bad.Tunnel.Targets = slices.Clone(bad.Tunnel.Targets)
		change(&bad)
		if site.manager.Apply(t.Context(), []spec.Listener{bad}) == nil {
			t.Fatal("accepted unauthorized grant", site.listener.ID)
		}
	}
	reject(b, func(l *spec.Listener) { l.Alternatives[0].Endpoint = "10.233.254.6:9" })
	reject(a, func(l *spec.Listener) { l.RelayChain[0].Endpoint = endpoint(x.listener) })
	reject(a, func(l *spec.Listener) { l.RelayChain[1].Endpoint = "relay.invalid:9000" })
	reject(a, func(l *spec.Listener) { l.Alternatives[0].Endpoint = "127.0.0.1:9000" })
	reject(d, func(l *spec.Listener) { l.Tunnel.Targets[1] = "10.233.254.6:9" })
	reject(x, func(l *spec.Listener) { l.Allow = []string{"10.233.254.4/32", "10.233.254.1/32"} })
	reject(y, func(l *spec.Listener) { l.Allow = []string{"10.233.254.0/24"} })
	reject(b, func(l *spec.Listener) { l.Strategy = "reverse"; l.Alternatives = nil })
	a.testBranch(t, 0)
	b.testBranch(t, 0)

	// Revoking B on the standby keeps D authorized and lets only B retry
	// the primary. Removing the primary afterwards leaves B no route.
	onlyD := y.listener
	onlyD.Allow = []string{d.profile.Local.String() + "/32"}
	apply(t, y.manager, onlyD)
	a.testBranch(t, 1)
	b.testBranch(t, 0)
	apply(t, x.manager)
	a.testBranch(t, 1)
	blocked := func(site *wgTestSite) {
		t.Helper()
		conn := dial(t, "tcp", endpoint(site.listener))
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(14 * time.Second))
		if err := roundtrip(conn, []byte("no bypass")); err == nil {
			t.Fatal("bypassed WireGuard path")
		}
	}
	blocked(b)
	apply(t, y.manager, y.listener)
	b.testBranch(t, 1)
	apply(t, c.manager)
	blocked(a)
	b.testBranch(t, 1)
}
