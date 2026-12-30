package driver

import (
	"net/netip"
	"os"
	"testing"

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
	if err := m.SetManagedWG(p.Name, &p); err == nil {
		t.Fatal("occupied UDP port accepted")
	}
	p.ListenPort = uint16(freePort(t))
	if err := m.SetManagedWG(p.Name, &p); err != nil {
		t.Fatal(err)
	}
	bad := p
	bad.MTU = 1800
	if err := m.SetManagedWG(p.Name, &bad); err == nil || m.wire[p.Name] == nil {
		t.Fatal("missing rollback")
	}
	if e := m.BlockManagedWG(p.Name); e != nil {
		t.Fatal(e)
	}
	if e := m.SetManagedWG(p.Name, nil); e != nil {
		t.Fatal(e)
	}
	if b, _ := os.ReadFile(path); string(b) != string(before) || !m.wire["manual"].CanAccept(addr, 21860) {
		t.Fatal("original changed")
	}
}
