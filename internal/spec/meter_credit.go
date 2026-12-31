package spec

import "strings"

// Outside the user-selectable quota epoch alphabet. Only an internal
// assignment may use this marker; it contains no account or price data.
const MeterCreditEpoch = "~meter-credit-v1"
const MaxMeterCredit = (1 << 53) - 1
const MaxSharedBindings = 3

func MeterCreditPolicy(direction string) SharedQuota {
	if direction == "max" || direction == "total2" {
		direction = "total"
	}
	return SharedQuota{Epoch: MeterCreditEpoch, QuotaBytes: MaxMeterCredit, Direction: direction}
}

func (q SharedQuota) MeterCredit() bool { return q.Epoch == MeterCreditEpoch }

func (l Listener) UsesMeterCredit() bool {
	for _, b := range l.Shared {
		if b.Policy.MeterCredit() {
			return true
		}
	}
	return false
}

// Only IDs already assigned by the private billing subsystem are resolved
// against Plan.MeterPools. A request cannot create or fund a pool.
func (s Service) MeterGrant() string {
	if id, ok := strings.CutPrefix(s.Owner, "metered-"); ok {
		return id
	}
	if s.Self != nil && strings.HasPrefix(s.Owner, "selfservice-") && strings.HasPrefix(s.Self.Source, "sm-") {
		return s.Self.Source
	}
	return ""
}
