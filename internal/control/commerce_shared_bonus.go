package control

import (
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A dated grant ends a lease segment but must not reset the customer's
// underlying billing cycle. The old high-water mark remains encumbered until
// the member returns its unused lease with the new segment identifier.
func rollSharedCredits(p *budgetLedger, q spec.SharedQuota, now time.Time) error {
	cycle, segment := q.Cycle(now), q.Window(now)
	if q.Bonus != nil && (p.Bonus == nil || p.Window != segment || !p.Policy.Equal(q)) {
		var next spec.BonusBalance
		if p.Bonus != nil {
			next = *p.Bonus
			next.Pools = slices.Clone(next.Pools)
		}
		used, held := p.totals()
		if e := next.Advance(q.Bonus, q.BaseRaw(), q.MultiplierMilli, cycle, now, max(used[0], used[1]), max(held[0], held[1])); e != nil {
			return problem(409, e.Error())
		}
		p.Bonus = &next
	} else if q.Bonus == nil {
		p.Bonus = nil
	}
	if p.Members == nil || p.Window < cycle {
		*p = budgetLedger{Window: segment, Members: map[string]budgetMember{}, Bonus: p.Bonus}
	} else if p.Window < segment {
		p.Window = segment
		for id, m := range p.Members {
			m.Desired = m.Used
			m.Waiting = [2]bool{}
			p.Members[id] = m
		}
	}
	return nil
}
func (p *budgetLedger) effectiveBudget() [2]uint64 {
	if p.Policy.MeterCredit() {
		return [2]uint64{min(p.CreditCap, spec.MaxMeterCredit), 0}
	}
	if p.Bonus == nil {
		return p.Policy.Budget()
	}
	raw := p.Bonus.Ceiling()
	if p.Policy.Direction == "max" {
		return [2]uint64{raw, raw}
	}
	return [2]uint64{raw, 0}
}

// Do not hand out an entire bonus speculatively on first contact. A Node
// must use its base share first and report demand for a small new lease.
func (p *budgetLedger) boundCredit(value, held uint64, m budgetMember, sample spec.SharedSample, lane int) uint64 {
	if p.Bonus == nil {
		return value
	}
	base := p.Policy.BaseRaw()
	if held < base {
		return min(value, base-held)
	}
	if !sample.Demand[lane] || m.Held[lane]-m.Used[lane] > 64<<10 {
		return 0
	}
	return min(value, max(uint64(64<<10), min(uint64(8<<20), value/16)))
}
