package driver

import (
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestMeterCreditThirdGuardAndPeerDowngrade(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	m := manager(t, Options{LimitDB: db.DB})
	a := rule(t, "triple", echo(t))
	a.Shared = []spec.SharedBinding{
		{ID: "000000000000000000000001", Policy: spec.SharedQuota{QuotaBytes: 1024, Direction: "total"}},
		{ID: "000000000000000000000002", Policy: spec.SharedQuota{QuotaBytes: 512, Direction: "total"}},
		{ID: "000000000000000000000003", Policy: spec.MeterCreditPolicy("total")},
	}
	apply(t, m, a)
	var ls []spec.SharedLease
	for _, sample := range m.SharedUsage(time.Now()) {
		v := sample.SharedLease
		v.Serial++
		v.Cap[0] = 512
		ls = append(ls, v)
	}
	if len(ls) != 3 {
		t.Fatal("missing third wallet")
	}
	if e = m.SetSharedLeases(ls, time.Now()); e != nil {
		t.Fatal(e)
	}
	blocked := dial(t, "tcp", endpoint(a))
	defer blocked.Close()
	if roundtrip(blocked, []byte("no lease")) == nil {
		t.Fatal("old peer issued uncapped credit")
	}
	ls[2].Cap[0] = 40
	if e = m.SetNegotiatedLeases(ls, time.Now(), true); e != nil {
		t.Fatal(e)
	}
	ping(t, endpoint(a), 10)
	blocked = dial(t, "tcp", endpoint(a))
	defer blocked.Close()
	if roundtrip(blocked, []byte("spent")) == nil {
		t.Fatal("overdrawn")
	}
	for _, s := range m.SharedUsage(time.Now()) {
		if s.Used[0] != 40 {
			t.Fatal("wrong simultaneous debit", s)
		}
	}
	// The extra slot is reserved for billing. It cannot replace an existing
	// quota or name the same wallet twice.
	b := a
	b.Shared = append([]spec.SharedBinding(nil), a.Shared...)
	b.Shared[2].ID = b.Shared[1].ID
	if m.Apply(t.Context(), []spec.Listener{b}) == nil {
		t.Fatal("duplicate pool accepted")
	}
	b.Shared[2].ID = a.Shared[2].ID
	b.Shared[2].Policy = b.Shared[1].Policy
	if m.Apply(t.Context(), []spec.Listener{b}) == nil {
		t.Fatal("arbitrary third pool accepted")
	}
}
