package control

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func packExpiry(l spec.ServiceLimits, expires int64, now time.Time) int64 {
	// Only the UTC accounting cycle applies, regardless of check-in policy.
	return (renewalRule{CheckinValidity: "cycle"}).grantExpiry(l, expires, now)
}

func packReserved(l spec.ServiceLimits, now time.Time) uint64 {
	total := l.QuotaBytes
	if l.Bonus != nil {
		for _, g := range l.Bonus.Grants {
			if g.Expires > now.Unix() {
				total += g.Bytes
			}
		}
	}
	return total
}

func showOrderGrant(tx *sql.Tx, row map[string]any, admin bool) error {
	if row["kind"] != "pack" && row["kind"] != "admin_pack" {
		return nil
	}
	var grant renewalGrant
	if err := loadOrderGrant(tx, row["id"].(string), &grant); err != nil {
		return err
	}
	if !admin {
		grant.Note = ""
	}
	if grant.Quantity > 0 {
		row["grant"] = grant
	}
	return nil
}

func loadOrderGrant(tx *sql.Tx, id string, g *renewalGrant) error {
	err := persist.Load(tx, "commerce-grant/"+id, g)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} // legacy records
	return err
}

type trafficGrantRequest struct {
	Account      string `json:"account"`
	Plan         string `json:"plan,omitempty"`
	Key          string `json:"key"`
	Version      string `json:"subscription_version"`
	CycleExpires int64  `json:"cycle_expires"`
	Bytes        uint64 `json:"bytes"`
	Note         string `json:"note"`
	Confirm      bool   `json:"confirm"`
}

type trafficGrantTarget struct {
	Plan         string `json:"plan"`
	Service      string `json:"service"`
	Name         string `json:"name"`
	Version      string `json:"subscription_version"`
	Expires      int64  `json:"expires"`
	CycleExpires int64  `json:"cycle_expires"`
	Maximum      uint64 `json:"maximum"`
	Shared       bool   `json:"shared"`
	product      commercePlan
	service      spec.Service
}

// A grant is tied to the purchased resource snapshot. It does not require
// the product to be currently listed or configured for public pack sales.
func grantTargets(tx *sql.Tx, cur snapshot, user, plan string, now time.Time) ([]trafficGrantTarget, error) {
	ok, err := tgEnabled(tx, user)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, problem(409, "账户不可用")
	}
	rows, err := commerceRows(tx, `SELECT account,plan,service,expires,v FROM commerce_subscriptions LEFT JOIN kv ON k='commerce-stamp/' || service WHERE ?='' OR account=? ORDER BY expires DESC`, user, user)
	if err != nil {
		return nil, err
	}
	targets := []trafficGrantTarget{}
	for _, row := range rows {
		id, sid, until := row["plan"].(string), row["service"].(string), row["expires"].(int64)
		if until <= now.Unix() || plan != "" && plan != id {
			continue
		}
		p, e := salePlan(tx, id)
		if e != nil {
			return nil, e
		}
		p, e = renewalProduct(tx, sid, p)
		if e != nil {
			return nil, e
		}
		if p.Limits.QuotaBytes == 0 {
			continue
		}
		if e = renewalCheckMode(tx, id); e != nil {
			var rejected *fail
			if !errors.As(e, &rejected) {
				return nil, e
			}
			continue
		}
		binding, e := commerceBinding(cur.Catalog, p)
		if e != nil || !identity.Matches(binding, p.Binding) {
			continue
		}
		svc, e := subscriptionService(tx, cur, p, user, sid, until, "admin_pack")
		if e != nil {
			var rejected *fail
			if !errors.As(e, &rejected) {
				return nil, e
			}
			continue
		}
		if svc.ID != sid || svc.Limits == nil || svc.Limits.ExpiresAt != renewalExpiry(until) {
			continue
		}
		used := packReserved(*svc.Limits, now)
		if used >= maxPackQuota {
			continue
		}
		stamp, _ := row["v"].([]byte)
		targets = append(targets, trafficGrantTarget{Plan: id, Service: sid, Name: p.Name, Version: subscriptionVersion(sid, until, stamp), Expires: until,
			CycleExpires: packExpiry(p.Limits, until, now), Maximum: maxPackQuota - used, Shared: p.Self != nil, product: p, service: svc})
	}
	return targets, nil
}

func grantTraffic(tx *sql.Tx, in trafficGrantRequest, now time.Time) (commerceOrder, error) {
	var empty commerceOrder
	if !in.Confirm || !commerceKey.MatchString(in.Key) || !commerceKey.MatchString(in.Account) || in.Plan != "" && !commerceKey.MatchString(in.Plan) || in.Version == "" || in.Bytes == 0 || in.Bytes > maxPackQuota || !commerceText(in.Note, 160) {
		return empty, problem(422, "请核对补量账号、订阅、字节数和备注后确认")
	}
	ref := identity.Hash("admin_pack/" + in.Key)
	digest := paymentFingerprint(in)
	prior, saved, err := commerceLookupOrder(tx, ref)
	if err == nil {
		if prior.Account != in.Account || prior.Kind != "admin_pack" || !identity.Matches(digest, saved) {
			return empty, problem(409, "补量请求与原操作不一致")
		}
		return prior, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}
	running, err := active(tx)
	if err != nil {
		return empty, err
	}
	if running.Job.ID != "" {
		return empty, problem(409, "其他变更尚未结束，请稍后重试")
	}
	cur, err := current(tx)
	if err != nil {
		return empty, err
	}
	choices, err := grantTargets(tx, cur, in.Account, in.Plan, now)
	if err != nil {
		return empty, err
	}
	if len(choices) != 1 {
		return empty, problem(409, "请指定一条有效的定额订阅")
	}
	target := choices[0]
	if !identity.Matches(target.Version, in.Version) || target.CycleExpires != in.CycleExpires || target.Maximum < in.Bytes {
		return empty, problem(409, "补量超限或订阅、计量周期已变化，请刷新后重试")
	}
	if err = availableSubscription(tx, in.Account, target.Plan); err != nil {
		return empty, err
	}
	order := commerceOrder{ID: ref, Account: in.Account, Plan: target.Plan, Service: target.Service, Kind: "admin_pack", State: "pending", Created: now.Unix()}
	quote := renewalQuote{adminGrant: &in, Expires: target.Expires, CycleExpires: target.CycleExpires}
	if err = commerceApplyPack(tx, target.product, &target.service, &order, quote, now); err != nil {
		return empty, err
	}
	var g renewalGrant
	if err = persist.Load(tx, "commerce-grant/"+ref, &g); err != nil {
		return empty, err
	}
	quote.PackBytes, quote.Quantity, quote.bonus = &g.UnitBytes, &g.Quantity, g.Bonus
	if err = audit(tx, "admin", "commerce_traffic_grant", in.Account+"/"+target.Service+"/"+ref); err != nil {
		return empty, err
	}
	return provisionSubscription(tx, cur, target.product, order, target.service, quote, target.Expires, now, digest, false)
}

func (s *Server) trafficGrantAPI(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可补流量")
	}
	var in trafficGrantRequest
	if r.Method == "POST" {
		if err := decode(r, &in); err != nil {
			return nil, err
		}
	} else {
		in.Account = r.URL.Query().Get("account")
		if !commerceKey.MatchString(in.Account) {
			return nil, problem(422, "请指定账户")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	err := s.db.Update(func(tx *sql.Tx) error {
		if e := commerceSettleTx(tx); e != nil {
			return e
		}
		now := time.Now().UTC()
		var e error
		if r.Method == "POST" {
			result, e = grantTraffic(tx, in, now)
		} else {
			cur, err := current(tx)
			if err != nil {
				return err
			}
			result, e = grantTargets(tx, cur, in.Account, "", now)
		}
		return e
	})
	return result, err
}
