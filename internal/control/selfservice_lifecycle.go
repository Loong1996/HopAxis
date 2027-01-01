package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Bind a policy change to exactly the same durable job as its listeners.
// A rejected assignment or a restart cannot turn an old target into one
// authorized under a different grant.
type selfGrantTransition struct {
	Fronts        []string
	FrontAt       int64
	Source, Epoch string
	Grant         selfGrant
	Binding       string
}

func (s *Server) selfGrantWrite(r *http.Request, cmd selfCommand) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, rec, e := cmd.check(tx, r, true)
		if e != nil {
			return e
		}
		policy := rec.Grant
		next := cur.Catalog
		next.Services = slices.Clone(next.Services)
		ids := []string{}
		count := 0
		active := map[string]bool{}
		for _, v := range next.Services {
			if rec.owns(cmd.Account, v) && selfSourceID(v) == manualSelfSource {
				count++
				if !v.Disabled {
					active[v.ID] = true
				}
				ids = append(ids, v.ID)
			}
		}
		binding := rec.Binding
		switch cmd.Action {
		case "grant":
			if cmd.Grant == nil {
				return problem(400, "缺少授权范围")
			}
			policy = *cmd.Grant
			if policy.IX != nil {
				return problem(422, "纯 IX 请通过订阅套餐授权")
			}
			if policy.Limits != nil && policy.Limits.ProductRate != (spec.ProductRate{}) {
				return problem(422, "商品动态策略须在套餐或按量资源中设置")
			}
			if e := policy.validate(cur.Catalog); e != nil {
				return e
			}
			if e := checkSelfNodes(tx, cur.Catalog, policy); e != nil {
				return e
			}
			if policy.Limit != 0 && count > policy.Limit {
				return problem(409, "现有规则超出新限额，请先回收")
			}
			for _, route := range cur.Plan.Routes {
				if active[route.ServiceID] && !selfPortAllowed(policy, route) {
					return problem(409, "现有规则的对外端口不在新授权内，请先停用")
				}
			}
			for _, v := range cur.Catalog.Services {
				if active[v.ID] && !selfRuleAllowed(cur.Catalog, policy, v) {
					return problem(409, "请先停用超出授权范围的规则")
				}
			}
			policy.Enabled = true
			binding = selfBinding(cur.Catalog, policy)
			if count > 0 && (policy.extended() || rec.Grant.extended()) {
				src := selfSource{ID: manualSelfSource, Kind: manualSelfSource, Epoch: rec.ManualEpoch, Grant: policy, Binding: binding}
				next, e = selfRebind(tx, cur.Catalog, rec, cmd.Account, src)
				if e != nil {
					return e
				}
			}
		case "disable", "revoke":
			if rec.Pending != nil {
				return problem(409, "授权变更处理中，请等待回执")
			}
			policy.Enabled = false
			for i, v := range next.Services {
				if !rec.owns(cmd.Account, v) || selfSourceID(v) != manualSelfSource {
					continue
				}
				if cmd.Action == "revoke" {
					selfPause(&next.Services[i], "revoked", true)
				}
				if v.Self != nil && v.Self.Proxy != "" {
					rule := selfCloneRule(next.Services[i])
					rule.Proxy = ""
					next.Services[i].Self = rule
				}
			}
		default:
			return problem(400, "未知授权操作")
		}
		if cmd.Preview {
			result = map[string]any{"count": count, "active": len(active), "rules": ids, "status": "preview"}
			return nil
		}
		// Revoking and subsequently reissuing an identical grant must not
		// revive previously queued approvals.
		rec.ManualReview = rec.Version + 1
		if e := updateSelfDeadline(tx, cmd.Account, rec, policy); e != nil {
			return e
		}
		if !reflect.DeepEqual(cur.Catalog.Services, next.Services) {
			rec.Pending = &selfGrantTransition{Grant: policy, Binding: binding}
			result, e = selfDeploy(tx, "selfservice:admin:"+cmd.Account, cmd, cur, rec, next, "", true)
			return e
		}
		previous := rec.Grant
		rec.Grant, rec.Binding = policy, binding
		rec.Version++
		if e = persist.Save(tx, "selfservice/"+cmd.Account, rec); e != nil {
			return e
		}
		result = map[string]any{"status": "succeeded", "count": count}
		return audit(tx, "admin", "selfservice_"+cmd.Action, cmd.Account+" source=manual before="+memberHash(previous)+" after="+memberHash(policy))
	})
	return result, err
}

func (s *Server) selfGrantChange(r *http.Request, cmd selfCommand) error {
	_, err := s.selfGrantWrite(r, cmd)
	return err
}

const selfDeadlineKey = "self-deadlines/v1"

func loadSelfDeadlines(db persist.DB) (map[string]int64, error) {
	out := map[string]int64{}
	if e := persist.Load(db, selfDeadlineKey, &out); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	if out == nil {
		out = map[string]int64{}
	}
	return out, nil
}
func updateSelfDeadline(tx *sql.Tx, account string, rec selfRecord, next selfGrant) error {
	return scheduleSelfDeadlines(tx, account, rec, next, nil, true)
}

func selfIndependentExpiry(v spec.Service) string {
	if m := selfManagedLimits(v); m != nil && m.Limits != nil {
		return m.Limits.ExpiresAt
	}
	return ""
}

func selfIndependentExpired(v spec.Service) bool {
	return (selfGrant{ExpiresAt: selfIndependentExpiry(v)}).expired()
}

// A pending deployment can still roll back. Never replace an earlier wakeup
// on a write before the Nodes acknowledge it. After that wakeup, scan only
// the committed rules and remove deadlines which have already been handled.
func scheduleSelfDeadlines(tx *sql.Tx, account string, rec selfRecord, next selfGrant, services []spec.Service, retain bool) error {
	due, e := loadSelfDeadlines(tx)
	if e != nil {
		return e
	}
	old := due[account]
	if !retain {
		delete(due, account)
	}
	now := time.Now()
	add := func(raw string) {
		if raw == "" {
			return
		}
		t, e := time.Parse(time.RFC3339, raw)
		if e != nil || !retain && t.Unix() < now.Unix() {
			return
		}
		at := t.Unix()
		if due[account] == 0 || at < due[account] {
			due[account] = at
		}
	}
	add(next.ExpiresAt)
	for _, src := range rec.Sources {
		if !src.Suspended {
			add(src.Grant.ExpiresAt)
		}
	}
	for _, v := range services {
		if rec.owns(account, v) {
			add(selfIndependentExpiry(v))
		}
	}
	if old == due[account] {
		return nil
	}
	return persist.Save(tx, selfDeadlineKey, due)
}

// User-space entries also enforce ServiceLimits.ExpiresAt locally while the
// controller is unreachable. The reconciliation here retires the listener,
// with ordinary Node receipts and compensation, rather than faking an ACK.
func (s *Server) selfExpireAccount(account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		d, e := active(tx)
		if e != nil || d.Job.ID != "" {
			return e
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		rec, e := selfLoad(tx, account)
		if e != nil {
			return e
		}
		c := cur.Catalog
		c.Services = slices.Clone(c.Services)
		changed := false
		for i, v := range c.Services {
			if !rec.owns(account, v) {
				continue
			}
			src := rec.source(selfSourceID(v))
			if (src.Grant.expired() || selfIndependentExpired(v)) && (v.Self == nil || !slices.Contains(v.Self.Stops, "expired")) {
				selfPause(&c.Services[i], "expired", true)
				changed = true
			}
		}
		if !changed {
			return scheduleSelfDeadlines(tx, account, rec, rec.Grant, c.Services, false)
		}
		_, e = selfDeploy(tx, "selfservice:admin:"+account, selfCommand{Account: account, Action: "expire"}, cur, rec, c, "", true)
		return e
	})
}
func (s *Server) selfExpireDue(now time.Time) error {
	due, e := loadSelfDeadlines(s.db)
	if e != nil {
		return e
	}
	var first error
	for account, at := range due {
		if at <= now.Unix() {
			if e = s.selfExpireAccount(account); e != nil && first == nil {
				first = e
			}
		}
	}
	return first
}
func selfRun(ctx context.Context, s *Server) {
	var nextFull time.Time
	ticker := time.NewTicker(9 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case at := <-ticker.C:
			// Offline nodes leave the intent recorded. Retry on the next tick.
			_ = s.selfExpireDue(at)
			if err := s.selfMeterScan(at, !at.Before(nextFull)); err == nil && !at.Before(nextFull) {
				nextFull = at.Add(time.Hour)
			}
		}
	}
}
