package node

import (
	"net/netip"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestManagedWGRevocationRestart(t *testing.T) {
	t.Setenv("HOPAXIS_ALLOW_MANAGED_WG", "1")
	t.Setenv("HOPAXIS_MANAGED_WG_PEERS", "127.0.0.1")
	t.Setenv("HOPAXIS_WG_FILE", "")
	dir := t.TempDir()
	n := meterNode(t, dir)
	peer := meterNode(t, t.TempDir())
	operate := func(c spec.ManagedWGCommand, want string) spec.ManagedWGReceipt {
		t.Helper()
		v, e := n.applyManagedWG(c)
		if e != nil || v.State != want {
			t.Fatalf("%s, want %s, got %s (%s) %v", c.Action, want, v.State, v.Reason, e)
		}
		return v
	}
	base := spec.ManagedWGCommand{Name: "test", Action: "prepare", Version: 1, Epoch: 1}
	a := operate(base, "prepared")
	b, e := peer.applyManagedWG(base)
	if e != nil || b.State != "prepared" {
		t.Fatal(e, b.State)
	}
	profile := base
	profile.Action = "apply"
	profile.Public = a.Public
	profile.Local = netip.MustParseAddr("10.90.7.1")
	profile.Peers = []spec.ManagedWGPeer{{Node: "b", Public: b.Public, Address: netip.MustParseAddr("10.90.7.2"),
		Endpoint: netip.MustParseAddrPort("127.0.0.1:23894"), Dial: []uint16{14101}}}
	operate(profile, "active")
	operate(profile, "active")
	altered := profile
	altered.MTU = 1300
	operate(altered, "failed")
	stop := base
	stop.Action = "block"
	stop.Version++
	operate(stop, "blocked")
	profile.Version = stop.Version
	operate(profile, "failed")
	base.Version = stop.Version
	operate(base, "failed")
	n.driver.Close()
	if err := n.db.Close(); err != nil {
		t.Fatal(err)
	}
	n.db = nil
	n = meterNode(t, dir)
	if e = n.restoreManagedWG(); e != nil {
		t.Fatal(e)
	}
	if len(n.managedWG.receipts) != 1 || n.managedWG.receipts[0].State != "blocked" {
		t.Fatal("missing durable block")
	}
	operate(profile, "failed")
	base.Version++
	operate(base, "failed")
	base.Epoch = base.Version
	reissued := operate(base, "prepared")
	if reissued.Public == a.Public {
		t.Fatal("fresh grant reused an earlier identity")
	}
	profile.Version, profile.Epoch, profile.Public = base.Version, base.Epoch, reissued.Public
	operate(profile, "active")
	operate(stop, "failed")
	profile.Version++
	profile.Action = "remove"
	operate(profile, "removed")
	operate(base, "failed")
}
