package driver

import (
	"net/netip"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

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
