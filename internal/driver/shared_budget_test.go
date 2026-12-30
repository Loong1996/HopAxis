package driver

import (
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"sync"
	"testing"
	"time"
)

func TestSharedBudgetDataPlaneAndRestart(t *testing.T) {
	db, err := persist.Open(t.TempDir(), "node", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m := manager(t, Options{LimitDB: db.DB})
	binding := spec.SharedBinding{ID: "0123456789abcdef01234567", Policy: spec.SharedQuota{QuotaBytes: 100, Direction: "total"}}
	product := spec.SharedBinding{ID: "abcdef0123456789abcdef01", Policy: spec.SharedQuota{QuotaBytes: 80, Direction: "total"}}
	target := echo(t)
	a, b, other := rule(t, "entry", target), rule(t, "second", target), rule(t, "other", target)
	a.Shared = []spec.SharedBinding{binding, product}
	b.Shared = []spec.SharedBinding{product}
	apply(t, m, a, b, other)
	blocked := dial(t, "tcp", endpoint(a))
	defer blocked.Close()
	if roundtrip(blocked, []byte("denied")) == nil {
		t.Fatal("spent without lease")
	}
	samples := m.SharedUsage(time.Now())
	if len(samples) != 2 {
		t.Fatal(samples)
	}
	var leases []spec.SharedLease
	for _, s := range samples {
		l := s.SharedLease
		l.Serial++
		l.Cap[0] = 80
		if l.ID == binding.ID {
			l.Cap[0] = 50
		}
		leases = append(leases, l)
	}
	if e := m.SetSharedLeases(leases, time.Now()); e != nil {
		t.Fatal(e)
	}
	ping(t, endpoint(a), 10) // TCP and UDP round trips consume 40.
	ping(t, endpoint(b), 10)
	if e := m.Close(); e != nil {
		t.Fatal(e)
	}
	a.Target = echo(t)
	m = manager(t, Options{LimitDB: db.DB})
	apply(t, m, a, b, other)
	if e := m.SetSharedLeases(leases, time.Now()); e != nil {
		t.Fatal(e)
	}
	for _, rule := range []spec.Listener{a, b} {
		denied := dial(t, "tcp", endpoint(rule))
		defer denied.Close()
		if roundtrip(denied, []byte("reset")) == nil {
			t.Fatal("changed destination or reboot reset quota")
		}
	}
	ping(t, endpoint(other), 1300)
	for _, s := range m.SharedUsage(time.Now()) {
		want := uint64(80)
		if s.ID == binding.ID {
			want = 40
		}
		if s.Used[0] != want {
			t.Fatal("wrong debit", s)
		}
	}
	apply(t, m, other)
	for _, s := range m.SharedUsage(time.Now()) {
		if !s.Closed || s.Cap != s.Used {
			t.Fatal("did not return unused credit", s)
		}
	}
}
func TestSharedBudgetRaceAndCrash(t *testing.T) {
	db, err := persist.Open(t.TempDir(), "node", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m := manager(t, Options{LimitDB: db.DB})
	q := spec.SharedQuota{QuotaBytes: 1 << 20, Direction: "max"}
	a := rule(t, "a", echo(t))
	a.Shared = []spec.SharedBinding{{ID: "1234567890abcdef12345678", Policy: q}}
	apply(t, m, a)
	sample := m.SharedUsage(time.Now())[0]
	lease := sample.SharedLease
	lease.Serial = 1
	lease.Cap = q.Budget()
	if err := m.SetSharedLeases([]spec.SharedLease{lease}, time.Now()); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	g := m.running[a.ID].flow.up.guard
	m.mu.Unlock()
	_, pending := g.authorize(time.Now(), false, false, 100)
	w := g.wallets[0]
	var b []byte
	if err := db.QueryRow("SELECT body FROM shared_wallet WHERE id=?", w.rec.ID).Scan(&b); err != nil {
		t.Fatal(err)
	}
	restart := &sharedWallet{}
	if err := restart.load(w.rec.ID, b); err != nil || !restart.rec.Gap || restart.rec.Used[0] < 100 {
		t.Fatal(err, restart.rec)
	}
	pending.finish(0)
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			for range 40 {
				n, r := g.authorize(time.Now(), i%2 == 0, false, 6499)
				r.finish(n)
			}
		})
	}
	wg.Wait()
	if v := m.SharedUsage(time.Now())[0]; v.Used != lease.Cap {
		t.Fatal("concurrent oversell", v)
	}
}
