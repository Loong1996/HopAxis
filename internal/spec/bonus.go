package spec

import (
	"errors"
	"regexp"
	"slices"
	"time"
)

// BonusFeature is required for any entry carrying dated traffic grants.
// Amounts are in billed bytes. The durable journal uses raw bytes to avoid
// accumulating rounding error across samples, restarts and billing cycles.
const BonusFeature = "bonus-quota-v1"
const MaxBonusGrants = 400
const maxBonusBytes = 1<<53 - 1

type BonusGrant struct {
	ID      string `json:"id"`
	Bytes   uint64 `json:"bytes"`
	Expires int64  `json:"expires"`
}
type BonusPolicy struct {
	Boundary int64        `json:"boundary,omitempty"`
	Grants   []BonusGrant `json:"grants"`
}
type BonusUse struct {
	ID          string `json:"id"`
	Remaining   uint64 `json:"remaining"`
	Unconfirmed uint64 `json:"unconfirmed,omitempty"`
}
type BonusReport struct {
	At     int64      `json:"at"`
	Grants []BonusUse `json:"grants"`
}

var bonusID = regexp.MustCompile(`^[0-9a-f]{24}$`)

func bonusWeight(weight int) uint64 {
	if weight <= 0 {
		return 1000
	}
	return uint64(weight)
}
func (s *BonusPolicy) Validate(base uint64, weight int) error {
	if s == nil {
		return nil
	}
	if base == 0 || base > maxBonusBytes || s.Boundary < 0 || len(s.Grants) > MaxBonusGrants || len(s.Grants) == 0 && s.Boundary == 0 {
		return errors.New("赠量批次或基础额度无效")
	}
	sum := base
	seen := map[string]bool{}
	for i, v := range s.Grants {
		if !bonusID.MatchString(v.ID) || seen[v.ID] || v.Expires <= s.Boundary || v.Bytes == 0 || v.Bytes > maxBonusBytes-sum || v.Bytes*1000/bonusWeight(weight) == 0 {
			return errors.New("赠量编号、期限或额度无效")
		}
		if i > 0 {
			prev := s.Grants[i-1]
			if prev.Expires > v.Expires || prev.Expires == v.Expires && prev.ID >= v.ID {
				return errors.New("赠量批次必须依次按期限和编号排序")
			}
		}
		seen[v.ID] = true
		sum += v.Bytes
	}
	return nil
}
func (s *BonusPolicy) Same(other *BonusPolicy) bool {
	if s == nil || other == nil {
		return s == other
	}
	return s.Boundary == other.Boundary && slices.Equal(s.Grants, other.Grants)
}
func (s *BonusPolicy) Raw(weight int) uint64 {
	var total uint64
	if s != nil {
		for _, v := range s.Grants {
			total += v.Bytes * 1000 / bonusWeight(weight)
		}
	}
	return total
}
func (s *BonusPolicy) Window(base, now int64) int64 {
	if s == nil {
		return base
	}
	start := max(base, s.Boundary)
	i, _ := slices.BinarySearchFunc(s.Grants, now, func(v BonusGrant, current int64) int {
		if v.Expires <= current {
			return -1
		}
		return 1
	})
	if i > 0 {
		start = max(start, s.Grants[i-1].Expires)
	}
	return start
}
func (s *BonusPolicy) Next(now int64) int64 {
	if s != nil {
		for _, v := range s.Grants {
			if v.Expires > now {
				return v.Expires
			}
		}
	}
	return 0
}

// BonusBalance is updated only when a policy or time segment changes. The
// current cycle's raw high-water mark lives in the existing durable quota
// ledger. RawOffset keeps previously consumed grants from eating into the
// base quota when a grant expires in the middle of a billing cycle.
type BonusBalance struct {
	Cycle, Segment             int64
	Base, RawOffset, RawAnchor uint64
	Weight                     uint64
	Pools                      []BonusPool
}
type BonusPool struct {
	Grant                BonusGrant
	RawUsed, RawReserved uint64
}

func (p BonusPool) left(weight uint64) uint64 {
	raw := p.Grant.Bytes * 1000 / weight
	return raw - min(raw, p.RawUsed+p.RawReserved)
}
func (b *BonusBalance) debit(raw uint64, reserve bool) {
	start := max(b.RawAnchor, b.Base+b.RawOffset)
	if raw <= start {
		return
	}
	left := raw - start
	for i := range b.Pools {
		p := &b.Pools[i]
		if p.Grant.Expires <= b.Segment {
			continue
		}
		n := min(left, p.left(b.Weight))
		if reserve {
			p.RawReserved += n
		} else {
			p.RawUsed += n
		}
		b.RawOffset += n
		left -= n
		if left == 0 {
			break
		}
	}
	b.RawAnchor = raw
}
func (b *BonusBalance) Ceiling() uint64 {
	total := b.Base + b.RawOffset
	for _, p := range b.Pools {
		if p.Grant.Expires > b.Segment {
			total += p.left(b.Weight)
		}
	}
	return total
}

// Reconcile the old cycle before resetting. When an entry went offline with
// shared credit outstanding, reserve the unreported tail across the boundary.
// It cannot be spent again by another entry during the next cycle.
func (b *BonusBalance) Advance(policy *BonusPolicy, base uint64, weight int, cycle int64, now time.Time, used, held uint64) error {
	w := bonusWeight(weight)
	segment := policy.Window(cycle, now.Unix())
	if b.Weight != 0 && (cycle < b.Cycle || segment < b.Segment || w != b.Weight && len(b.Pools) > 0) {
		return errors.New("赠量周期或计算倍率与已确认记录不一致")
	}
	if b.Weight != 0 {
		b.debit(used, false)
		if cycle != b.Cycle {
			b.debit(held, true)
		}
	}
	if b.Weight != 0 && cycle != b.Cycle {
		b.RawOffset, used = 0, 0
	}
	b.RawAnchor = used
	b.Base, b.Weight, b.Cycle, b.Segment = base, w, cycle, segment
	previous := make(map[string]BonusPool, len(b.Pools))
	for _, v := range b.Pools {
		previous[v.Grant.ID] = v
	}
	b.Pools = nil
	if policy != nil {
		for _, g := range policy.Grants {
			if v, ok := previous[g.ID]; ok {
				if v.Grant != g {
					return errors.New("赠量批次不可修改额度或期限")
				}
				b.Pools = append(b.Pools, v)
			} else {
				b.Pools = append(b.Pools, BonusPool{Grant: g})
			}
		}
	}
	if b.RawOffset > maxBonusBytes*1000/w || base > maxBonusBytes*1000/w-b.RawOffset || policy.Raw(weight) > maxBonusBytes*1000/w-base-b.RawOffset {
		return errors.New("赠量累计超过可核对范围")
	}
	return nil
}
func (b BonusBalance) Report(now time.Time, used uint64) *BonusReport {
	if len(b.Pools) == 0 || b.Weight == 0 {
		return nil
	}
	b.Pools = slices.Clone(b.Pools)
	b.debit(used, false)
	report := &BonusReport{At: now.Unix()}
	for _, v := range b.Pools {
		billed := min(v.Grant.Bytes, (v.RawUsed*b.Weight+999)/1000)
		reserved := min(v.Grant.Bytes-billed, (v.RawReserved*b.Weight+999)/1000)
		remaining := v.Grant.Bytes - billed - reserved
		if v.left(b.Weight) == 0 {
			remaining = 0
		}
		report.Grants = append(report.Grants, BonusUse{ID: v.Grant.ID, Remaining: remaining, Unconfirmed: reserved})
	}
	return report
}

func (l Listener) UsesBonus() bool {
	if l.Limits != nil && l.Limits.Bonus != nil {
		return true
	}
	for _, b := range l.Shared {
		if b.Policy.Bonus != nil {
			return true
		}
	}
	return false
}

func (b *BonusPolicy) Clone() *BonusPolicy {
	if b == nil {
		return nil
	}
	return &BonusPolicy{Boundary: b.Boundary, Grants: slices.Clone(b.Grants)}
}
