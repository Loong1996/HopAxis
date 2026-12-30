package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type fakePower struct {
	grant spec.PowerReport
	calls int
}

func (a *fakePower) inspect(time.Time) spec.PowerReport                  { return a.grant }
func (a *fakePower) powerOff(context.Context, spec.PowerChallenge) error { a.calls++; return nil }

func TestLocalPowerAuthorizationAndReplay(t *testing.T) {
	n := meterNode(t, t.TempDir())
	base := time.Date(2028, 1, 6, 5, 0, 0, 0, time.UTC)
	permit := &fakePower{grant: spec.PowerReport{Boot: strings.Repeat("a", 64), Interface: "wan", State: "eligible", Minimum: 900, Permit: strings.Repeat("b", 64)}}
	n.features = []string{spec.PowerFeature}
	n.power.adapter = permit
	n.meter.when = base
	offer := spec.PowerChallenge{Node: "a", ID: identity.Random(), Boot: permit.grant.Boot, Interface: "wan", Period: "2028-01-01", Reset: "2028-02-01", Expires: base.Unix() + 20, Permit: permit.grant.Permit, Threshold: 950, Reading: 975}
	send := func(now time.Time, v spec.PowerChallenge, execute bool) {
		t.Helper()
		v.Execute = execute
		if e := n.powerReply(t.Context(), spec.Reply{Power: &v}, now); e != nil {
			t.Fatal(e)
		}
	}
	send(base, offer, true)
	send(base, offer, false)
	permit.grant.State = "permission"
	send(base, offer, true)
	permit.grant.State = "eligible"
	send(base, offer, false)
	send(base.Add(21*time.Second), offer, true)
	low := offer
	low.Threshold = 899
	send(base, low, false)
	send(base, low, true)
	if permit.calls != 0 {
		t.Fatal("attempted without current two-step permission")
	}
	send(base, offer, false)
	send(base, offer, true)
	// Reload the durable ledger to simulate the local process coming back.
	n.power = nodePower{adapter: permit}
	if e := persist.Load(n.db, spec.PowerFeature, &n.power.last); e != nil {
		t.Fatal(e)
	}
	if n.power.last.Outcome != "accepted" {
		t.Fatal(n.power.last.Outcome)
	}
	offer.ID = identity.Random()
	send(base, offer, false)
	send(base, offer, true)
	if permit.calls != 1 {
		t.Fatal("same period repeated")
	}
	next := base.AddDate(0, 1, 0)
	offer.Period, offer.Reset = "2028-02-01", "2028-03-01"
	offer.Expires = next.Unix() + 20
	n.meter.when = next
	send(next, offer, false)
	send(next, offer, true)
	if permit.calls != 2 {
		t.Fatal("following period not eligible")
	}
}
