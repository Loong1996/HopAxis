package control

import (
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
	"time"
)

func TestSharedBudgetWithdrawalAndLateReplies(t *testing.T) {
	const gib = 1 << 30
	now := time.Date(2026, 12, 31, 22, 0, 0, 0, time.UTC)
	p := budgetLedger{}
	q := spec.SharedQuota{QuotaBytes: 100 * gib, Reset: "daily"}
	if err := resetBudget(&p, q, now); err != nil {
		t.Fatal(err)
	}
	eligible := map[string]bool{"GZ": true, "SZ": true}
	hello := func() spec.SharedSample {
		return spec.SharedSample{SharedLease: spec.SharedLease{ID: "0123456789abcdef01234567", Window: p.Window, Session: identity.Random()}}
	}
	a, b := hello(), hello()
	send := func(id string, v spec.SharedSample) spec.SharedLease {
		t.Helper()
		reply, _ := p.exchange(id, eligible, v, now, false)
		used, held := p.totals()
		if held[0] > 100*gib || used[0] > held[0] {
			t.Fatal("overcommit", used, held)
		}
		return reply
	}
	a.SharedLease = send("GZ", a)
	b.SharedLease = send("SZ", b)
	if a.Cap[0] != 50*gib || b.Cap[0] != 50*gib {
		t.Fatal("initial allocation", a, b)
	}
	now = now.Add(20 * time.Second)
	a.Used[0] = 45 * gib
	a.Demand[0] = true
	send("GZ", a)
	shrink := send("SZ", b)
	if shrink.Cap[0] != 0 || send("GZ", a).Cap[0] != 50*gib {
		t.Fatal("reclaimed before ack")
	}
	if again := send("SZ", b); again != shrink {
		t.Fatal("lost ack not retried", again)
	}
	b.SharedLease = shrink
	send("SZ", b)
	a.SharedLease = send("GZ", a)
	a.Used[0] = 60 * gib
	a.SharedLease = send("GZ", a)
	v := budgetViewOf(p, "svc", "rule")
	if v.Remaining != 40*gib || v.Consumed != 60*gib || v.Held != 100*gib {
		t.Fatal(v)
	}
	t.Logf("100 GiB total · spent %d · free %d · spendable + spent %d", v.Consumed, v.Remaining, v.Held)
	corrupt := a
	corrupt.Used[0] = 0
	if got := send("GZ", corrupt); got.Session != "" {
		t.Fatal("accepted a regressed counter")
	}
	copy := a
	copy.Closed = true
	copy.Cap = copy.Used
	stop := send("GZ", copy)
	if !stop.Release {
		t.Fatal("cannot retire wallet")
	}
	copy.SharedLease = stop
	copy.Release = false
	copy.Closed = false
	reissued := send("GZ", copy)
	if reissued.Serial <= stop.Serial || reissued.Release {
		t.Fatal("did not resume")
	}
	copy.Serial = stop.Serial
	copy.Closed = true
	if got := send("GZ", copy); got != reissued {
		t.Fatal("stale close released newer credit")
	}
	later := now.Add(24 * time.Hour)
	if err := resetBudget(&p, q, later); err != nil {
		t.Fatal(err)
	}
	if got := send("GZ", a); got.Session != "" {
		t.Fatal("accepted wrong quota window")
	}
}
func TestSharedBudgetControllerCommit(t *testing.T) {
	s, c := fixture(t)
	c.Nodes[0].Pool = "20001-20003"
	c.Templates = []spec.Template{{ID: "test", Driver: "native", Meter: true, Protocol: "both", Allow: []string{"192.0.2.1"}, Paths: []spec.Path{{Entry: "a"}, {Entry: "ix"}}}}
	c.Services = []spec.Service{{ID: "web", TemplateID: "test", Target: "example.test:443", SharedQuota: &spec.SharedQuota{QuotaBytes: 120, MultiplierMilli: 1500}}}
	r := map[string]*spec.Report{}
	calls := map[string]func() spec.Reply{}
	for _, id := range []string{"a", "ix"} {
		peer := join(t, s, id)
		x := &spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1", spec.SharedFeature}}}
		r[id] = x
		calls[id] = func() spec.Reply {
			y, e := s.exchange(peer, *x)
			if e != nil {
				t.Fatal(e)
			}
			return y
		}
		calls[id]()
	}
	job := submit(t, s, c, 1)
	for _, id := range job.Nodes {
		y := calls[id]()
		a := y.Target
		if a == nil || len(a.Listeners) != 1 || len(a.Listeners[0].Shared) != 1 {
			t.Fatal(y)
		}
		r[id].Applied, r[id].Operation, r[id].Status.Revision = a.Generation, a.Operation, a.Revision
		calls[id]()
		r[id].SharedUsage = []spec.SharedSample{{SharedLease: spec.SharedLease{ID: a.Listeners[0].Shared[0].ID, Session: identity.Random()}}}
	}
	for _, id := range job.Nodes {
		y := calls[id]()
		if len(y.SharedLeases) != 1 || y.SharedLeases[0].Cap[0] != 40 {
			t.Fatal(y.SharedLeases)
		}
		r[id].SharedUsage[0].SharedLease = y.SharedLeases[0]
		r[id].SharedUsage[0].Used[0] = 20
		calls[id]()
	}
	p, err := loadBudget(s.db, r["a"].SharedUsage[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	v := budgetViewOf(p, "web", "rule")
	if v.Consumed != 60 || v.Remaining != 60 {
		t.Fatal(v)
	}
	c.Services[0].Target = "new.test:8443"
	job = submit(t, s, c, job.Revision)
	for _, id := range job.Nodes {
		a := calls[id]().Target
		if a == nil || a.Listeners[0].Port != 20001 || a.Listeners[0].Shared[0].ID != r[id].SharedUsage[0].ID {
			t.Fatal("changed quota key or port")
		}
		r[id].Applied, r[id].Operation, r[id].Status.Revision = a.Generation, a.Operation, a.Revision
		calls[id]()
	}
	p, err = loadBudget(s.db, r["a"].SharedUsage[0].ID)
	if err != nil || budgetViewOf(p, "web", "rule").Consumed != 60 {
		t.Fatal("lost history", err)
	}
	c.Services[0].SharedQuota.QuotaBytes = 30
	if _, err = s.preview("admin", job.Revision, c, nil); err == nil {
		t.Fatal("accepted decrease below outstanding grants")
	}
}
