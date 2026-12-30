package driver

import (
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Revocation removes even unsent rows. A stream which was already wrapped
// when collection was authorized must continue forwarding without recording.
func TestSourceStatsRevocationDuringFlow(t *testing.T) {
	m := manager(t, Options{})
	l := rule(t, "edge", echo(t))
	apply(t, m, l)
	m.SetSourcePolicy(&spec.SourcePolicy{Session: "first", Ticket: "one"})
	defer m.SetSourcePolicy(nil)
	c := dial(t, "tcp", endpoint(l))
	defer c.Close()
	body := []byte("local test")
	if err := roundtrip(c, body); err != nil {
		t.Fatal(err)
	}
	a := &m.slots.sources
	waitFor(t, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return len(a.rows) == 1
	}, time.Second)
	m.SetSourcePolicy(nil)
	if err := roundtrip(c, body); err != nil {
		t.Fatal(err)
	}
	ping(t, endpoint(l), 10)
	if m.SourceReport() != nil || a.active.Load() {
		t.Fatal("revoked grant reused")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.rows != nil || a.timer != nil || a.policy != (spec.SourcePolicy{}) {
		t.Fatal("retained revoked diagnostics")
	}
}

// Keep the full production deadline. This deliberately slow integration
// check complements the default tests, which also force the expired state.
func TestSourceStatsRealDeadline(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_SOURCE_DEADLINE") != "1" {
		t.Skip("set HOPAXIS_TEST_SOURCE_DEADLINE=1 to wait for the real 15 s lease")
	}
	m := manager(t, Options{})
	l := rule(t, "edge", echo(t))
	apply(t, m, l)
	start := time.Now()
	m.SetSourcePolicy(&spec.SourcePolicy{Session: "first", Ticket: "one"})
	defer m.SetSourcePolicy(nil)
	a := &m.slots.sources
	ping(t, endpoint(l), 32)
	a.mu.Lock()
	deadline := a.until
	a.mu.Unlock()
	if d := deadline.Sub(start); d < 15*time.Second || d > 15100*time.Millisecond {
		t.Fatalf("unexpected diagnostic lease %v", d)
	}
	// No further controller messages. Expiry must clean retained rows
	// without new traffic, a status query, or an explicit stop command.
	waitFor(t, func() bool { return !a.active.Load() }, 17*time.Second)
	if time.Now().Before(deadline) {
		t.Fatal("lease ended early")
	}
	t.Logf("unattended grant expired after %v", time.Since(start))
	a.mu.Lock()
	retained := a.rows != nil || a.timer != nil || a.policy != (spec.SourcePolicy{})
	a.mu.Unlock()
	if retained {
		t.Fatal("unattended diagnostics retained")
	}
	ping(t, endpoint(l), 32)
	if m.SourceReport() != nil {
		t.Fatal("traffic renewed an expired grant")
	}
}

func TestSourceStatsLoopback(t *testing.T) {
	m := manager(t, Options{})
	l := rule(t, "edge", echo(t))
	apply(t, m, l)
	ping(t, endpoint(l), 30)
	if m.SourceReport() != nil {
		t.Fatal("collected before opt-in")
	}
	m.SetSourcePolicy(&spec.SourcePolicy{Session: "a", Ticket: "one"})
	defer m.SetSourcePolicy(nil)
	ping(t, endpoint(l), 23)
	a := &m.slots.sources
	waitFor(t, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.rows[sourceKey{netip.MustParseAddr("127.0.0.1"), "edge"}] == (sourceCounts{46, 46})
	}, time.Second)
	r := m.SourceReport()
	if r == nil || len(r.Rows) != 1 || r.Rows[0].RX != 46 || r.Rows[0].TX != 46 || m.SourceReport() != nil {
		t.Fatal(r)
	}
	for i := 0; i <= spec.MaxSourceRows; i++ {
		m.running[l.ID].recordSource(netip.AddrFrom4([4]byte{127, 1, byte(i / 256), byte(i)}), true, 4)
	}
	m.SetSourcePolicy(&spec.SourcePolicy{Session: "a", Ticket: "two"})
	r = m.SourceReport()
	if r == nil || !r.Limited || len(r.Rows) != spec.MaxSourceRows {
		t.Fatal("cap")
	}
	m.SetSourcePolicy(&spec.SourcePolicy{Session: "b", Ticket: "three"})
	ping(t, endpoint(l), 5)
	a.mu.Lock()
	a.until = time.Now().Add(-time.Second)
	a.mu.Unlock()
	a.expire()
	if a.active.Load() || m.SourceReport() != nil || a.rows != nil {
		t.Fatal("stale lease")
	}
}

func TestSourceStatsPressureIsBounded(t *testing.T) {
	m := manager(t, Options{})
	l := rule(t, "edge", echo(t))
	apply(t, m, l)
	m.SetSourcePolicy(&spec.SourcePolicy{Session: "a", Ticket: "one"})
	defer m.SetSourcePolicy(nil)
	for len(m.StatusChanged()) > 0 {
		<-m.StatusChanged()
	}
	worker := m.running[l.ID]
	wakes := 0
	for i := 0; i < spec.MaxSourceRows*2; i++ {
		worker.recordSource(netip.AddrFrom4([4]byte{192, 168, byte(i / 256), byte(i)}), false, 1)
		select {
		case <-m.StatusChanged():
			wakes++
		default:
		}
	}
	if wakes != 1 {
		t.Fatal("expected a single bounded early wake", wakes)
	}
	if r := m.SourceReport(); r == nil || !r.Limited || len(r.Rows) != spec.MaxSourceRows {
		t.Fatal("overflow did not mark sample incomplete")
	}
	a := &m.slots.sources
	a.mu.Lock()
	a.until = time.Now().Add(-time.Millisecond)
	a.mu.Unlock()
	worker.recordSource(netip.MustParseAddr("192.168.1.1"), true, 4)
	if m.SourceReport() != nil {
		t.Fatal("expired collection grant refreshed itself")
	}
}
