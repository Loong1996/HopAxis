package driver

import (
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestBonusOfflineAndRestart(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	origin := time.Date(2028, 1, 31, 23, 59, 0, 0, time.UTC)
	first := origin.Add(90 * time.Second)
	second := origin.Add(45 * 24 * time.Hour)
	cfg := spec.ServiceLimits{QuotaBytes: 1000, Reset: "monthly", Bonus: &spec.BonusPolicy{Grants: []spec.BonusGrant{
		{ID: "0123456789abcdeffedcba01", Bytes: 200, Expires: first.Unix()},
		{ID: "0123456789abcdeffedcba02", Bytes: 400, Expires: second.Unix()},
	}}}
	restart := func() (*Manager, *guard) {
		m := manager(t, Options{LimitDB: db.DB})
		g, err := m.guardFor(&config{Listener: spec.Listener{ID: "stable", ServiceID: "order", Limits: &cfg}})
		if err != nil {
			t.Fatal(err)
		}
		return m, g
	}
	m, g := restart()
	send := func(at time.Time, want int, n int) {
		t.Helper()
		if got, _ := g.grant(at, false, false, n); got != want {
			t.Fatalf("grant at %s got %d want %d, state %+v", at, got, want, g.usage(at, true))
		}
	}
	send(origin, 1100, 1100)
	if report := g.usage(origin, true); report.Bonus == nil || report.Bonus.Grants[0].Remaining != 100 || report.Bonus.Grants[1].Remaining != 400 {
		t.Fatal("unexpected first grant")
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, g = restart()
	send(origin.Add(time.Minute), 1000, 1000)
	send(first, 400, 1000)
	send(first.Add(time.Second), 0, 1)
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, g = restart()
	send(first.Add(time.Hour), 0, 1)
	send(second.Add(-time.Hour), 1000, 1300)
	send(second, 0, 1)
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
}
func TestBonusExpiresWithoutExtendingService(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	m := manager(t, Options{LimitDB: db.DB})
	now := time.Now().Truncate(time.Second)
	svc := spec.ServiceLimits{ExpiresAt: now.Add(time.Hour).UTC().Format(time.RFC3339), QuotaBytes: 100, Bonus: &spec.BonusPolicy{Grants: []spec.BonusGrant{{ID: "0123456789abcdeffedcba01", Bytes: 300, Expires: now.Add(2 * time.Hour).Unix()}}}}
	g, e := m.guardFor(&config{Listener: spec.Listener{ID: "edge", ServiceID: "grant", Limits: &svc}})
	if e != nil {
		t.Fatal(e)
	}
	if n, _ := g.grant(now, true, false, 175); n != 175 {
		t.Fatal("failed to consume bonus")
	}
	if n, _ := g.grant(now.Add(time.Hour), true, false, 1); n != 0 {
		t.Fatal("bonus extended the subscription")
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
}
func TestBonusSharedWalletWindow(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	m := manager(t, Options{LimitDB: db.DB})
	deadline := time.Now().Add(time.Minute).Truncate(time.Second)
	q := spec.SharedQuota{QuotaBytes: 100, Bonus: &spec.BonusPolicy{Grants: []spec.BonusGrant{{ID: "0123456789abcdeffedcba01", Bytes: 200, Expires: deadline.Unix()}}}}
	w, e := m.walletFor(spec.SharedBinding{ID: "012345678901234567890123", Policy: q})
	if e != nil {
		t.Fatal(e)
	}
	w.active = true
	w.rec.Cap = [2]uint64{300, 0}
	w.rec.Serial = 1
	session := w.rec.Session
	amount, hold := w.reserve(deadline.Add(-time.Second), false, false, 150)
	if amount != 150 {
		t.Fatal("pre-expiry denied")
	}
	hold.finish(amount)
	if amount, _ = w.reserve(deadline, false, false, 1); amount != 0 {
		t.Fatal("stale lease spent after expiry")
	}
	if w.rec.Used[0] != 150 || w.rec.Window != deadline.Unix() || w.rec.Cap != w.rec.Used || w.rec.Session != session {
		t.Fatal("shared cycle was reset at grant expiry")
	}
}
