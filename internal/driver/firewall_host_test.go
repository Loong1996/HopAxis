package driver

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestHostFirewallRejectsBeforeOpeningTables(t *testing.T) {
	h := NewHostFirewall(Options{EnableNFT: true, EnableIPTables: true, DataDir: t.TempDir()}, map[int]bool{23000: true})
	for _, port := range []int{0, -1, 22, 2222, 9800, 9810, 23000, 65536} {
		rule := spec.FirewallRule{ID: "n", Driver: "nftables", Port: port, Protocol: "tcp", Bind: "127.0.0.1", Target: "192.0.2.2:80", Allow: []string{"192.0.2.1"}}
		if _, e := h.prepare(rule, Gate{}); e == nil {
			t.Fatal("protected port", port)
		}
	}
	if _, e := h.Apply(context.Background(), nil, map[string]Gate{"extra": {}}); e == nil {
		t.Fatal("unexpected gate")
	}
	if h.m.nft != nil || h.m.ipt != nil {
		t.Fatal("rules touched")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

type testFirewallLink struct {
	p       *spec.HostPermit
	discard bool
	rows    []Reading
}

func (f *testFirewallLink) Apply(_ context.Context, p *spec.HostPermit, _ []spec.FirewallRule, _ map[string]Gate) ([]Reading, error) {
	f.p = p
	return f.rows, nil
}
func (f *testFirewallLink) Discard(_ context.Context, p *spec.HostPermit) ([]Reading, error) {
	if p != f.p || p == nil {
		return nil, errors.New("wrong grant")
	}
	f.discard = true
	return f.rows, nil
}
func (f *testFirewallLink) Sample() ([]Reading, error) { return f.rows, nil }
func (f *testFirewallLink) Health() error              { return nil }
func (f *testFirewallLink) Status(string) (spec.KernelStatus, bool) {
	return spec.KernelStatus{State: "ready"}, true
}

func TestHostFirewallCounterAndAbort(t *testing.T) {
	p := &spec.HostPermit{Generation: 2}
	f := &testFirewallLink{}
	m := Manager{counters: map[string]*counter{}}
	if !m.AttachFirewall(f) {
		t.Fatal("link unavailable")
	}
	ctx := context.Background()
	next := map[string]*config{"r": {Listener: spec.Listener{ID: "r", Driver: "nftables", Meter: true}}}
	c := &counter{epoch: "day", ipBytes: true}
	counters := map[string]*counter{"r": c}
	if err := m.syncFirewall(ctx, next, counters); err == nil || f.p != nil {
		t.Fatal("unsigned apply")
	}
	if err := m.syncFirewall(WithFirewallPermit(ctx, p), next, counters); err != nil {
		t.Fatal(err)
	}
	m.counters = counters
	f.rows = []Reading{{Epoch: c.epoch, RX: 25, TX: 12}}
	m.sampleFirewall()
	m.sampleFirewall()
	if c.rx.Load() != 25 || c.tx.Load() != 12 {
		t.Fatal("duplicate samples")
	}
	f.rows[0].RX += 4
	if err := m.syncFirewall(WithFirewallPermit(ctx, nil), nil, nil); err != nil {
		t.Fatal(err)
	}
	if !f.discard || m.remote.active || len(m.remote.samples) != 0 || c.rx.Load() != 29 {
		t.Fatal("rollback lost final counters")
	}
}

func TestTrustedWGPeerOptionalLocalCeiling(t *testing.T) {
	const key = "HOPAXIS_MANAGED_WG_PEERS"
	t.Setenv(key, "")
	ip := netip.MustParseAddr("192.0.2.1")
	v6 := netip.MustParseAddr("2001:db8::1")
	if trustedWGPeer(ip) {
		t.Fatal("blank list must not expand")
	}
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if !trustedWGPeer(ip) || !trustedWGPeer(v6) {
		t.Fatal("approved member blocked")
	}
	for _, bad := range []string{"::1", "0.0.0.0", "::ffff:192.0.2.1", "127.0.0.1", "224.0.0.1", "fe80::1%eth0"} {
		if trustedWGPeer(netip.MustParseAddr(bad)) {
			t.Fatal("unsafe member", bad)
		}
	}
	t.Setenv(key, "192.0.2.0/25,2001:db8::1")
	if !trustedWGPeer(v6) || !trustedWGPeer(ip) || trustedWGPeer(netip.MustParseAddr("192.0.2.200")) {
		t.Fatal("local scope not enforced")
	}
}
