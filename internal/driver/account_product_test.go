package driver

import (
	"bytes"
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAccountProductLocalDataPlane(t *testing.T) {
	target := echo(t)
	for _, id := range []string{"entry-a", "entry-b"} {
		m := manager(t, Options{})
		l := rule(t, id, target)
		l.Limits = &spec.ServiceLimits{ProductRate: spec.ProductRate{RateMode: "shared", RateShares: 2, TriggerMbps: 2, LimitMbps: 1, ReleaseMbps: 0, TriggerSeconds: 1, ReleaseSeconds: 1, CooldownSeconds: 4}}
		apply(t, m, l)
		tcp := dial(t, "tcp", endpoint(l))
		defer tcp.Close()
		if err := roundtrip(tcp, bytes.Repeat([]byte("x"), 150000)); err != nil {
			t.Fatal(err)
		}
		// Use the actual successful TCP writes and advance just the sampler.
		m.mu.Lock()
		g := m.running[id].flow.up.account.product
		at := g.start.Add(time.Second)
		m.checkLimits(at)
		m.mu.Unlock()
		if report := m.LimitReport(); report == nil || len(report.Entries) != 1 || !report.Entries[0].ProductLimited || report.Entries[0].ProductBPS != 62500 {
			t.Fatal("shared cap", report)
		}
		udp := dial(t, "udp", endpoint(l))
		defer udp.Close()
		udp.SetDeadline(time.Now().Add(150 * time.Millisecond))
		if roundtrip(udp, bytes.Repeat([]byte("q"), 32000)) == nil {
			t.Fatal("UDP escaped new bidirectional cap")
		}
		start := time.Now()
		if err := roundtrip(tcp, bytes.Repeat([]byte("x"), 12000)); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) < 200*time.Millisecond {
			t.Fatal("established TCP did not use shared cap")
		}
		m.mu.Lock()
		m.checkLimits(at.Add(2 * time.Second))
		early := g.cap() == nil
		m.checkLimits(at.Add(4 * time.Second))
		m.mu.Unlock()
		if early || g.cap() != nil {
			t.Fatal("cooldown or recovery window ignored")
		}
		m.SetAccountLimits([]spec.AccountLimit{{Pool: id, Entries: []string{id}, AccountThresholds: spec.AccountThresholds{Expires: time.Now().Unix() - 1}}})
		if roundtrip(tcp, []byte("expired")) == nil || !m.AccountLimitReport().Pools[0].Paused {
			t.Fatal("expired account still serving")
		}
	}
}
func TestAccountActiveIPThresholds(t *testing.T) {
	var clients clientRegistry
	limits := spec.AccountLimit{MaxIPs: 1, MaxConnections: 4, Entries: []string{"a", "b"}, AccountThresholds: spec.AccountThresholds{ActiveSeconds: 5, ActiveBytes: 100}}
	clients.replace([]spec.AccountLimit{limits})
	admit := func(entry, ip string) (*lease, context.Context) {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		l := &lease{addr: netip.MustParseAddr(ip), cancel: cancel}
		g := accountGate{entry: entry, sessions: &clients}
		if !g.admit(l) {
			t.Fatal("rejected provisional connection")
		}
		return l, ctx
	}
	first, _ := admit("a", "127.0.0.1")
	second, _ := admit("b", "127.0.0.1")
	other, ctx := admit("b", "127.0.0.2")
	first.payload(true, 50)
	if n, c, _ := clients.counts("a"); n != 0 || c != 3 {
		t.Fatal("short flows counted as active", n, c)
	}
	second.payload(false, 50)
	if n, _, _ := clients.counts("a"); n != 1 || ctx.Err() == nil {
		t.Fatal("cross-rule qualification or eviction failed")
	}
	first.close()
	second.close()
	other.close()
	x, _ := admit("a", "127.0.0.3")
	clients.refresh(time.Now().Add(6 * time.Second))
	if n, _, _ := clients.counts("a"); n != 1 {
		t.Fatal("duration not recognized")
	}
	x.close()
	// Splitting into short sequential sessions must not evade byte accounting.
	y, _ := admit("a", "127.0.0.4")
	y.payload(false, 70)
	y.close()
	z, _ := admit("b", "127.0.0.4")
	z.payload(true, 30)
	if n, _, _ := clients.counts("a"); n != 1 {
		t.Fatal("lost recent bytes on reconnect")
	}
	z.close()
}

func TestAccountUnmeteredDeadline(t *testing.T) {
	m := manager(t, Options{})
	l := rule(t, "ss-unmetered", echo(t))
	l.Meter = false
	apply(t, m, l)
	tcp := dial(t, "tcp", endpoint(l))
	defer tcp.Close()
	if e := roundtrip(tcp, []byte("open")); e != nil {
		t.Fatal(e)
	}
	m.SetAccountLimits([]spec.AccountLimit{{Pool: "account", Entries: []string{l.ID}, AccountThresholds: spec.AccountThresholds{Expires: 1}}})
	if roundtrip(tcp, []byte("expired")) == nil {
		t.Fatal("unmetered service escaped account expiry")
	}
	sample := m.AccountLimitReport().Pools[0]
	if sample.Entries != 1 || !sample.Paused || sample.Bytes != 0 {
		t.Fatal(sample)
	}
}

func TestAccountManagedNetfilterProduct(t *testing.T) {
	for _, name := range []string{"iptables-managed", "nftables-managed"} {
		c := &config{Listener: spec.Listener{ID: "entry", ServiceID: "billing", Role: "entry", Meter: true, Driver: name, Limits: &spec.ServiceLimits{ProductRate: spec.ProductRate{TriggerMbps: 2, TriggerSeconds: 1, LimitMbps: 1, ReleaseSeconds: 1}}}}
		if e := prepareLimits(c); e != nil {
			t.Fatal(e)
		}
		m := &Manager{}
		f := newFlow(ceilings{}, 0, 0, m.counterFor(c))
		m.attachAccountLimit(&f, c)
		g := f.up.account.product
		f.up.add(200000)
		f.down.add(100000)
		g.tick(g.start.Add(time.Second))
		if g.cap() == nil || g.total() != 300000 {
			t.Fatal("managed NAT payload not counted once", name)
		}
	}
}

func TestAccountProductRestartCooldown(t *testing.T) {
	m := manager(t, Options{})
	l := rule(t, "paid", echo(t))
	l.Limits = &spec.ServiceLimits{ProductRate: spec.ProductRate{TriggerMbps: 2, LimitMbps: 1, TriggerSeconds: 1, ReleaseSeconds: 1, CooldownSeconds: 60}}
	apply(t, m, l)
	m.mu.Lock()
	g := m.running[l.ID].flow.up.account.product
	g.up.Add(500000)
	m.checkLimits(g.start.Add(time.Second))
	m.mu.Unlock()
	apply(t, m)
	m.SetAccountLimits(nil)
	apply(t, m, l)
	if !m.LimitReport().Entries[0].ProductLimited {
		t.Fatal("restart cleared cooldown")
	}
	apply(t, m)
	l.ServiceID = "unrelated"
	apply(t, m, l)
	if m.LimitReport().Entries[0].ProductLimited {
		t.Fatal("cooldown transferred to another service")
	}
}
