package control

import (
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSharedBonusSegments(t *testing.T) {
	before := time.Date(2027, 2, 28, 23, 58, 0, 0, time.UTC)
	cutoff := before.Add(time.Minute)
	q := spec.SharedQuota{QuotaBytes: 100, Reset: "monthly", Bonus: &spec.BonusPolicy{Grants: []spec.BonusGrant{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaa", Bytes: 30, Expires: cutoff.Unix()},
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbb", Bytes: 40, Expires: cutoff.Add(48 * time.Hour).Unix()},
	}}}
	var p budgetLedger
	settlementCheck(t, resetBudget(&p, q, before))
	eligible := map[string]bool{"entry": true}
	member := spec.SharedSample{SharedLease: spec.SharedLease{ID: "0123456789abcdef01234567", Window: p.Window, Session: identity.Random()}}
	issue := func(at time.Time) {
		lease, _ := p.exchange("entry", eligible, member, at, false)
		if lease.Session != "" {
			member.SharedLease = lease
		}
	}
	issue(before)
	if member.Cap[0] != 100 {
		t.Fatal("allocated a bonus before the base was used")
	}
	member.Used[0] = 100
	member.Demand[0] = true
	issue(before)
	if member.Cap[0] != 170 {
		t.Fatal("did not allocate on demand", member.Cap)
	}
	member.Used[0] = 120
	issue(before)
	old := member
	settlementCheck(t, resetBudget(&p, q, cutoff))
	if p.effectiveBudget()[0] != 160 || p.Window != cutoff.Unix() {
		t.Fatal("wrong expiry segment", p.effectiveBudget(), p.Window)
	}
	if v, _ := p.exchange("entry", eligible, old, cutoff, false); v.Session != "" {
		t.Fatal("old lease was accepted")
	}
	member.Window = p.Window
	member.Cap = member.Used
	issue(cutoff)
	if member.Cap[0] != 160 {
		t.Fatal("bad reissue", member.Cap)
	}
	// Offline entry still has an outstanding, unreported bonus tail. It must
	// not get that same credit when the base period advances.
	settlementCheck(t, resetBudget(&p, q, cutoff.Add(2*time.Minute)))
	if p.effectiveBudget()[0] != 100 {
		t.Fatal("offline member received bonus twice")
	}
	report := p.Bonus.Report(cutoff.Add(2*time.Minute), 0)
	if report.Grants[1].Remaining != 0 || report.Grants[1].Unconfirmed != 40 {
		t.Fatalf("incorrectly marked unconfirmed traffic as billed %+v", report)
	}
}
