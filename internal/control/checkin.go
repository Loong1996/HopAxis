package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// A day's slot belongs to the account, even if multiple plans are eligible.
// The server-issued key binds the confirmation to a Beijing calendar day.
// Only a fully compensated attempt can yield a fresh key on that day.
type checkinOffer struct {
	Day          string `json:"day"`
	State        string `json:"state"`
	Key          string `json:"key,omitempty"`
	Plan         string `json:"plan,omitempty"`
	GrantedBytes uint64 `json:"granted_bytes,omitempty"`
}

func checkinDay(now time.Time) string {
	return now.UTC().Add(8 * time.Hour).Format(time.DateOnly)
}

func checkinSlot(user string, now time.Time) string {
	return "commerce-checkin/" + user + "/" + checkinDay(now)
}

func currentCheckin(tx *sql.Tx, user string, now time.Time) (checkinOffer, error) {
	slot := checkinSlot(user, now)
	out := checkinOffer{Day: checkinDay(now), State: "available"}
	var last string
	err := persist.Load(tx, slot, &last)
	if err == nil {
		o, _, err := commerceLookupOrder(tx, last)
		if err != nil {
			return out, err
		}
		if o.Account != user || o.Kind != "checkin" || checkinSlot(user, time.Unix(o.Created, 0)) != slot {
			return out, errors.New("签到记录与订单不一致")
		}
		out.State, out.Plan = o.State, o.Plan
		if o.State != "failed" {
			// The advertised range may have changed since confirmation.
			var grant renewalGrant
			if err := persist.Load(tx, "commerce-grant/"+o.ID, &grant); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return out, err
			}
			out.GrantedBytes = grant.UnitBytes
			return out, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.Key = identity.Hash(slot + "/" + last)
	return out, nil
}

func (r renewalRule) validateCheckin(base uint64) error {
	if r.CheckinBytes == 0 && r.CheckinMaxBytes == 0 && r.CheckinEnd == "" {
		return nil
	}
	if base == 0 || base >= maxPackQuota || r.CheckinBytes == 0 || (r.CheckinMaxBytes != 0 && r.CheckinMaxBytes < r.CheckinBytes) || max(r.CheckinBytes, r.CheckinMaxBytes) > maxPackQuota-base {
		return problem(422, "请为定额套餐设置有效的签到赠量与上限，关闭时清空上限及截止日")
	}
	if r.CheckinEnd != "" {
		if _, err := time.Parse(time.DateOnly, r.CheckinEnd); err != nil {
			return problem(422, "请填写有效的签到截止日")
		}
	}
	return nil
}

// Sample from a stable account/day/plan seed. Refreshing, switching back
// to a plan or retrying a compensated order cannot reroll the reward.
func (r renewalRule) checkinReward(user, plan string, now time.Time) uint64 {
	if r.CheckinEnd != "" && checkinDay(now) > r.CheckinEnd {
		return 0
	}
	if r.CheckinMaxBytes <= r.CheckinBytes {
		return r.CheckinBytes
	}
	seed := sha256.Sum256([]byte(checkinSlot(user, now) + "/" + plan))
	return r.CheckinBytes + binary.BigEndian.Uint64(seed[:])%(r.CheckinMaxBytes-r.CheckinBytes+1)
}
