package driver

import (
	"net"
	"net/netip"
	"os"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

func TestManagedWGIsolated(t *testing.T) {
	priv, _ := wgKeyPair(t)
	_, peer := wgKeyPair(t)
	local := netip.MustParseAddr("10.91.4.1")
	addr := netip.MustParseAddr("10.91.4.2")
	p := wgtunnel.Profile{Name: "manual", Local: local, PrivateKey: priv, Peers: []wgtunnel.Peer{{Peer: addr, PeerKey: peer, Accept: []uint16{21860}}}, ListenPort: uint16(freePort(t))}
	m := wgManager(t, p)
	path := os.Getenv("HOPAXIS_WG_FILE")
	before, _ := os.ReadFile(path)
	t.Setenv("HOPAXIS_ALLOW_MANAGED_WG", "1")
	if !m.WGReserved("manual") || m.SetManagedWG("manual", &p) == nil {
		t.Fatal("static profile overwritten")
	}
	if err := m.SetManagedWG("manual", nil); err != nil || m.wire["manual"] == nil {
		t.Fatal("static profile removed")
	}
	p.Name = "managed"
	p.ManagedVersion = 11
	p.Peers[0].Endpoint = netip.MustParseAddrPort("127.0.0.1:21001")
	p.Peers[0].Dial = []netip.AddrPort{netip.AddrPortFrom(addr, 21861)}
	t.Setenv("HOPAXIS_MANAGED_WG_PEERS", "")
	if err := m.SetManagedWG(p.Name, &p); err == nil || err.Error() != "endpoint" {
		t.Fatal("unapproved endpoint", err)
	}
	t.Setenv("HOPAXIS_MANAGED_WG_PEERS", "127.0.0.1")
	manual := p.ListenPort
	p.ListenPort = uint16(freePort(t))
	if err := m.SetManagedWG(p.Name, &p); err == nil || err.Error() != "conflict" {
		t.Fatal("reused an existing network's local address")
	}
	p.Local = netip.MustParseAddr("10.91.4.3")
	p.ListenPort = manual
	if err := m.SetManagedWG(p.Name, &p); err == nil || err.Error() != "conflict" {
		t.Fatal("manual network UDP port accepted")
	}
	occupied, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	p.ListenPort = uint16(occupied.LocalAddr().(*net.UDPAddr).Port)
	if err := m.SetManagedWG(p.Name, &p); err == nil || err.Error() != "start" {
		t.Fatal("unrelated occupied UDP port accepted", err)
	}
	p.ListenPort = uint16(freePort(t))
	if err := m.SetManagedWG(p.Name, &p); err != nil {
		t.Fatal(err)
	}
	collision := rule(t, "busy", echo(t))
	collision.Port = int(p.ListenPort)
	if err := m.Apply(t.Context(), []spec.Listener{collision}); err == nil {
		t.Fatal("UDP listener overlapped a managed transport")
	}
	bad := p
	bad.MTU = 1800
	if err := m.SetManagedWG(p.Name, &bad); err == nil || m.wire[p.Name] == nil {
		t.Fatal("missing rollback")
	}
	if e := m.BlockManagedWG(p.Name); e != nil {
		t.Fatal(e)
	}
	if !m.managedWG[p.Name].Blocked {
		t.Fatal("blocked state not retained")
	}
	if e := m.SetManagedWG(p.Name, nil); e != nil {
		t.Fatal(e)
	}
	if b, _ := os.ReadFile(path); string(b) != string(before) || !m.wire["manual"].CanAccept(addr, 21860) {
		t.Fatal("original changed")
	}
}
