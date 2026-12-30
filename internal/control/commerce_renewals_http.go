package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type renewalSettings struct {
	Plan string `json:"plan"`
	renewalRule
}
type renewalCommand struct {
	Action              string `json:"action"`
	Account             string `json:"account"`
	Plan                string `json:"plan"`
	Key                 string `json:"key"`
	SubscriptionVersion string `json:"subscription_version,omitempty"`
	renewalQuote
}

func (s *Server) renewalRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /commerce/renewals/grant", s.trafficGrantAPI)
	s.adminRoute(mux, "POST /commerce/renewals/grant", s.trafficGrantAPI)
	s.adminRoute(mux, "GET /commerce/renewals", func(r *http.Request) (any, error) {
		var result any
		err := s.db.Update(func(tx *sql.Tx) error {
			b, e := loadRenewalBook(tx)
			if e != nil {
				return e
			}
			plans, e := commerceRows(tx, `SELECT id,enabled,body FROM commerce_plans WHERE ?='' OR
  enabled=1 AND (id IN (SELECT plan FROM commerce_grants WHERE account=?) OR json_extract(CAST(body AS TEXT),'$.public')=1)
  OR id IN (SELECT plan FROM commerce_subscriptions WHERE account=?) ORDER BY rowid DESC`, "", "", "")
			if e != nil {
				return e
			}
			for _, row := range plans {
				var p commercePlan
				if e = json.Unmarshal(row["body"].([]byte), &p); e != nil {
					return e
				}
				delete(row, "body")
				row["selfservice"] = p.Self != nil
				row["name"], row["price"], row["days"], row["quota"], row["rule"] = p.Name, p.Price, p.Days, p.Limits.QuotaBytes, b.Plans[p.ID]
			}
			result = plans
			return nil
		})
		return result, err
	})
	s.adminRoute(mux, "POST /commerce/renewals", func(r *http.Request) (any, error) {
		var cmd renewalSettings
		if e := decode(r, &cmd); e != nil {
			return nil, e
		}
		return nil, s.db.Update(func(tx *sql.Tx) error { return configureRenewals(tx, cmd) })
	})
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /api/v2/portal/renewals", func(w http.ResponseWriter, r *http.Request) {
			var cmd renewalCommand
			if method == "POST" {
				if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
					write(w, nil, problem(415, "需发送 application/json"))
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
				if e := decode(r, &cmd); e != nil {
					write(w, nil, e)
					return
				}
			}
			var result any
			s.mu.Lock()
			err := s.db.Update(func(tx *sql.Tx) error {
				user, e := commercePrincipal(tx, r)
				if e != nil {
					return e
				}
				if method == "POST" && cmd.Account != user {
					return problem(401, "登录状态已变更，请刷新")
				}
				if e = commerceSettleTx(tx); e != nil {
					return e
				}
				if method == "GET" {
					result, e = renewalPortalState(tx, user)
					return e
				}
				if !commerceKey.MatchString(cmd.Plan) {
					return problem(422, "套餐标识无效")
				}
				if cmd.Action != "pack" && (cmd.PackBytes != nil || cmd.Quantity != nil || cmd.CycleExpires != 0) {
					return problem(422, "仅购买流量包可选择档位和份数")
				}
				switch cmd.Action {
				case "enable", "disable":
					return chooseRenewal(tx, user, cmd)
				case "pack", "checkin":
					result, e = renewalOrderTx(tx, user, cmd)
					return e
				default:
					return problem(400, "不支持的续费操作")
				}
			})
			s.mu.Unlock()
			write(w, result, err)
		})
	}
}

func configureRenewals(tx *sql.Tx, cmd renewalSettings) error {
	p, e := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", cmd.Plan)
	if e != nil {
		return e
	}
	b, e := loadRenewalBook(tx)
	if e != nil {
		return e
	}
	if cmd.Version != b.Plans[cmd.Plan].Version {
		return problem(409, "套餐选项已变更，请刷新")
	}
	if cmd.Auto && p.Price <= 0 {
		return problem(422, "只有付费套餐可以开启余额自动续费")
	}
	if e = cmd.validatePacks(p.Limits.QuotaBytes); e != nil {
		return e
	}
	if e = cmd.validateCheckin(p.Limits.QuotaBytes); e != nil {
		return e
	}
	if cmd.Auto || cmd.PackBytes > 0 || cmd.checkinActive() {
		if e = renewalCheckMode(tx, cmd.Plan); e != nil {
			return e
		}
	}
	if !cmd.Auto {
		for k, c := range b.Choices {
			if c.Plan == cmd.Plan {
				delete(b.Choices, k)
			}
		}
	}
	cmd.Version = identity.Random()
	b.Plans[cmd.Plan] = cmd.renewalRule
	if e = persist.Save(tx, renewalBookKey, b); e != nil {
		return e
	}
	return audit(tx, "admin", "commerce_renewal_settings", cmd.Plan)
}

func renewalAvailable(tx *sql.Tx, user string, p commercePlan) (bool, error) {
	sid, until, _, err := readSubscription(tx, user, p.ID)
	if err != nil {
		return false, err
	}
	access, e := p.permission(tx, user, sid, until, time.Now().Unix())
	return access.Allowed, e
}

func chooseRenewal(tx *sql.Tx, user string, cmd renewalCommand) error {
	b, e := loadRenewalBook(tx)
	if e != nil {
		return e
	}
	key := user + "/" + cmd.Plan
	if cmd.Action == "disable" {
		delete(b.Choices, key)
	} else {
		rule := b.Plans[cmd.Plan]
		if !rule.Auto || rule.Version == "" || cmd.Version != rule.Version {
			return problem(409, "自动续费未开放或套餐选项已变更")
		}
		if e = renewalCheckMode(tx, cmd.Plan); e != nil {
			return e
		}
		var sid string
		var expires int64
		if e = tx.QueryRow("SELECT service,expires FROM commerce_subscriptions WHERE account=? AND plan=?", user, cmd.Plan).Scan(&sid, &expires); e != nil {
			return e
		}
		if expires <= time.Now().Unix() || expires != cmd.Expires {
			return problem(409, "订阅已到期、停用或期限已改变")
		}
		p, e := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", cmd.Plan)
		if e != nil {
			return e
		}
		terms, e := loadIndividual(tx, sid)
		if e != nil {
			return e
		}
		p, e = renewalProduct(tx, sid, p)
		if e != nil {
			return e
		}
		if terms.NoAuto || p.Price <= 0 {
			return problem(409, "此订阅不允许余额自动续费")
		}
		if cmd.SubscriptionVersion != "" || terms.Price != nil {
			_, _, version, e := readSubscription(tx, user, p.ID)
			if e != nil {
				return e
			}
			if cmd.SubscriptionVersion != version {
				return problem(409, "订阅合同已变化，请重新核对续费价")
			}
		}
		ok, e := renewalAvailable(tx, user, p)
		if e != nil {
			return e
		}
		if !ok {
			return problem(409, "套餐已停售或无购买权限")
		}
		b.Choices[key] = renewalChoice{User: user, Plan: p.ID, Service: sid, Expires: expires, Price: p.Price, Days: p.Days}
	}
	if e = persist.Save(tx, renewalBookKey, b); e != nil {
		return e
	}
	return audit(tx, "portal:"+user, "commerce_renewal_"+cmd.Action, cmd.Plan)
}

func renewalPortalState(tx *sql.Tx, user string) (any, error) {
	b, e := loadRenewalBook(tx)
	if e != nil {
		return nil, e
	}
	rows, e := commerceRows(tx, `SELECT account,plan,service,expires,v FROM commerce_subscriptions LEFT JOIN kv ON k='commerce-stamp/' || service WHERE ?='' OR account=? ORDER BY expires DESC`, user, user)
	if e != nil {
		return nil, e
	}
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	services := map[string]spec.Service{}
	for _, svc := range cur.Catalog.Services {
		if !svc.Disabled && svc.Owner == "portal-"+user {
			services[svc.ID] = svc
		}
	}
	now := time.Now().UTC()
	var offer *checkinOffer
	result := []map[string]any{}
	for _, row := range rows {
		id, until := row["plan"].(string), row["expires"].(int64)
		rule := b.Plans[id]
		svc := services[row["service"].(string)]
		if until <= now.Unix() || rule.Version == "" {
			continue
		}
		p, e := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", id)
		if e != nil {
			return nil, e
		}
		p, e = renewalProduct(tx, row["service"].(string), p)
		if e != nil {
			return nil, e
		}
		if p.Self != nil {
			svc, e = subscriptionService(tx, cur, p, user, row["service"].(string), until, "pack")
			if e != nil {
				continue
			}
		}
		if svc.Limits == nil || svc.Limits.ExpiresAt != renewalExpiry(until) {
			continue
		}
		added := max(svc.Limits.QuotaBytes, p.Limits.QuotaBytes) - p.Limits.QuotaBytes
		if !rule.Auto && rule.PackBytes == 0 && !rule.checkinActive() && added == 0 && svc.Limits.Bonus == nil {
			continue
		}
		terms, e := loadIndividual(tx, svc.ID)
		if e != nil {
			return nil, e
		}
		if terms.NoAuto || terms.NoRenew || until == perpetualTerm || p.Price <= 0 {
			rule.Auto = false
		}
		access, e := p.saleAccess(tx, user, svc.ID, until, now.Unix(), false)
		available := access.Allowed
		if e != nil {
			return nil, e
		}
		choice := b.Choices[user+"/"+id]
		reward := rule.checkinReward(user, id, now)
		if reward > 0 && offer == nil {
			today, e := currentCheckin(tx, user, now)
			if e != nil {
				return nil, e
			}
			offer = &today
		}
		stamp, _ := row["v"].([]byte)
		canAdd := available && packPeriod(p.Limits, now, until) && svc.Limits.QuotaBytes <= maxPackQuota
		type option struct {
			renewalPack
			MaxQuantity int `json:"max_quantity"`
		}
		options := []option{}
		checkinAllowed := canAdd
		var blocked string
		if rule.independent() && reward > 0 {
			checkinAllowed = available
			if e = allowDated(tx, cur, p, svc); e != nil {
				var rejected *fail
				if !errors.As(e, &rejected) {
					return nil, e
				}
				blocked = rejected.msg
				checkinAllowed = false
			}
		}
		rewardView := reward
		if len(rule.CheckinTiers) > 0 {
			rewardView = 0
		}
		packAllowed := available && p.Limits.QuotaBytes > 0 && svc.Limits.QuotaBytes < maxPackQuota
		var packBlocked string
		if packAllowed && !packPeriod(p.Limits, now, until) && rule.PackBytes > 0 {
			if e = allowDated(tx, cur, p, svc); e != nil {
				var rejected *fail
				if !errors.As(e, &rejected) {
					return nil, e
				}
				packAllowed = false
				packBlocked = rejected.msg
			}
		}
		if packAllowed {
			for _, pack := range rule.tiers() {
				if n := rule.packLimit(pack, packReserved(*svc.Limits, now)); n > 0 {
					options = append(options, option{pack, n})
				}
			}
		}
		result = append(result, map[string]any{
			"plan": id, "name": p.Name, "price": p.Price, "days": p.Days, "expires": until, "rule": rule,
			"active": choice.Service == svc.ID && choice.Expires == until, "available": available,
			"subscription_version": subscriptionVersion(svc.ID, until, stamp),
			"quota":                svc.Limits.QuotaBytes, "added_bytes": added,
			"cycle_expires": packExpiry(p.Limits, until, now), "pack_blocked": packBlocked,
			"pack_options": options, "pack_allowed": len(options) > 0 && options[0].Bytes == rule.PackBytes,
			"checkin_reward_bytes": rewardView, "checkin_active": reward > 0, "checkin_blocked": blocked, "shared": p.Self != nil,
			"checkin_expires": rule.grantExpiry(p.Limits, until, now),
			"checkin_allowed": checkinAllowed && reward > 0 && offer.Key != "" && reward <= maxPackQuota-svc.Limits.QuotaBytes,
		})
	}
	packs, e := bonusHistoryOf(tx, user, cur, now, true)
	if e != nil {
		return nil, e
	}
	history, e := bonusHistoryOf(tx, user, cur, now, false)
	if e != nil {
		return nil, e
	}
	return map[string]any{"account": user, "subscriptions": result, "checkin": offer, "checkin_history": history, "pack_history": packs}, nil
}
