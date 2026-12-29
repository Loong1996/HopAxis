package wgtunnel

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func testKey(t *testing.T) (string, string) {
	t.Helper()
	k, e := ecdh.X25519().GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	return base64.StdEncoding.EncodeToString(k.Bytes()), base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())
}

func TestPrivateDial(t *testing.T) {
	a, ap := testKey(t)
	b, bp := testKey(t)
	addrA := netip.MustParseAddr("10.223.6.10")
	addrB := netip.MustParseAddr("10.223.6.11")
	port, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	ep := port.LocalAddr().(*net.UDPAddr).AddrPort()
	port.Close()
	accept, e := start(Profile{PrivateKey: a, PeerKey: bp, Local: addrA, Peer: addrB, ListenPort: ep.Port(), Accept: []uint16{2201}})
	if e != nil {
		t.Fatal(e)
	}
	defer accept.close()
	target := netip.AddrPortFrom(addrA, 2201)
	conf := Profile{PrivateKey: b, PeerKey: ap, Local: addrB, Peer: addrA, Endpoint: ep, Dial: []netip.AddrPort{target}}
	exit, e := start(conf)
	if e != nil {
		t.Fatal(e)
	}
	defer exit.close()
	ln, e := accept.ListenTCP(target.Port())
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	udp, e := accept.stack.ListenUDPAddrPort(target)
	if e != nil {
		t.Fatal(e)
	}
	defer udp.Close()
	go func() {
		c, e := ln.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	go func() {
		var buf [1024]byte
		n, addr, e := udp.ReadFrom(buf[:])
		if e == nil {
			_, _ = udp.WriteTo(buf[:n], addr)
		}
	}()
	for _, proto := range []string{"tcp", "udp"} {
		c, e := exit.DialContext(t.Context(), proto, target.String())
		if e != nil {
			t.Fatal(e)
		}
		c.SetDeadline(time.Now().Add(12 * time.Second))
		if _, e = c.Write([]byte("ping")); e != nil {
			t.Fatal(e)
		}
		var got [4]byte
		if _, e = io.ReadFull(c, got[:]); e != nil || string(got[:]) != "ping" {
			t.Fatal(proto, e)
		}
		c.Close()
	}
	for _, bad := range []string{"10.223.6.10:2202", "10.223.6.12:2201", "127.0.0.1:2201", "dns.internal:2201"} {
		if _, e := exit.DialContext(t.Context(), "tcp", bad); e == nil {
			t.Fatal("out of scope connection")
		}
	}
	if _, e := accept.ListenTCP(2202); e == nil {
		t.Fatal("unauthorized listener")
	}
	conf.Dial = []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:2201")}
	if _, e := start(conf); e == nil {
		t.Fatal("loopback route accepted")
	}
}

func sharedSite(t *testing.T) Profile {
	t.Helper()
	key, _ := testKey(t)
	_, pub1 := testKey(t)
	_, pub2 := testKey(t)
	sock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	return Profile{Name: "mixed", Local: netip.MustParseAddr("fd12::1"), PrivateKey: key,
		ListenPort: sock.LocalAddr().(*net.UDPAddr).AddrPort().Port(), Peers: []Peer{
			{Peer: netip.MustParseAddr("fd12::2"), PeerKey: pub1, Accept: []uint16{1200, 1201}},
			{Peer: netip.MustParseAddr("fd12::3"), PeerKey: pub2, Accept: []uint16{1201, 1202},
				Endpoint: netip.MustParseAddrPort("127.0.0.1:12001"), Dial: []netip.AddrPort{
					netip.MustParseAddrPort("[fd12::3]:9000"), netip.MustParseAddrPort("[fd12::4]:443"),
				}},
		}}
}

func TestWireGuardPeerPortIsolation(t *testing.T) {
	p := sharedSite(t)
	n, err := start(p)
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	one, two := p.Peers[0].Peer, p.Peers[1].Peer
	if !n.CanAccept(one, 1201) || !n.CanAccept(two, 1201) || n.CanAccept(one, 1202) || n.CanAccept(two, 1200) ||
		n.CanAccept(netip.MustParseAddr("fd12::4"), 1201) || n.CanListen(1203) {
		t.Fatal("peer received another peer's grant")
	}
	if !n.CanDialPeer("[fd12::3]:9000") || n.CanDialPeer("[fd12::4]:443") || !n.CanDial("[fd12::4]:443") ||
		n.CanDial("[fd12::3]:443") || n.CanDial("[fd12::2]:9000") {
		t.Fatal("wrong host/port or routed target used as a managed peer")
	}
	ln, err := n.ListenTCP(1201)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = n.ListenTCP(1201); err == nil {
		t.Fatal("port assigned to two workers")
	}
	ln.Close()
	if _, err = ln.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatal("old listener did not close")
	}
	next, err := n.ListenTCP(1201)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if _, err = n.ListenTCP(1201); err == nil {
		t.Fatal("old lease disabled current worker")
	}
	n.close()
	if _, err = next.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatal("listener survived teardown")
	}
	if _, err = n.ListenTCP(1201); !errors.Is(err, net.ErrClosed) {
		t.Fatal("closed network reused")
	}
}

func TestWireGuardPeerValidation(t *testing.T) {
	p := sharedSite(t)
	for name, mutate := range map[string]func(*Profile){
		"empty":         func(p *Profile) { p.Peers = []Peer{} },
		"limit":         func(p *Profile) { p.Peers = make([]Peer, 65) },
		"mixed":         func(p *Profile) { p.Accept = []uint16{1100} },
		"mixed-key":     func(p *Profile) { p.PeerKey = p.Peers[0].PeerKey },
		"duplicate-key": func(p *Profile) { p.Peers[1].PeerKey = p.Peers[0].PeerKey },
		"duplicate-ip":  func(p *Profile) { p.Peers[0].Peer = p.Peers[1].Peer },
		"peer-shadowed": func(p *Profile) { p.Peers[0].Peer = netip.MustParseAddr("fd12::4") },
		"overlap-different-ports": func(p *Profile) {
			p.Peers[0].Endpoint = netip.MustParseAddrPort("127.0.0.1:12002")
			p.Peers[0].Dial = []netip.AddrPort{netip.MustParseAddrPort("[fd12::4]:8443")}
		},
		"public":           func(p *Profile) { p.Peers[1].Dial = []netip.AddrPort{netip.MustParseAddrPort("[2001:db8::2]:80")} },
		"mixed-family":     func(p *Profile) { p.Peers[0].Peer = netip.MustParseAddr("10.0.0.11") },
		"mapped":           func(p *Profile) { p.Peers[0].Peer = netip.MustParseAddr("::ffff:10.0.0.1") },
		"missing-endpoint": func(p *Profile) { p.Peers[1].Endpoint = netip.AddrPort{} },
		"bad-endpoint":     func(p *Profile) { p.Peers[1].Endpoint = netip.MustParseAddrPort("0.0.0.0:31000") },
		"missing-listen":   func(p *Profile) { p.ListenPort = 0 },
		"bad-psk":          func(p *Profile) { p.Peers[1].PresharedKey = "secret-material" },
		"bad-pub":          func(p *Profile) { p.Peers[1].PeerKey = "secret-material" },
		"no-grant":         func(p *Profile) { p.Peers[0].Accept = nil },
		"duplicate-accept": func(p *Profile) { p.Peers[0].Accept = []uint16{1200, 1200} },
		"grant-limit":      func(p *Profile) { p.Peers[1].Accept = make([]uint16, 4096) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := p
			bad.Peers = slices.Clone(p.Peers)
			mutate(&bad)
			n, err := start(bad)
			if err == nil {
				n.close()
				t.Fatal("invalid peer accepted")
			}
			if strings.Contains(err.Error(), p.PrivateKey) || strings.Contains(err.Error(), "secret-material") {
				t.Fatal("credential disclosed in error")
			}
		})
	}
}

func TestWireGuardPrivateFile(t *testing.T) {
	p := sharedSite(t)
	file := filepath.Join(t.TempDir(), "profiles.json")
	write := func(value any) {
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	reject := func() {
		t.Helper()
		ns, err := Load(file)
		if err == nil {
			ns.Close()
			t.Fatal("invalid WireGuard file accepted")
		}
		if strings.Contains(err.Error(), p.PrivateKey) {
			t.Fatal("key in error")
		}
	}
	write([]Profile{p})
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	copy := p
	copy.Name = "copy"
	write([]Profile{p, copy})
	reject()
	write([]map[string]any{{"private_key": p.PrivateKey, "peers": []map[string]string{{"unknown": p.PrivateKey}}}})
	reject()
	write([]Profile{p})
	if err := os.Chmod(file, 0400); err != nil {
		t.Fatal(err)
	}
	ns, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	ns.Close()
}
