package spec

import (
	"errors"
	"regexp"
	"time"
)

// SharedQuota is bound either to one logical service or to the immutable
// entitlement pool that issued it. Epoch is an explicit, audited reset key.
type SharedQuota struct {
	Bonus           *BonusPolicy `json:"bonus,omitempty"`
	PoolID          string       `json:"pool_id,omitempty"`
	QuotaBytes      uint64       `json:"quota_bytes"`
	Direction       string       `json:"direction,omitempty"`
	MultiplierMilli int          `json:"multiplier_milli,omitempty"`
	Reset           string       `json:"reset,omitempty"`
	ResetDay        int          `json:"reset_day,omitempty"`
	ExpiresAt       string       `json:"expires_at,omitempty"`
	Epoch           string       `json:"epoch,omitempty"`
}

func (q *SharedQuota) Limits() *ServiceLimits {
	if q == nil {
		return nil
	}
	return &ServiceLimits{Bonus: q.Bonus, QuotaBytes: q.QuotaBytes, Direction: q.Direction, MultiplierMilli: q.MultiplierMilli, Reset: q.Reset, ResetDay: q.ResetDay, ExpiresAt: q.ExpiresAt}
}
func (q *SharedQuota) Validate(grant bool) error {
	if q == nil {
		return nil
	}
	if q.MeterCredit() {
		if grant || (q.Direction != "total" && q.Direction != "upload" && q.Direction != "download") || !q.Equal(MeterCreditPolicy(q.Direction)) {
			return errors.New("按量离线额度绑定无效")
		}
		return nil
	}
	if q.QuotaBytes == 0 || grant != (q.PoolID != "") || len(q.PoolID) > 120 || len(q.Epoch) > 120 || !poolToken.MatchString(q.Epoch) || !poolToken.MatchString(q.PoolID) {
		return errors.New("共享额度必须指定正数额度和正确的授权范围")
	}
	return q.Limits().Validate()
}

const SharedFeature = "shared-budget-v1"

var poolToken = regexp.MustCompile(`^[a-zA-Z0-9_.:/-]*$`)

// SharedBinding instructs a Node to enforce an opaque pool. The binding
// carries no spend authority by itself. The first byte needs a lease.
type SharedBinding struct {
	ID     string      `json:"id"`
	Policy SharedQuota `json:"policy"`
}

type SharedLease struct {
	ID      string    `json:"id"`
	Session string    `json:"session"`
	Window  int64     `json:"window"`
	Serial  uint64    `json:"serial"`
	Cap     [2]uint64 `json:"cap"` // Absolute raw-byte high-water mark. Only max uses both lanes.
	Release bool      `json:"release,omitempty"`
}
type SharedSample struct {
	SharedLease
	Used   [2]uint64 `json:"used"`
	Demand [2]bool   `json:"demand,omitempty"`
	Gap    bool      `json:"gap,omitempty"`
	Closed bool      `json:"closed,omitempty"`
}

func (q SharedQuota) Equal(other SharedQuota) bool {
	if !q.Bonus.Same(other.Bonus) {
		return false
	}
	q.Bonus, other.Bonus = nil, nil
	return q == other
}
func (q SharedQuota) Raw() uint64 { return q.BaseRaw() + q.Bonus.Raw(q.MultiplierMilli) }
func (q SharedQuota) BaseRaw() uint64 {
	mult := q.MultiplierMilli
	if mult == 0 {
		mult = 1000
	}
	return q.QuotaBytes * 1000 / uint64(mult)
}
func (q SharedQuota) Budget() [2]uint64 {
	cap := [2]uint64{q.Raw(), 0}
	if q.Direction == "max" {
		cap[1] = cap[0]
	}
	return cap
}
func (q SharedQuota) Lane(down bool) int {
	if q.Direction == "upload" && down || q.Direction == "download" && !down {
		return -1
	}
	if q.Direction == "max" && down {
		return 1
	}
	return 0
}
func (q SharedQuota) Window(t time.Time) int64 { return q.Bonus.Window(q.Cycle(t), t.Unix()) }
func (q SharedQuota) Cycle(t time.Time) int64 {
	t = t.UTC()
	d := t.Truncate(24 * time.Hour)
	switch q.Reset {
	case "monthly":
		boundary := func(offset int) time.Time {
			last := time.Date(d.Year(), d.Month()+time.Month(offset)+1, 0, 0, 0, 0, 0, time.UTC)
			return last.AddDate(0, 0, min(0, max(1, q.ResetDay)-last.Day()))
		}
		start := boundary(0)
		if d.Before(start) {
			start = boundary(-1)
		}
		return start.Unix()
	case "weekly":
		return d.AddDate(0, 0, -(int(d.Weekday())+6)%7).Unix()
	case "daily":
		return d.Unix()
	}
	return 0
}
func (q SharedQuota) Expired(t time.Time) bool {
	if q.ExpiresAt == "" {
		return false
	}
	expires, e := time.Parse(time.RFC3339, q.ExpiresAt)
	return e != nil || !t.Before(expires)
}
