package wgtunnel

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestGOSTWGRequiresExistingPeerPorts(t *testing.T) {
	p := sharedSite(t)
	for _, ports := range [][]uint16{{0}, {443}, {1200}, {9000, 9000}} {
		bad := p
		bad.Peers = slices.Clone(p.Peers)
		bad.Peers[1].GOSTTCP = ports
		if n, err := start(bad); err == nil {
			n.close()
			t.Fatalf("granted unapproved or duplicate endpoint %v", ports)
		}
	}
	p.Peers[1].GOSTTCP = []uint16{1201, 9000}
	n, err := start(p)
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	peer := p.Peers[1].Peer
	if n.CanAcceptGOST(p.Peers[0].Peer, 1201) || n.CanAcceptGOST(peer, 1202) || !n.CanAcceptGOST(peer, 1201) ||
		!n.CanDialGOST("[fd12::3]:9000") || n.CanDialGOST("[fd12::4]:443") || n.CanDialGOST("[fd12::3]:1201") {
		t.Fatal("a GOST port escaped its direction, peer, or local grant")
	}
	in := spec.GOSTWGGrant(p.Name, peer, netip.AddrPortFrom(p.Local, 1201), true)
	out := spec.GOSTWGGrant(p.Name, p.Local, netip.AddrPortFrom(peer, 9000), false)
	if len(n.grants) != 2 || n.grants[in] == "" || n.grants[out] == "" || n.grants[in] == n.grants[out] {
		t.Fatal("invalid directional WG evidence")
	}
}
