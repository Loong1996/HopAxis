package driver

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func nicRule() *spec.NodeLimits {
	return &spec.NodeLimits{Dynamic: &spec.DynamicLimit{Interface: "wan0", TriggerMbps: 8, LimitMbps: 4, ReleaseMbps: 2, TriggerSeconds: 2, ReleaseSeconds: 3, BurstMS: 4, StepMbps: 2}}
}

func TestNICFeedbackWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rx, tx uint64 = 500000000, 900000000
		var readErr error
		m := &Manager{nodePolicy: newNodePolicy(nicRule()), readInterface: func(name string) (uint64, uint64, error) {
			if name != "wan0" {
				t.Fatalf("unexpected interface %q", name)
			}
			return rx, tx, readErr
		}}
		check := func(delay time.Duration, cap int, state string) {
			t.Helper()
			time.Sleep(delay)
			m.checkLimits(time.Now())
			r := m.LimitReport()
			n := r.NIC
			if n.State != state || n.CapMbps != cap || n.BurstBytes != cap*500 || n.Direction != "tx" ||
				(n.Error != "") != (state == "degraded") || r.UploadLimited != (cap < 8) || r.DownloadLimited != r.UploadLimited {
				t.Fatalf("want %s cap=%d, got %+v", state, cap, n)
			}
		}
		check(0, 8, "sampling")
		// RX and application writes do not trip a TX-only rule.
		rx += 2_100_000
		lane{dynamic: m.nodePolicy.up}.add(10_000_000)
		check(2*time.Second, 8, "normal")
		if n := m.LimitReport().NIC; n.RXRate != 1050000 || n.TXRate != 0 {
			t.Fatal(n)
		}
		tx += 2_000_000
		check(time.Second, 8, "normal")
		check(time.Second, 6, "reducing")
		old := m.LimitReport()
		tx += 750_001
		check(time.Second, 4, "limited")
		check(2*time.Second, 4, "limited")
		tx += 750_000
		check(3*time.Second, 6, "recovering")
		check(time.Second, 8, "normal")
		if old.NIC.CapMbps != 6 {
			t.Fatal("live state leaked into prior report")
		}
		readErr = errors.New("device missing")
		check(time.Second, 4, "degraded")
		readErr = nil
		check(time.Second, 4, "degraded")
		check(2*time.Second, 4, "limited")
		check(time.Second, 6, "recovering")
		tx = 0
		check(time.Second, 4, "degraded")
		check(6*time.Second, 4, "degraded")
		check(3*time.Second, 6, "recovering")
		check(time.Second, 8, "normal")
	})
}

func TestNICDirectionAndBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, direction := range []string{"rx", "max"} {
			d := nicRule()
			d.Dynamic.Direction = direction
			d.Dynamic.StepMbps = 0
			p := newNodePolicy(d)
			n := p.up.nic
			a, b := lane{dynamic: p.up}, lane{dynamic: p.down}
			if !a.packet(3000) || b.packet(1001) || !b.packet(1000) || b.packet(1) {
				t.Fatal("split budget or partial UDP grant")
			}
			time.Sleep(30 * time.Millisecond)
			if a.packet(4001) || !a.packet(4000) || b.packet(1) {
				t.Fatal("unbounded idle credit")
			}
			var rx, tx uint64
			tick := func() {
				n.tick(time.Now(), func(string) (uint64, uint64, error) { return rx, tx, nil })
				time.Sleep(time.Second)
			}
			tick()
			tx += 1_000_000
			tick()
			rx += 1_000_000
			tick()
			if n.report.State != "normal" {
				t.Fatalf("added directions instead of window max: %+v", n.report)
			}
			rx += 2_000_000
			tick()
			tick()
			if n.report.CapMbps != 7 {
				t.Fatalf("did not ramp down on RX: %+v", n.report)
			}
			ctx, cancel := context.WithCancel(t.Context())
			n.pending <- struct{}{}
			cancel()
			if e := a.wait(ctx, 100); !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			<-n.pending
		}
	})
}

func TestNICSharedLoopback(t *testing.T) {
	var calls atomic.Int64
	m := manager(t, Options{ReadInterface: func(name string) (uint64, uint64, error) {
		calls.Add(1)
		if name != "wan0" {
			return 0, 0, errors.New("wrong interface")
		}
		// Inject a lost sample while forwarding across real loopback sockets.
		return 0, 0, errors.New("missing")
	}})
	a := rule(t, "a", echo(t))
	b := rule(t, "b", a.Target)
	a.Meter, b.Meter = false, false
	apply(t, m, a, b)
	if calls.Load() != 0 || m.LimitReport() != nil || !slices.Contains(m.Capabilities(), spec.NICLimitFeature) {
		t.Fatal("unexpected default activity or missing capability")
	}
	a.NodeLimits = nicRule()
	b.NodeLimits = a.NodeLimits
	apply(t, m, a, b)
	if r := m.LimitReport(); r.NIC.State != "degraded" || r.NIC.CapMbps != 4 {
		t.Fatalf("failed to protect on baseline error: %+v", r)
	}
	c, d := dial(t, "tcp4", endpoint(a)), dial(t, "tcp4", endpoint(b))
	defer c.Close()
	defer d.Close()
	payload := make([]byte, 125000)
	done := make(chan error, 2)
	start := time.Now()
	go func() { done <- roundtrip(c, payload) }()
	go func() { done <- roundtrip(d, payload) }()
	for range 2 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	elapsed := time.Since(start)
	t.Logf("two TCP listeners, combined upload and download %.2f Mbit/s", 4/elapsed.Seconds())
	if elapsed < 850*time.Millisecond || len(m.Stats()) != 0 {
		t.Fatalf("shared cap bypassed or metering changed: %v", elapsed)
	}
	u := dial(t, "udp4", endpoint(a))
	defer u.Close()
	time.Sleep(20 * time.Millisecond)
	if _, err := u.Write(make([]byte, 2001)); err != nil {
		t.Fatal(err)
	}
	if err := roundtrip(u, []byte("marker")); err != nil {
		t.Fatal(err)
	}
	a.NodeLimits, b.NodeLimits = nil, nil
	apply(t, m, a, b)
	if m.LimitReport() != nil {
		t.Fatal("NIC policy persisted after disable")
	}
}

func TestNICUnavailable(t *testing.T) {
	m := manager(t, Options{})
	if slices.Contains(m.Capabilities(), spec.NICLimitFeature) {
		t.Fatal("advertised unsupported sampling")
	}
	l := rule(t, "a", echo(t))
	l.NodeLimits = nicRule()
	if err := m.Apply(t.Context(), []spec.Listener{l}); err == nil {
		t.Fatal("applied without support")
	}
}
