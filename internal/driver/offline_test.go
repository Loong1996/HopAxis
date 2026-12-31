package driver

import (
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestContinuityLossAndRecovery(t *testing.T) {
	m := manager(t, Options{})
	dest := echo(t)
	a := rule(t, "entry", dest)
	b := rule(t, "relay", dest)
	b.Role = "transit"
	b.ServiceID = ""
	apply(t, m, a, b)
	policy := spec.OfflinePolicy{Mode: "stop", AfterSeconds: 30}
	if err := m.SetOfflinePolicy(policy, true); err != nil {
		t.Fatal(err)
	}
	// A stale timer callback must recheck the renewed deadline.
	m.checkOffline()
	if m.OfflineRestricted() {
		t.Fatal("premature activation")
	}
	tcp := dial(t, "tcp", endpoint(a))
	defer tcp.Close()
	udp := dial(t, "udp", endpoint(a))
	defer udp.Close()
	if roundtrip(tcp, []byte("tcp")) != nil || roundtrip(udp, []byte("udp")) != nil {
		t.Fatal("not open")
	}
	m.mu.Lock()
	m.slots.offline.deadline = time.Now().Add(-time.Second)
	m.slots.offline.timer.Stop()
	m.mu.Unlock()
	m.checkOffline()
	if !m.OfflineRestricted() {
		t.Fatal("policy did not arm")
	}
	tcp.SetDeadline(time.Now().Add(500 * time.Millisecond))
	udp.SetDeadline(time.Now().Add(200 * time.Millisecond))
	if roundtrip(tcp, []byte("stop")) == nil || roundtrip(udp, []byte("stop")) == nil {
		t.Fatal("existing session continued")
	}
	for _, network := range []string{"udp", "tcp"} {
		c := dial(t, network, endpoint(a))
		c.SetDeadline(time.Now().Add(150 * time.Millisecond))
		if roundtrip(c, []byte("stop")) == nil {
			t.Fatalf("new %s connection admitted", network)
		}
		c.Close()
	}
	ping(t, endpoint(b), 17)
	if err := m.SetOfflinePolicy(policy, true); err != nil {
		t.Fatal(err)
	}
	ping(t, endpoint(a), 17)
	if err := m.SetOfflinePolicy(spec.OfflinePolicy{Mode: "continue"}, true); err != nil {
		t.Fatal(err)
	}
	m.checkOffline()
	if m.OfflineRestricted() {
		t.Fatal("stale timer reactivated")
	}
}

func TestContinuityRateAndBypass(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "metered", echo(t))
	apply(t, m, a)
	policy := spec.OfflinePolicy{Mode: "limit", AfterSeconds: 30, Mbps: 1}
	if err := m.SetOfflinePolicy(policy, false); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	c := dial(t, "tcp", endpoint(a))
	defer c.Close()
	if err := roundtrip(c, make([]byte, 96<<10)); err != nil {
		t.Fatal(err)
	}
	// Both directions must draw from one 1 Mbit/s bucket, even after
	// allowing a full 65535-byte burst.
	if d := time.Since(start); d < 950*time.Millisecond {
		t.Fatalf("limit bypassed: %s", d)
	}
	if err := m.SetOfflinePolicy(policy, true); err != nil {
		t.Fatal(err)
	}
	if m.OfflineRestricted() {
		t.Fatal("stale restriction")
	}
	for _, d := range []string{"nftables", "iptables"} {
		direct := a
		direct.Driver = d
		if _, err := m.prepareAccess(direct, nil); err == nil {
			t.Fatal("direct NAT admitted with an active policy")
		}
	}
	ping(t, endpoint(a), 128)
}
