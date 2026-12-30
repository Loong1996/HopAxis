package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	renewalBookKey  = "commerce-renewals"
	renewalWindow   = 6 * time.Hour
	maxPackQuota    = 1<<53 - 1
	maxPackQuantity = 100
)

type renewalPack struct {
	Bytes uint64 `json:"bytes"`
	Price int64  `json:"price"`
}

type renewalRule struct {
	CheckinTiers    []checkinTier `json:"checkin_tiers,omitempty"`
	CheckinStart    string        `json:"checkin_start,omitempty"`
	CheckinValidity string        `json:"checkin_validity,omitempty"`
	CheckinMonths   int           `json:"checkin_months,omitempty"`
	Auto            bool          `json:"auto"`
	PackBytes       uint64        `json:"pack_bytes"`
	PackPrice       int64         `json:"pack_price"`
	Packs           []renewalPack `json:"packs,omitempty"`
	PackMaxQuantity int           `json:"pack_max_quantity,omitempty"`
	CheckinBytes    uint64        `json:"checkin_bytes"`
	CheckinMaxBytes uint64        `json:"checkin_max_bytes,omitempty"`
	CheckinEnd      string        `json:"checkin_end,omitempty"`
	Version         string        `json:"version"`
}
type renewalChoice struct {
	User, Plan, Service string
	Expires, Price      int64
	Days                int
}
type renewalBook struct {
	Plans   map[string]renewalRule
	Choices map[string]renewalChoice
}

func loadRenewalBook(db persist.DB) (renewalBook, error) {
	b := renewalBook{Plans: map[string]renewalRule{}, Choices: map[string]renewalChoice{}}
	err := persist.Load(db, renewalBookKey, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return b, nil
	}
	return b, err
}

// Both option setters must check the other mode in the same write transaction.
// The metered module installs its lookup during package initialization.
var commerceMeteredEnabled func(*sql.Tx, string) (bool, error)

func commerceRenewalsEnabled(tx *sql.Tx, plan string) (bool, error) {
	b, e := loadRenewalBook(tx)
	r := b.Plans[plan]
	return r.Auto || r.PackBytes != 0 || r.checkinActive(), e
}
func renewalCheckMode(tx *sql.Tx, plan string) error {
	if commerceMeteredEnabled == nil {
		return nil
	}
	on, err := commerceMeteredEnabled(tx, plan)
	if err != nil {
		return err
	}
	if on {
		return problem(409, "按量计费套餐不能启用余额续费、流量包或签到赠流量")
	}
	return nil
}

type renewalQuote struct {
	bonus      *spec.BonusGrant
	carryBytes *uint64 // Remaining independent grants for a confirmed term extension
	Version    string  `json:"version"`
	Expires    int64   `json:"expires"`
	PackBytes  *uint64 `json:"pack_bytes,omitempty"`
	Quantity   *int    `json:"quantity,omitempty"`
	// Only pack requests bind this here. Check-in already binds the version
	// through commercePurchase, and automatic renewals keep their old digest.
	subscriptionVersion string
}

func (q renewalQuote) digest(plan string) string {
	if q.PackBytes != nil || q.Quantity != nil || q.subscriptionVersion != "" {
		data, _ := json.Marshal([]any{plan, q.Version, q.Expires, q.PackBytes, q.Quantity, q.subscriptionVersion})
		return identity.Hash("pack/" + string(data))
	}
	return identity.Hash(plan + "/" + q.Version + "/" + strconv.FormatInt(q.Expires, 10))
}
func renewalExpiry(expires int64) string { return time.Unix(expires, 0).UTC().Format(time.RFC3339) }

// A byte grant must not be minted again on a Node's next UTC reset.
// We can safely sell on a cyclic plan only in its final accounting period.
func packPeriod(l spec.ServiceLimits, now time.Time, expires int64) bool {
	if expires <= now.Unix() || l.QuotaBytes == 0 {
		return false
	}
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	var next time.Time
	switch l.Reset {
	case "", "never":
		return true
	case "daily":
		next = day.AddDate(0, 0, 1)
	case "weekly":
		next = day.AddDate(0, 0, 7-(int(day.Weekday())+6)%7)
	case "monthly":
		month := day.AddDate(0, 0, 1-day.Day())
		boundary := func(m time.Time) time.Time {
			return m.AddDate(0, 0, min(max(l.ResetDay, 1), m.AddDate(0, 1, -1).Day())-1)
		}
		next = boundary(month)
		if !next.After(now) {
			next = boundary(month.AddDate(0, 1, 0))
		}
	default:
		return false
	}
	return expires <= next.Unix()
}

func commerceApplyPack(tx *sql.Tx, p commercePlan, svc *spec.Service, o *commerceOrder, q renewalQuote, now time.Time) error {
	b, e := loadRenewalBook(tx)
	if e != nil {
		return e
	}
	r := b.Plans[p.ID]
	var grant renewalGrant
	if o.Kind == "checkin" {
		bytes := r.checkinReward(o.Account, p.ID, now)
		if r.Version == "" || r.Version != q.Version || bytes == 0 {
			return problem(409, "签到赠流量已关闭或额度有变，请刷新")
		}
		grant = renewalGrant{UnitBytes: bytes, Quantity: 1, Validity: r.CheckinValidity}
		if r.independent() {
			cur, e := current(tx)
			if e != nil {
				return e
			}
			if e = allowDated(tx, cur, p, *svc); e != nil {
				return e
			}
			grant.Bonus = &spec.BonusGrant{ID: identity.Hash("grant/" + o.ID)[:24], Bytes: bytes, Expires: r.grantExpiry(p.Limits, q.Expires, now)}
		}
	} else {
		grant, e = r.quotePack(q)
		if e != nil {
			return e
		}
		if q.subscriptionVersion != "" {
			_, _, version, err := readSubscription(tx, o.Account, p.ID)
			if err != nil {
				return err
			}
			if !identity.Matches(q.subscriptionVersion, version) {
				return problem(409, "订阅已更新，请刷新后重新核对到期时间和额度")
			}
		}
	}
	if e = renewalCheckMode(tx, p.ID); e != nil {
		return e
	}
	if svc.Limits == nil || svc.Limits.ExpiresAt != renewalExpiry(q.Expires) || q.Expires <= now.Unix() || p.Limits.QuotaBytes == 0 || grant.Bonus == nil && !packPeriod(p.Limits, now, q.Expires) {
		return problem(409, "仅支持到期前不会再次重置额度的有效订阅")
	}
	limits := *svc.Limits
	bytes := grant.UnitBytes * uint64(grant.Quantity)
	expected := p.Limits
	expected.ExpiresAt = limits.ExpiresAt
	expected.QuotaBytes = limits.QuotaBytes
	expected.Bonus = limits.Bonus
	if limits != expected || limits.QuotaBytes < p.Limits.QuotaBytes || limits.QuotaBytes > maxPackQuota || bytes > maxPackQuota-limits.QuotaBytes {
		return problem(409, "额度与套餐不符或超过上限")
	}
	if grant.Bonus != nil {
		limits.Bonus, e = datedGrants(limits.Bonus, limits, grant.Bonus, now)
		if e != nil {
			return e
		}
	} else {
		limits.QuotaBytes += bytes
	}
	if e = limits.Validate(); e != nil {
		return problem(409, e.Error())
	}
	svc.Limits = &limits // never mutate deployment.Previous through a shared pointer
	o.Charged, o.Expires = grant.UnitPrice*int64(grant.Quantity), q.Expires
	return persist.Save(tx, "commerce-grant/"+o.ID, grant)
}

func commerceVerifyRenewal(tx *sql.Tx, p commercePlan, svc spec.Service, o commerceOrder, q renewalQuote, now time.Time) error {
	b, e := loadRenewalBook(tx)
	if e != nil {
		return e
	}
	c := b.Choices[o.Account+"/"+p.ID]
	if !b.Plans[p.ID].Auto || c.User != o.Account || c.Plan != p.ID || c.Service != svc.ID || c.Expires != q.Expires ||
		c.Expires > now.Add(renewalWindow).Unix() || c.Price != p.Price || c.Days != p.Days || p.Price <= 0 ||
		svc.Limits == nil || svc.Limits.ExpiresAt != renewalExpiry(c.Expires) {
		return problem(409, "当前订阅不符合自动续费条件")
	}
	return renewalCheckMode(tx, p.ID)
}

// Follow successful term extensions only. A stopped or lapsed subscription
// cannot transfer the old mandate to a later purchase of the same product.
func commerceRenewalSettled(tx *sql.Tx, o commerceOrder) error {
	if o.Kind == "pack" || o.Kind == "checkin" || o.Kind == "sync" || o.Kind == "bonus_expire" {
		return nil
	}
	b, e := loadRenewalBook(tx)
	if e != nil {
		return e
	}
	key := o.Account + "/" + o.Plan
	c, ok := b.Choices[key]
	if !ok {
		return nil
	}
	if o.Kind == "stop" || c.Expires <= o.Created || c.Service != o.Service {
		delete(b.Choices, key)
	} else {
		c.Expires = o.Expires
		b.Choices[key] = c
	}
	return persist.Save(tx, renewalBookKey, b)
}

func init() {
	register(module{App: "commerce", Routes: (*Server).renewalRoutes, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := s.commerceRenewDue(ctx, time.Now); err != nil {
					log.Printf("自动续费检查失败，%v", err)
				}
			}
		}
	}})
}

// The first read is a scheduling hint only. Recheck consent, account, stock,
// listing, binding, expiry, unsettled orders and funds in the order transaction.
func (s *Server) commerceRenewDue(ctx context.Context, clock func() time.Time) error {
	b, e := loadRenewalBook(s.db)
	if e != nil {
		return e
	}
	now := clock().UTC()
	var due []renewalChoice
	for _, c := range b.Choices {
		if c.Expires > now.Unix() && c.Expires <= now.Add(renewalWindow).Unix() {
			due = append(due, c)
		}
	}
	slices.SortFunc(due, func(a, b renewalChoice) int { return int(a.Expires - b.Expires) })
	for _, c := range due {
		if ctx.Err() != nil {
			return nil
		}
		var busy bool
		s.mu.Lock()
		e = s.db.Update(func(tx *sql.Tx) error {
			d, err := active(tx)
			if err != nil {
				return err
			}
			if d.Job.ID != "" {
				busy = true
				return nil
			}
			q := renewalQuote{Expires: c.Expires}
			// Permanent key per subscription term, independent of policy edits,
			// user toggles, restarts and even a completed rollback/refund.
			purchase := commercePurchase{Plan: c.Plan, Key: q.digest(c.Plan)}
			// An existing order can be awaiting settlement without holding
			// the deployment slot. Let the next candidate recheck active().
			_, err = commerceOrderTx(tx, c.User, purchase, "renew", q, clock().UTC())
			return err
		})
		s.mu.Unlock()
		var rejected *fail
		if e != nil && !errors.As(e, &rejected) {
			return e
		}
		if busy {
			return nil
		}
	}
	return nil
}
