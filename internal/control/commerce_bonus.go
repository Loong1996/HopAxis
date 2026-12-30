package control

import (
	"cmp"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type checkinTier struct {
	Min    uint64 `json:"min_bytes"`
	Max    uint64 `json:"max_bytes"`
	Weight int    `json:"weight"`
}

func (r renewalRule) checkinActive() bool { return r.CheckinBytes > 0 || len(r.CheckinTiers) > 0 }
func (r renewalRule) independent() bool   { return r.CheckinValidity != "" }
func (r renewalRule) validateReward(base uint64) error {
	if !r.checkinActive() {
		if r.CheckinStart != "" || r.CheckinEnd != "" || r.CheckinMaxBytes != 0 || r.independent() || r.CheckinMonths != 0 {
			return problem(422, "关闭签到请同时清空上下限、期限和活动日期")
		}
		return nil
	}
	if base == 0 || base >= maxPackQuota {
		return problem(422, "签到需要有效的定额套餐")
	}
	switch r.CheckinValidity {
	case "months":
		if r.CheckinMonths < 1 || r.CheckinMonths > 12 {
			return problem(422, "独立有效期为 1–12 个自然月")
		}
	case "cycle", "":
		if r.CheckinMonths != 0 || r.CheckinValidity == "" && len(r.CheckinTiers) > 0 {
			return problem(422, "多档签到请指定赠量有效期")
		}
	default:
		return problem(422, "签到有效期无效")
	}
	for _, s := range []string{r.CheckinStart, r.CheckinEnd} {
		if s != "" {
			if _, err := time.Parse(time.DateOnly, s); err != nil {
				return problem(422, "请填写有效的签到活动日期")
			}
		}
	}
	if r.CheckinEnd != "" && r.CheckinStart > r.CheckinEnd {
		return problem(422, "签到起始日期不能晚于截止日期")
	}
	if len(r.CheckinTiers) == 0 {
		if r.CheckinBytes == 0 || r.CheckinMaxBytes != 0 && r.CheckinMaxBytes < r.CheckinBytes || max(r.CheckinBytes, r.CheckinMaxBytes) > maxPackQuota-base {
			return problem(422, "请设置有效的签到赠量与上限")
		}
		return nil
	}
	if len(r.CheckinTiers) > 16 || r.CheckinBytes != 0 || r.CheckinMaxBytes != 0 {
		return problem(422, "最多设置 16 个签到档位，不可同时使用单区间模式")
	}
	total := 0
	for _, t := range r.CheckinTiers {
		if t.Weight < 0 || t.Weight > 1_000_000 || t.Min == 0 || t.Max < t.Min || t.Max > maxPackQuota-base {
			return problem(422, "每个档位须有正数赠量与 0–1000000 的整数权重")
		}
		total += t.Weight
	}
	if total == 0 {
		return problem(422, "至少一个签到档位的权重须大于 0")
	}
	return nil
}
func (r renewalRule) pickWeighted(pick, within uint64) uint64 {
	var total uint64
	for _, t := range r.CheckinTiers {
		if t.Weight > 0 {
			total += uint64(t.Weight)
		}
	}
	if total == 0 {
		return 0
	}
	value := pick % total
	for _, t := range r.CheckinTiers {
		if t.Weight <= 0 {
			continue
		}
		if value < uint64(t.Weight) {
			if t.Min == 0 || t.Max < t.Min || t.Max > maxPackQuota {
				return 0
			}
			return t.Min + within%(t.Max-t.Min+1)
		}
		value -= uint64(t.Weight)
	}
	return 0
}
func (r renewalRule) weightedReward(user string, now time.Time) uint64 {
	// One stable draw for this account and date, even if the user switches
	// subscriptions or retries a fully compensated delivery.
	seed := sha256.Sum256([]byte("weighted/v1/" + checkinSlot(user, now)))
	return r.pickWeighted(binary.BigEndian.Uint64(seed[:8]), binary.BigEndian.Uint64(seed[8:16]))
}
func clampedMonth(at time.Time, months int) time.Time {
	local := at.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	last := time.Date(local.Year(), local.Month()+time.Month(months)+1, 0, local.Hour(), local.Minute(), local.Second(), 0, local.Location())
	return last.AddDate(0, 0, min(0, local.Day()-last.Day())).UTC()
}
func (r renewalRule) grantExpiry(l spec.ServiceLimits, until int64, now time.Time) int64 {
	if r.CheckinValidity == "months" {
		return clampedMonth(now, r.CheckinMonths).Unix()
	}
	if r.CheckinValidity == "cycle" {
		q := spec.SharedQuota{Reset: l.Reset, ResetDay: l.ResetDay}
		start := time.Unix(q.Cycle(now), 0).UTC()
		switch l.Reset {
		case "daily":
			until = min(until, start.AddDate(0, 0, 1).Unix())
		case "weekly":
			until = min(until, start.AddDate(0, 0, 7).Unix())
		case "monthly":
			last := time.Date(start.Year(), start.Month()+2, 0, 0, 0, 0, 0, time.UTC)
			until = min(until, last.AddDate(0, 0, min(0, max(1, l.ResetDay)-last.Day())).Unix())
		}
	}
	return until
}

func datedGrants(previous *spec.BonusPolicy, limits spec.ServiceLimits, add *spec.BonusGrant, now time.Time) (*spec.BonusPolicy, error) {
	if previous == nil && add == nil {
		return nil, nil
	}
	p := previous.Clone()
	if p == nil {
		p = &spec.BonusPolicy{}
	}
	// Keep the most recent segment boundary while a shared wallet still
	// belongs to this billing cycle. A wallet must never move backwards.
	cycle := spec.SharedQuota{Reset: limits.Reset, ResetDay: limits.ResetDay}.Cycle(now)
	p.Boundary = max(p.Boundary, p.Window(cycle, now.Unix()))
	if p.Boundary <= cycle {
		p.Boundary = 0
	}
	p.Grants = slices.DeleteFunc(p.Grants, func(v spec.BonusGrant) bool { return v.Expires <= now.Unix() })
	if add != nil {
		if add.Expires <= now.Unix() {
			return nil, problem(409, "本次签到已过有效期，请刷新")
		}
		p.Grants = append(p.Grants, *add)
		slices.SortFunc(p.Grants, func(a, b spec.BonusGrant) int {
			return cmp.Or(cmp.Compare(a.Expires, b.Expires), cmp.Compare(a.ID, b.ID))
		})
	}
	if p.Boundary == 0 && len(p.Grants) == 0 {
		return nil, nil
	}
	if err := p.Validate(limits.QuotaBytes, limits.MultiplierMilli); err != nil {
		return nil, problem(409, err.Error())
	}
	return p, nil
}
func inheritance(limits *spec.ServiceLimits, svc spec.Service, until int64) error {
	if svc.Limits == nil || until == 0 || svc.Disabled {
		return nil
	}
	var e error
	limits.Bonus, e = datedGrants(svc.Limits.Bonus, *limits, nil, time.Now().UTC())
	return e
}
func allowDated(tx *sql.Tx, cur snapshot, plan commercePlan, svc spec.Service) error {
	seen := make(map[string]bool)
	for _, route := range cur.Plan.Routes {
		if route.ServiceID == svc.ID {
			seen[route.Entry] = true
		}
	}
	if plan.Self != nil {
		for _, option := range plan.Self.Grant.Templates {
			for _, entry := range selfTemplateByID(cur.Catalog, option.ID).Paths {
				seen[entry.Entry] = true
			}
		}
	}
	if len(seen) == 0 {
		return problem(409, "没有可核对独立赠量的入口")
	}
	for node := range seen {
		status, e := status(tx, node)
		if e != nil {
			return e
		}
		if !slices.Contains(status.Drivers, spec.BonusFeature) {
			return problem(409, "当前入口版本不支持独立赠量，请先升级节点")
		}
	}
	return nil
}

type bonusHistory struct {
	Admin       bool    `json:"admin,omitempty"`
	Order       string  `json:"order"`
	Plan        string  `json:"plan"`
	State       string  `json:"state"`
	At          int64   `json:"at"`
	Bytes       uint64  `json:"bytes"`
	Expires     int64   `json:"expires"`
	Remaining   *uint64 `json:"remaining,omitempty"`
	Unconfirmed uint64  `json:"unconfirmed,omitempty"`
	Validity    string  `json:"validity,omitempty"`
	Shared      bool    `json:"shared,omitempty"`
	AsOf        int64   `json:"as_of,omitempty"`
	Pending     bool    `json:"pending,omitempty"`
}
type bonusSnapshot struct {
	asOf      int64
	available map[string]spec.BonusUse
	pending   bool
}

func bonusSnapshotFor(tx *sql.Tx, user, sid string, cur snapshot, now time.Time) (bonusSnapshot, error) {
	snap := bonusSnapshot{available: map[string]spec.BonusUse{}}
	if strings.HasPrefix(sid, "sg-") {
		rec, e := selfLoad(tx, user)
		if e != nil {
			return snap, e
		}
		src := rec.Sources[sid]
		if src.ID == "" || src.Suspended || src.Grant.Limits == nil {
			return snap, nil
		}
		owner := "selfservice-" + user
		pool := planner.GrantQuotaID(owner, "ss-"+identity.Hash(owner + "/" + sid)[:32], src.Epoch)
		ledger, e := loadBudget(tx, pool)
		if e != nil {
			return snap, e
		}
		if ledger.Bonus != nil {
			usage, _ := ledger.totals()
			report := ledger.Bonus.Report(now, max(usage[0], usage[1]))
			if report != nil {
				snap.asOf = report.At
				for _, v := range report.Grants {
					snap.available[v.ID] = v
				}
			}
		}
		if policy := src.Grant.Limits.Bonus; policy != nil {
			for _, v := range policy.Grants {
				if _, ok := snap.available[v.ID]; !ok {
					snap.available[v.ID] = spec.BonusUse{ID: v.ID, Remaining: v.Bytes}
				}
			}
		}
		return snap, nil
	}
	// A fixed plan's quota is per entry. Use the lowest reported remaining
	// balance and never infer an unreported allocation from a service alias.
	count := map[string]int{}
	seen := map[string]bool{}
	for _, route := range cur.Plan.Routes {
		if route.ServiceID != sid || seen[route.Entry] {
			continue
		}
		seen[route.Entry] = true
		node, e := status(tx, route.Entry)
		if e != nil {
			return snap, e
		}
		if node.Limits == nil || node.LastSeen == nil {
			snap.pending = true
			continue
		}
		if now.Sub(*node.LastSeen) > 90*time.Second {
			snap.pending = true
		}
		for _, entry := range node.Limits.Entries {
			if entry.ServiceID != sid || entry.Bonus == nil {
				continue
			}
			if snap.asOf == 0 || node.LastSeen.Unix() < snap.asOf {
				snap.asOf = node.LastSeen.Unix()
			}
			for _, v := range entry.Bonus.Grants {
				prior, ok := snap.available[v.ID]
				if !ok || v.Remaining < prior.Remaining {
					snap.available[v.ID] = v
				}
				count[v.ID]++
			}
			break
		}
	}
	for id, n := range count {
		if n != len(seen) {
			delete(snap.available, id)
		}
	}
	return snap, nil
}
func bonusHistoryOf(tx *sql.Tx, user string, cur snapshot, now time.Time, packs bool) ([]bonusHistory, error) {
	query := "SELECT id,plan,service,state,created,expires FROM commerce_orders WHERE account=? AND kind='checkin' ORDER BY rowid DESC LIMIT 400"
	if packs {
		query = "SELECT id,plan,service,state,created,expires FROM commerce_orders WHERE account=? AND kind IN ('pack','admin_pack') ORDER BY rowid DESC LIMIT 400"
	}
	rows, e := tx.Query(query, user)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	type record struct {
		bonusHistory
		sid string
	}
	var records []record
	for rows.Next() {
		var r record
		if e = rows.Scan(&r.Order, &r.Plan, &r.sid, &r.State, &r.At, &r.Expires); e != nil {
			return nil, e
		}
		records = append(records, r)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	snapshots := map[string]bonusSnapshot{}
	results := []bonusHistory{}
	for _, rec := range records {
		row := rec.bonusHistory
		row.Shared = strings.HasPrefix(rec.sid, "sg-")
		var grant renewalGrant
		e = persist.Load(tx, "commerce-grant/"+row.Order, &grant)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if packs && grant.Quantity == 0 {
			continue
		}
		row.Admin = grant.Note != ""
		row.Bytes = grant.UnitBytes * uint64(max(grant.Quantity, 1))
		if packs && grant.Bonus == nil && row.State == "completed" {
			sid, until, _, err := readSubscription(tx, user, row.Plan)
			if err != nil {
				return nil, err
			}
			if sid != rec.sid || until == 0 {
				row.State = "stopped"
			} else if until != row.Expires || until <= now.Unix() {
				row.State = "expired"
			}
		}
		row.Validity = grant.Validity
		if grant.Bonus != nil {
			row.Expires = grant.Bonus.Expires
			if row.State == "completed" {
				sid, until, _, err := readSubscription(tx, user, row.Plan)
				if err != nil {
					return nil, err
				}
				if sid != rec.sid || until == 0 {
					row.State = "stopped"
				} else if row.Expires <= now.Unix() {
					row.State = "expired"
				} else {
					snap, ok := snapshots[sid]
					if !ok {
						snap, err = bonusSnapshotFor(tx, user, sid, cur, now)
						if err != nil {
							return nil, err
						}
						snapshots[sid] = snap
					}
					v, ok := snap.available[grant.Bonus.ID]
					if ok && v.Remaining <= grant.Bonus.Bytes {
						row.Remaining = &v.Remaining
						row.Unconfirmed = v.Unconfirmed
						row.AsOf = snap.asOf
					}
					row.Pending = snap.pending || !ok
					if until <= now.Unix() {
						row.State = "inactive"
					}
				}
			}
		}
		results = append(results, row)
	}
	return results, nil
}
