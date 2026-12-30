package control

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const directHoldsKey = "commerce/direct-ports/v1"

func directHolds(db persist.DB) (map[string]spec.SelfPortHold, error) {
	holds := make(map[string]spec.SelfPortHold)
	err := persist.Load(db, directHoldsKey, &holds)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err == nil && holds == nil {
		return nil, errors.New("待付款端口预占记录无效")
	}
	return holds, err
}
func attachCommerceHolds(db persist.DB, cur *snapshot) error {
	holds, err := directHolds(db)
	if err != nil {
		return err
	}
	for id, hold := range holds {
		if !strings.HasPrefix(id, "direct-") || !strings.HasPrefix(hold.Owner, "portal-") {
			return errors.New("待付款端口归属无效")
		}
		if cur.Plan.SelfHolds == nil {
			cur.Plan.SelfHolds = map[string]spec.SelfPortHold{}
		}
		cur.Plan.SelfHolds[id] = hold
	}
	return nil
}

func effectivePlan(db persist.DB, sid string, listed commercePlan) (commercePlan, error) {
	if sid == "" {
		return listed, nil
	}
	var p commercePlan
	if e := persist.Load(db, "commerce-effective/"+sid, &p); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return listed, nil
		}
		return p, e
	}
	if p.ID != listed.ID || (p.Self == nil) != (listed.Self == nil) {
		return p, problem(409, "已购套餐来源与当前资源不一致")
	}
	return p, nil
}

// Read an existing entitlement for price and renewal checks. An "sg-" ID is
// never written to the service catalog. Only its explicitly created rules
// participate in planning, activation and listener receipts.
func subscriptionService(tx *sql.Tx, cur snapshot, p commercePlan, user, sid string, until int64, kind string) (spec.Service, error) {
	var empty spec.Service
	if p.Self != nil {
		if sid == "" {
			return spec.Service{ID: "sg-" + identity.Random()}, nil
		}
		rec, err := selfLoad(tx, user)
		if err != nil {
			return empty, err
		}
		src, ok := rec.Sources[sid]
		if !ok || src.ID != sid || src.Plan != p.ID || src.Kind != "subscription" || !strings.HasPrefix(sid, "sg-") || until != 0 && src.Suspended && kind != "stop" {
			return empty, problem(409, "原自助权益状态或归属已变更")
		}
		svc := spec.Service{ID: sid}
		if src.Grant.Limits != nil {
			limits := *src.Grant.Limits
			if limits.QuotaBytes > maxPackQuota || src.ExtraBytes > maxPackQuota-limits.QuotaBytes {
				return empty, problem(409, "自助额度超出上限")
			}
			limits.QuotaBytes += src.ExtraBytes
			limits.ExpiresAt = src.Grant.ExpiresAt
			svc.Limits = &limits
		}
		return svc, nil
	}
	owner := "portal-" + user
	for _, existing := range cur.Catalog.Services {
		if existing.ID != sid {
			continue
		}
		if existing.Owner != owner || existing.DestinationID != p.Destination || existing.TemplateID != p.Template || kind != "stop" && existing.Disabled && until != 0 {
			return empty, problem(409, "原订阅配置不一致或已暂停，请联系管理员")
		}
		return existing, nil
	}
	if sid != "" && until != 0 {
		return empty, problem(409, "原订阅线路已移除，请联系管理员核对")
	}
	return spec.Service{ID: "cs-" + identity.Random(), Owner: owner, Name: p.Name + " · " + user[:min(7, len(user))], DestinationID: p.Destination, TemplateID: p.Template}, nil
}

func fixedSubscriptionPlan(tx *sql.Tx, cur snapshot, o commerceOrder, svc spec.Service) (spec.Catalog, spec.Plan, []string, error) {
	next := cur.Catalog
	next.Services = slices.Clone(next.Services)
	idx := slices.IndexFunc(next.Services, func(s spec.Service) bool { return s.ID == svc.ID })
	if idx < 0 {
		next.Services = append(next.Services, svc)
	} else {
		next.Services[idx] = svc
	}
	next, err := planner.ResolveCatalog(next)
	if err != nil {
		return next, spec.Plan{}, nil, problem(409, "套餐资源不可用")
	}
	if err = guardTargetPolicy(tx, cur.Catalog, next); err != nil {
		return next, spec.Plan{}, nil, err
	}
	if o.Kind != "stop" && !svc.Disabled {
		if e := accountCatalogWithHolds(tx, o.Account, cur.Catalog, next, nil, o.ID); e != nil {
			return next, spec.Plan{}, nil, e
		}
		for i, v := range next.Services {
			if v.ID != svc.ID || v.Limits == nil || v.Limits.RateMode != "shared" {
				continue
			}
			n := max(1, len(selfTemplateByID(next, v.TemplateID).Paths))
			if v.Limits.RateShares != 0 {
				if v.Limits.RateShares != n {
					return next, spec.Plan{}, nil, problem(409, "入口数改变，请重新核对共享带宽")
				}
				break
			}
			if v.UpMbps > 0 && v.UpMbps < n || v.DownMbps > 0 && v.DownMbps < n {
				return next, spec.Plan{}, nil, problem(409, "共享带宽不足以为每个入口分配 1 Mbit/s")
			}
			limits := *v.Limits
			limits.RateShares = n
			next.Services[i].Limits = &limits
			next.Services[i].UpMbps = v.UpMbps / n
			next.Services[i].DownMbps = v.DownMbps / n
		}
	}
	planned, err := planner.Build(next, cur.Plan)
	if err != nil || len(next.Services) > spec.MaxServices {
		return next, spec.Plan{}, nil, problem(409, "未能分配套餐线路，请联系管理员检查端口池")
	}
	if o.Kind != "stop" && !svc.Disabled {
		if e := checkAccountEntries(tx, o.Account, svc.ID, planned); e != nil {
			return next, spec.Plan{}, nil, e
		}
	}
	nodes, err := required(tx, cur.Plan, planned)
	if err != nil || o.Kind != "stop" && !svc.Disabled && commerceCheckPath(tx, planned, svc.ID, nodes) != nil {
		return next, spec.Plan{}, nil, problem(409, "节点暂不可用或未支持套餐策略，请稍后再试")
	}
	return next, planned, nodes, nil
}

func writeCommerceOrder(tx *sql.Tx, o commerceOrder, digest string, p commercePlan) error {
	if o.Term != nil {
		if err := persist.Save(tx, "commerce-term/"+o.ID, o.Term); err != nil {
			return err
		}
	}
	if err := persist.Save(tx, "commerce-plan-snapshot/"+o.ID, p); err != nil {
		return err
	}
	_, err := tx.Exec("INSERT INTO commerce_orders("+commerceOrderFields+",digest) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
		o.ID, o.Account, o.Plan, o.Service, o.Kind, o.Charged, o.Expires, o.Created, o.State, o.Commission, digest)
	return err
}

func updateAwaitingOrder(tx *sql.Tx, id, state string) error {
	row, err := tx.Exec("UPDATE commerce_orders SET state=? WHERE id=? AND state='awaiting'", state, id)
	if err != nil {
		return err
	}
	if n, e := row.RowsAffected(); e != nil || n != 1 {
		return problem(409, "待付款订单状态已变化")
	}
	return nil
}

// Balance, online, gift, redemption and synchronization use the same
// deployment and compensation path. With no Node work the entitlement is
// made visible atomically, without waiting for a nonexistent listener.
func provisionSubscription(tx *sql.Tx, cur snapshot, p commercePlan, o commerceOrder, svc spec.Service, q renewalQuote, oldUntil int64, now time.Time, digest string, awaiting bool) (commerceOrder, error) {
	var next spec.Catalog
	var planned spec.Plan
	var pending []string
	var err error
	if p.Self != nil {
		if o.Kind == "purchase" || o.Kind == "online" || o.Kind == "renew" || o.Kind == "gift" || o.Kind == "redeem" {
			q.carryBytes = new(uint64)
		}
		next, err = selfProductOrder(tx, p, o, q, cur)
		if err == nil && o.Kind == "contract" {
			for i, v := range next.Services {
				if v.Self == nil || v.Self.Source != o.Service {
					continue
				}
				prior := cur.Catalog.Services[i]
				if !prior.Disabled && v.Disabled || prior.Disabled && !v.Disabled && oldUntil > now.Unix() {
					return o, problem(409, "合同变更会改变已有规则的启停状态，请先核对规则和保留端口")
				}
			}
		}
		if err == nil {
			planned, pending, err = selfProductPreflight(tx, p, o, cur, next)
		}
	} else {
		next, planned, pending, err = fixedSubscriptionPlan(tx, cur, o, svc)
	}
	if err != nil {
		return o, err
	}
	o.State = "pending"
	if awaiting {
		err = updateAwaitingOrder(tx, o.ID, o.State)
	} else {
		err = writeCommerceOrder(tx, o, digest, p)
	}
	if err != nil {
		return o, err
	}
	row, err := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", o.ID, "{}")
	if err != nil {
		return o, err
	}
	rev, err := row.LastInsertId()
	if err != nil {
		return o, err
	}
	actor := "portal:" + o.Account
	if o.Kind == "gift" || o.Kind == "stop" || o.Kind == "sync" || o.Kind == "admin_pack" || o.Kind == "contract" {
		actor = "admin"
	} else if o.Kind == "renew" || o.Kind == "bonus_expire" {
		actor = "system"
	}
	j := spec.Job{ID: o.ID, Status: "pending", Nodes: pending, Changes: planned.Changes, Actor: actor, CreatedAt: now, Revision: rev}
	d := deployment{Job: j, Previous: cur, Next: snapshot{Revision: rev, Catalog: next, Plan: planned}}
	if o.Kind != "stop" {
		d.Deadline = now.Add(5 * time.Minute)
		if o.Kind == "contract" && d.Deadline.Unix() >= o.Expires {
			d.Deadline = time.Unix(o.Expires, 0).UTC()
		}
		if q.bonus != nil && d.Deadline.Unix() >= q.bonus.Expires {
			d.Deadline = time.Unix(q.bonus.Expires, 0).UTC()
		}
		if (o.Kind == "pack" || o.Kind == "admin_pack" || o.Kind == "checkin" || o.Kind == "sync") && d.Deadline.Unix() >= oldUntil {
			d.Deadline = time.Unix(oldUntil, 0).UTC()
		}
	}
	if err = d.advance(tx); err != nil {
		return o, err
	}
	if (p.Self != nil || o.Kind == "sync" || o.Kind == "contract" || o.Kind == "bonus_expire") && d.Job.Status == "succeeded" {
		if err = commerceFinalize(tx, o); err != nil {
			return o, err
		}
		o.State = "completed"
	}
	return o, nil
}

func settleEntitlement(tx *sql.Tx, o commerceOrder) error {
	var p commercePlan
	if e := persist.Load(tx, "commerce-plan-snapshot/"+o.ID, &p); e != nil {
		if errors.Is(e, sql.ErrNoRows) && !strings.HasPrefix(o.Service, "sg-") {
			return nil
		}
		return e
	}
	if p.ID != o.Plan {
		return errors.New("订单套餐快照不匹配")
	}
	if p.Self != nil {
		if e := selfProductSettle(tx, p, o); e != nil {
			return e
		}
	}
	if o.State == "completed" && o.Kind != "stop" {
		return persist.Save(tx, "commerce-effective/"+o.Service, p)
	}
	return nil
}
