package driver

import (
	"context"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAdaptiveWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newNodePolicy(&spec.NodeLimits{Dynamic: &spec.DynamicLimit{TriggerMbps: 8, LimitMbps: 4, ReleaseMbps: 2, TriggerSeconds: 2, ReleaseSeconds: 4}})
		a, b := lane{dynamic: p.up}, lane{dynamic: p.up}
		a.add(1200000)
		time.Sleep(time.Second)
		p.up.tick(time.Now())
		if p.up.cap() != nil {
			t.Fatal("short burst tripped policy")
		}
		b.add(800000)
		time.Sleep(time.Second)
		p.up.tick(time.Now())
		if p.down.cap() != nil || p.up.cap() == nil || !a.packet(5000) || b.packet(10) {
			t.Fatal("independent trigger or shared cap failed")
		}
		b.add(1500000)
		time.Sleep(4 * time.Second)
		p.up.tick(time.Now())
		if p.up.cap() == nil {
			t.Fatal("released above recovery threshold")
		}
		time.Sleep(4 * time.Second)
		p.up.tick(time.Now())
		if p.up.cap() != nil {
			t.Fatal("did not recover at idle")
		}
	})
}
func TestLimitsDistinctIPs(t *testing.T) {
	flow := flow{clients: newAdmissions(3, 1)}
	w := worker{ctx: context.Background(), flow: flow, cfg: &config{Listener: spec.Listener{ID: "entry", Role: "entry"}}, slots: newSlots()}
	t.Cleanup(w.ingress.retire)
	a := netip.MustParseAddr("192.0.2.1")
	b := netip.MustParseAddr("192.0.2.2")
	_, first, ok := w.admit(a)
	if !ok {
		t.Fatal("first address rejected")
	}
	_, second, ok := w.admit(a)
	if !ok {
		t.Fatal("same address rejected")
	}
	if _, _, ok = w.admit(b); ok {
		t.Fatal("second address exceeded limit")
	}
	first.close()
	if _, _, ok = w.admit(b); ok {
		t.Fatal("IP released while still active")
	}
	second.close()
	_, last, ok := w.admit(b)
	if !ok {
		t.Fatal("IP leaked")
	}
	last.close()
}
func TestLimitsSharedTCPUDP(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "a", echo(t))
	a.NodeLimits = &spec.NodeLimits{MaxConnections: 1}
	apply(t, m, a)
	b := rule(t, "b", a.Target)
	b.NodeLimits = a.NodeLimits
	apply(t, m, a, b)
	c := dial(t, "tcp4", endpoint(a))
	if err := roundtrip(c, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	udp := dial(t, "udp4", endpoint(b))
	defer udp.Close()
	udp.SetDeadline(time.Now().Add(150 * time.Millisecond))
	if err := roundtrip(udp, []byte("blocked")); err == nil {
		t.Fatal("UDP session bypassed node limit")
	}
	if r := m.LimitReport(); r.Connections != 1 || r.IPs != 1 {
		t.Fatalf("invalid count %+v", r)
	}
	c.Close()
	waitFor(t, func() bool { return m.LimitReport().Connections == 0 }, 2*time.Second)
	udp.SetDeadline(time.Now().Add(2 * time.Second))
	if err := roundtrip(udp, []byte("after")); err != nil {
		t.Fatal(err)
	}
}
func TestEntryExpiry(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "expires", echo(t))
	a.Limits = &spec.ServiceLimits{ExpiresAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}
	apply(t, m, a)
	c := dial(t, "tcp4", endpoint(a))
	defer c.Close()
	if e := roundtrip(c, []byte("not allowed")); e == nil {
		t.Fatal("expired service forwarded")
	}
	if m.LimitReport().Entries[0].Paused != "expired" {
		t.Fatal("did not report expiry")
	}
	a.Limits.ExpiresAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	apply(t, m, a)
	ping(t, endpoint(a), 512)
}

func TestQuotaRetainedAfterRebindAndRestart(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	options := Options{LimitDB: db.DB}
	first, exit := tunnelPair(t, "both")
	second := rule(t, "other", first.Target)
	second.Driver = "gost"
	second.Tunnel = first.Tunnel
	first.Limits = &spec.ServiceLimits{QuotaBytes: 4000, MultiplierMilli: 2000, Direction: "total"}
	first.Meter = false
	ix, m := manager(t, Options{}), manager(t, options)
	apply(t, ix, exit)
	apply(t, m, first, second)
	ping(t, endpoint(first), 500)
	if len(m.Stats()) != 1 {
		t.Fatal("quota changed optional traffic metering")
	}
	if entry := m.LimitReport().Entries[0]; entry.Paused != "quota" || entry.UsedBytes != 4000 {
		t.Fatal(entry)
	}
	denied := dial(t, "tcp4", endpoint(first))
	defer denied.Close()
	if err := roundtrip(denied, []byte("blocked")); err == nil {
		t.Fatal("exceeded quota")
	}
	ping(t, endpoint(second), 100)
	first.Port = freePort(t)
	apply(t, m, first, second)
	if m.LimitReport().Entries[0].Paused != "quota" {
		t.Fatal("rebind reset quota")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	restored := manager(t, options)
	apply(t, restored, first)
	if entry := restored.LimitReport().Entries[0]; entry.Paused != "quota" || entry.UsedBytes != 4000 {
		t.Fatal(entry)
	}
	first.Limits.QuotaBytes = 16000
	apply(t, restored, first)
	ping(t, endpoint(first), 100)
	if restored.LimitReport().Entries[0].UsedBytes != 4800 {
		t.Fatal("quota didn't resume or retain old usage")
	}
}
func TestQuotaDirectionAndReset(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	m := manager(t, Options{LimitDB: db.DB})
	base := time.Date(2024, 2, 28, 23, 59, 0, 0, time.UTC)
	for _, tc := range []struct {
		direction string
		amount    uint64
	}{{"total", 500}, {"upload", 300}, {"download", 200}, {"max", 300}} {
		g, err := m.guardFor(&config{Listener: spec.Listener{ID: tc.direction, Limits: &spec.ServiceLimits{QuotaBytes: 1000, Direction: tc.direction, Reset: "monthly", ResetDay: 31}}})
		if err != nil {
			t.Fatal(err)
		}
		g.grant(base, false, false, 300)
		g.grant(base, true, true, 200)
		if g.state(base).UsedBytes != tc.amount {
			t.Fatal(tc)
		}
		if g.state(base.Add(time.Minute)).UsedBytes != 0 {
			t.Fatal("no reset on leap day")
		}
	}
}
func TestQuotaConcurrentGrants(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	m := manager(t, Options{LimitDB: db.DB})
	g, err := m.guardFor(&config{Listener: spec.Listener{ID: "atomic", Limits: &spec.ServiceLimits{QuotaBytes: 4096}}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var sum atomic.Uint64
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() { n, _ := g.grant(now, i%2 == 0, false, 500); sum.Add(uint64(n)) })
	}
	wg.Wait()
	if sum.Load() != 4096 {
		t.Fatal(sum.Load())
	}
}

func TestAdaptiveRealFlowsNoMeter(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "first", echo(t))
	a.Meter = false
	a.NodeLimits = &spec.NodeLimits{Dynamic: &spec.DynamicLimit{TriggerMbps: 2, LimitMbps: 1, ReleaseMbps: 0, TriggerSeconds: 2, ReleaseSeconds: 3}}
	apply(t, m, a)
	b := rule(t, "second", a.Target)
	b.Meter = false
	b.NodeLimits = a.NodeLimits
	apply(t, m, a, b)
	for _, l := range []spec.Listener{a, b} {
		c := dial(t, "tcp4", endpoint(l))
		if err := roundtrip(c, make([]byte, 260000)); err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	m.mu.Lock()
	p := m.nodePolicy
	m.checkLimits(p.up.start.Add(2 * time.Second))
	m.mu.Unlock()
	r := m.LimitReport()
	if !r.UploadLimited || !r.DownloadLimited || len(m.Stats()) != 0 {
		t.Fatalf("shaping without traffic collection %+v", r)
	}
	m.mu.Lock()
	m.checkLimits(p.up.start.Add(3 * time.Second))
	m.mu.Unlock()
	r = m.LimitReport()
	if r.UploadLimited || r.DownloadLimited {
		t.Fatal("didn't recover")
	}
}

func TestQuotaClosedStorageFailsSafe(t *testing.T) {
	db, err := persist.Open(t.TempDir(), "node", "")
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Options{LimitDB: db.DB})
	if err != nil {
		t.Fatal(err)
	}
	a := rule(t, "guard", echo(t))
	a.Limits = &spec.ServiceLimits{QuotaBytes: 100000}
	apply(t, m, a)
	db.Close()
	c := dial(t, "tcp4", endpoint(a))
	if err := roundtrip(c, []byte("blocked")); err == nil {
		t.Fatal("forwarded after storage fault")
	}
	c.Close()
	if e := m.LimitReport().Entries[0]; e.Paused != "storage" {
		t.Fatal(e)
	}
	if m.Close() == nil {
		t.Fatal("failed to report storage error")
	}
}
