package control

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Keep a positive deadline throughout the existing scheduler, inventory,
// quota and node protocols. Zero always means a cancelled subscription.
const perpetualTerm int64 = 253402300799 // Max RFC3339 second in UTC

type individualTerms struct {
	Price   *int64 `json:"price,omitempty"`
	NoRenew bool   `json:"no_renew,omitempty"`
	NoAuto  bool   `json:"no_auto,omitempty"`
	Pinned  bool   `json:"pinned,omitempty"`
}

type contractRequest struct {
	Key        string  `json:"key"`
	Account    string  `json:"account"`
	Plan       string  `json:"plan"`
	Version    string  `json:"subscription_version"`
	Revision   int64   `json:"plan_version"`
	Note       string  `json:"note"`
	Confirm    bool    `json:"confirm"`
	Archive    bool    `json:"archive,omitempty"`
	Quota      *uint64 `json:"quota_bytes,omitempty"`
	Reserve    *int    `json:"reserve,omitempty"`
	Limit      *int    `json:"limit,omitempty"`
	Price      *int64  `json:"price,omitempty"`
	ResetPrice bool    `json:"reset_price,omitempty"`
	NoRenew    *bool   `json:"no_renew,omitempty"`
	NoAuto     *bool   `json:"no_auto,omitempty"`
	AllowSync  bool    `json:"allow_sync,omitempty"`
	Extend     int     `json:"extend_days,omitempty"`
	Expires    int64   `json:"expires,omitempty"`
	Permanent  bool    `json:"permanent,omitempty"`
}

func individualKey(id string) string { return "commerce/individual/" + id }
func loadIndividual(db persist.DB, id string) (individualTerms, error) {
	var terms individualTerms
	e := persist.Load(db, individualKey(id), &terms)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return terms, e
}

func contractView(tx *sql.Tx, sid string, p commercePlan) (map[string]any, error) {
	t, e := loadIndividual(tx, sid)
	if e != nil {
		return nil, e
	}
	effective, e := effectivePlan(tx, sid, p)
	if e != nil {
		return nil, e
	}
	v := map[string]any{"terms": t, "quota_bytes": effective.Limits.QuotaBytes, "plan_price": p.Price, "days": p.Days}
	if effective.Self != nil {
		v["limit"] = effective.Self.Grant.Limit
		v["reserve"] = effective.Self.Reserve
	}
	return v, nil
}

func (in contractRequest) expiry(until int64, now time.Time) (int64, error) {
	if in.Extend < 0 || in.Extend > 3650 || in.Permanent && (in.Expires != 0 || in.Extend != 0) || in.Expires != 0 && in.Extend != 0 {
		return 0, problem(422, "延期天数须为 1 至 3650，仅可选择一种期限变更")
	}
	switch {
	case in.Permanent:
		return perpetualTerm, nil
	case in.Extend > 0:
		until = max(until, now.Unix()) + int64(in.Extend)*86400
	case in.Expires != 0:
		until = in.Expires
	case until == perpetualTerm:
		return until, nil
	}
	if until <= now.Unix() || until > now.AddDate(25, 0, 0).Unix() {
		return 0, problem(422, "请指定未来 25 年内的到期时间，或选择永久")
	}
	return until, nil
}

func (in contractRequest) change(old commercePlan, t individualTerms) (commercePlan, individualTerms, error) {
	p := old
	if in.Price != nil && (in.ResetPrice || *in.Price < 0 || *in.Price > commerceMaxCents) {
		return p, t, problem(422, "请核对续费价或恢复套餐定价")
	}
	if in.ResetPrice {
		t.Price = nil
	} else if in.Price != nil {
		t.Price = in.Price
	}
	if in.NoRenew != nil {
		t.NoRenew = *in.NoRenew
	}
	if in.NoAuto != nil {
		t.NoAuto = *in.NoAuto
	}
	if in.Quota != nil {
		if *in.Quota > maxPackQuota {
			return p, t, problem(422, "订阅流量超过上限")
		}
		p.Limits.QuotaBytes = *in.Quota
		if *in.Quota == 0 {
			p.Limits.Direction, p.Limits.Reset = "", ""
			p.Limits.ResetDay, p.Limits.MultiplierMilli = 0, 0
		}
	}
	if in.Reserve != nil || in.Limit != nil {
		if p.Self == nil {
			return p, t, problem(422, "固定套餐不能设置自助规则和预留端口")
		}
		copy := *p.Self
		p.Self = &copy
		if in.Reserve != nil {
			p.Self.Reserve = *in.Reserve
		}
		if in.Limit != nil {
			p.Self.Grant.Limit = *in.Limit
		}
	}
	if in.AllowSync {
		t.Pinned = false
	} else if old.contractHash() != p.contractHash() {
		t.Pinned = true
	}
	return p, t, nil
}

// The stamp doubles as a tombstone. Retain the service lock, historical
// orders and sales counter. A later purchase must confirm the new stamp.
func isArchived(stamp []byte) bool { return bytes.HasPrefix(stamp, []byte(`"archive/`)) }
func archiveSubscription(tx *sql.Tx, sid, key string) error {
	return persist.Save(tx, "commerce-stamp/"+sid, "archive/"+key)
}

type contractRecord struct {
	Request contractRequest
	Terms   individualTerms
	Order   string
}

func settleContract(tx *sql.Tx, o commerceOrder) error {
	if o.Kind != "contract" && o.Kind != "stop" {
		return nil
	}
	var record contractRecord
	e := persist.Load(tx, "commerce/contract-order/"+o.ID, &record)
	if o.Kind == "stop" && errors.Is(e, sql.ErrNoRows) {
		return persist.Save(tx, individualKey(o.Service), individualTerms{})
	}
	if e != nil {
		return e
	}
	if record.Order != o.ID || record.Request.Account != o.Account || record.Request.Plan != o.Plan || record.Request.Archive != (o.Kind == "stop") {
		return problem(409, "合同与订阅不匹配")
	}
	// Require fresh opt-in after every administrator change, even if the
	// new price is lower. Never alter a mandate until deployment succeeds.
	b, e := loadRenewalBook(tx)
	if e != nil {
		return e
	}
	delete(b.Choices, o.Account+"/"+o.Plan)
	if e = persist.Save(tx, renewalBookKey, b); e != nil {
		return e
	}
	if record.Request.Archive {
		if e = archiveSubscription(tx, o.Service, record.Request.Key); e != nil {
			return e
		}
	}
	return persist.Save(tx, individualKey(o.Service), record.Terms)
}

func (s *Server) editSubscription(r *http.Request) (any, error) {
	var cmd contractRequest
	if e := decode(r, &cmd); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out any
	e := s.db.Update(func(tx *sql.Tx) error {
		if e := commerceSettleTx(tx); e != nil {
			return e
		}
		var e error
		out, e = applySubscription(tx, cmd, time.Now().UTC())
		return e
	})
	return out, e
}

func applySubscription(tx *sql.Tx, in contractRequest, now time.Time) (any, error) {
	if !commerceKey.MatchString(in.Key) || !commerceKey.MatchString(in.Account) || !commerceKey.MatchString(in.Plan) || !in.Confirm || !commerceText(in.Note, 160) {
		return nil, problem(422, "请确认订阅信息并填写变更原因")
	}
	ref := identity.Hash("contract/" + in.Key)
	key := "commerce/contract-order/" + ref
	var prior contractRecord
	if e := persist.Load(tx, key, &prior); e == nil {
		if paymentFingerprint(prior.Request) != paymentFingerprint(in) {
			return nil, problem(409, "请求编号已用于其他订阅变更")
		}
		if prior.Order == "" {
			return map[string]string{"state": "completed"}, nil
		}
		order, _, e := commerceLookupOrder(tx, prior.Order)
		return order, e
	} else if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}

	sid, until, version, e := readSubscription(tx, in.Account, in.Plan)
	if e != nil {
		return nil, e
	}
	if sid == "" || version != in.Version {
		return nil, problem(409, "订阅已更新，请刷新后重新确认")
	}
	p, e := salePlan(tx, in.Plan)
	if e != nil {
		return nil, e
	}
	if in.Revision != p.Revision {
		return nil, problem(409, "套餐已修改，请重新核对")
	}
	if e = availableSubscription(tx, in.Account, in.Plan); e != nil {
		return nil, e
	}
	queue, e := readPlanQueue(tx)
	if e != nil {
		return nil, e
	}
	d, e := active(tx)
	if e != nil {
		return nil, e
	}
	if d.Job.ID != "" || queue.Active[in.Plan] != "" {
		return nil, problem(409, "请等待当前下发和套餐同步完成")
	}
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	rules, _, _ := editRules(cur.Catalog, sid)
	record := contractRecord{Request: in, Order: ref}
	o := commerceOrder{ID: ref, Account: in.Account, Plan: in.Plan, Service: sid, Kind: "contract", Created: now.Unix(), State: "pending"}
	if in.Archive {
		if until > now.Unix() || in.Quota != nil || in.Limit != nil || in.Reserve != nil || in.Price != nil || in.ResetPrice || in.NoRenew != nil || in.NoAuto != nil || in.AllowSync || in.Extend != 0 || in.Expires != 0 || in.Permanent {
			return nil, problem(409, "只能单独归档已停用或已到期订阅")
		}
		if p.Self != nil && len(rules) != 0 {
			return nil, problem(409, "请先移除或迁移此订阅的全部自助规则")
		}
		if until == 0 {
			var prior string
			if e = tgLoad(tx, "commerce-stamp/"+sid, &prior); e != nil {
				return nil, e
			}
			if strings.HasPrefix(prior, "archive/") {
				return nil, problem(409, "订阅已归档")
			}
			for _, v := range cur.Catalog.Services {
				if v.ID == sid && (!v.Disabled || v.Owner != "portal-"+in.Account) {
					return nil, problem(409, "线路仍有效或归属不一致")
				}
			}
			record.Order = ""
			if e = persist.Save(tx, key, record); e != nil {
				return nil, e
			}
			if e = archiveSubscription(tx, sid, in.Key); e != nil {
				return nil, e
			}
			return map[string]string{"state": "completed"}, audit(tx, "admin", "subscription_archive", sid+"/"+ref)
		}
		o.Kind = "stop"
	} else {
		if until == 0 {
			return nil, problem(409, "已取消订阅不能修改合同")
		}
		enabled, e := tgEnabled(tx, in.Account)
		if e != nil {
			return nil, e
		}
		if !enabled {
			return nil, problem(409, "账户已禁用")
		}
		o.Expires, e = in.expiry(until, now)
		if e != nil {
			return nil, e
		}
		if !p.cumulative() && until <= now.Unix() {
			if e = p.reserve(tx, o, until, now.Unix()); e != nil {
				return nil, e
			}
		}
	}
	old, e := authorizedProduct(tx, cur, in.Account, p, sid, until, o.Kind, now)
	if e != nil {
		return nil, e
	}
	svc, e := subscriptionService(tx, cur, old, in.Account, sid, until, o.Kind)
	if e != nil {
		return nil, e
	}
	next := old
	if in.Archive {
		svc.Disabled = true
	} else {
		t, e := loadIndividual(tx, sid)
		if e != nil {
			return nil, e
		}
		next, record.Terms, e = in.change(old, t)
		if e != nil {
			return nil, e
		}
		if o.Expires == until && next.contractHash() == old.contractHash() && paymentFingerprint(t) == paymentFingerprint(record.Terms) {
			return nil, problem(422, "合同没有变化")
		}
		next.Price = p.Price
		// Periods are current listing terms, never frozen resource limits.
		// A private price may not support every optional percentage.
		next.Periods = nil
		if record.Terms.Price != nil {
			next.Price = *record.Terms.Price
		}
		if e = next.prepare(cur.Catalog); e != nil {
			return nil, e
		}
		if svc.Limits != nil {
			extra := max(svc.Limits.QuotaBytes, old.Limits.QuotaBytes) - old.Limits.QuotaBytes
			if extra > maxPackQuota-next.Limits.QuotaBytes || next.Limits.QuotaBytes == 0 && (extra != 0 || svc.Limits.Bonus.Next(now.Unix()) != 0) {
				return nil, problem(409, "请保留尚未失效的流量包或赠量")
			}
		}
		if next.Self == nil {
			svc, e = projectedService(svc, old, next, until)
			if e != nil {
				return nil, e
			}
			svc.Limits.ExpiresAt = renewalExpiry(o.Expires)
			if e = svc.Limits.Validate(); e != nil {
				return nil, problem(422, e.Error())
			}
		} else if next.Self.Grant.Limit > 0 && len(rules) > next.Self.Grant.Limit {
			return nil, problem(409, "规则上限低于当前使用量，请先迁移或删除多余规则")
		}
	}
	if e = persist.Save(tx, key, record); e != nil {
		return nil, e
	}
	if e = audit(tx, "admin", "subscription_"+o.Kind, sid+"/"+ref); e != nil {
		return nil, e
	}
	return provisionSubscription(tx, cur, next, o, svc, renewalQuote{}, until, now, paymentFingerprint(in), false)
}
