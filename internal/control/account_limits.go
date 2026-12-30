package control

import (
	"database/sql"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const accountLimitKey = "account-limits/v1"

type accountLimitRule struct {
	accountAccess
	MaxIPs          int                `json:"max_ips,omitempty"`
	MaxConnections  int                `json:"max_connections,omitempty"`
	Account         string             `json:"account"`
	Version         uint64             `json:"version"`
	Enabled         bool               `json:"enabled"`
	QuotaBytes      uint64             `json:"quota_bytes"`
	MultiplierMilli int                `json:"multiplier_milli"`
	Direction       string             `json:"direction"`
	Cycle           string             `json:"cycle"`
	ResetDay        int                `json:"reset_day"`
	Dynamic         *spec.DynamicLimit `json:"dynamic,omitempty"`
}

func (r accountLimitRule) admission() bool { return r.MaxIPs != 0 || r.MaxConnections != 0 }
func (r accountLimitRule) supported(st spec.NodeStatus) bool {
	return (r.AccountThresholds == (spec.AccountThresholds{}) || slices.Contains(st.Drivers, spec.AccountPolicyFeature)) && slices.Contains(st.Drivers, spec.AccountLimitFeature) && (!r.admission() || slices.Contains(st.Drivers, spec.AccountSessionFeature))
}
func (r accountLimitRule) validate() error {
	if e := r.checkAccess(); e != nil {
		return e
	}
	if r.Account == "" || r.Enabled && !r.onNode() && !r.restricted() && !r.AllowReset && r.DisplayCycle == "" {
		return errors.New("请至少设置一项账户权限、计量或速率限制")
	}
	if r.Cycle != "daily" && r.Cycle != "weekly" && r.Cycle != "monthly" || r.ResetDay < 1 || r.ResetDay > 31 {
		return errors.New("周期须为每天、每周或每月，重置日为 1–31 日")
	}
	if r.Direction == "" || r.MultiplierMilli <= 0 {
		return errors.New("请选择计量方向和正倍率")
	}
	limits := spec.ServiceLimits{MaxIPs: r.MaxIPs, MaxConnections: r.MaxConnections, QuotaBytes: max(r.QuotaBytes, 1), Direction: r.Direction, MultiplierMilli: r.MultiplierMilli}
	if err := limits.Validate(); err != nil {
		return err
	}
	if d := r.Dynamic; d != nil {
		if d.Interface != "" || d.Direction != "" || d.BurstMS != 0 || d.StepMbps != 0 {
			return errors.New("账户动态限速仅使用入口实际双向流量")
		}
		return (&spec.NodeLimits{Dynamic: d}).Validate()
	}
	return nil
}

func accountLimitRules(db persist.DB) (map[string]accountLimitRule, error) {
	rules := map[string]accountLimitRule{}
	err := persist.Load(db, accountLimitKey, &rules)
	if errors.Is(err, sql.ErrNoRows) {
		return rules, nil
	}
	if err != nil {
		return nil, err
	}
	if rules == nil {
		return nil, errors.New("账户额度配置损坏")
	}
	for id, r := range rules {
		if id != r.Account || r.validate() != nil {
			return nil, errors.New("账户额度规则无效")
		}
	}
	return rules, nil
}

// Revalidate eligibility on provisioning, before making an order or debit.
// Never disclose a private Node ID to the customer in a preflight error.
func checkAccountEntries(tx *sql.Tx, account, service string, plan spec.Plan) error {
	rules, err := accountLimitRules(tx)
	if err != nil {
		return err
	}
	rule := rules[account]
	if rule.expired(time.Now()) {
		return problem(403, "账户已到期，无法启用线路")
	}
	for _, l := range plan.Listeners {
		if l.ServiceID != service || l.Role != "entry" {
			continue
		}
		dynamic := l.UsesProductRate()
		if !dynamic && !rule.onNode() {
			continue
		}
		st, e := status(tx, l.NodeID)
		if e != nil {
			return e
		}
		if rule.onNode() && !rule.canEnforce(l) || dynamic && l.Limits.TriggerMbps > 0 && !l.Meter || rule.onNode() && !rule.supported(st) || dynamic && !slices.Contains(st.Drivers, spec.AccountPolicyFeature) {
			return problem(409, "该线路无法执行账户额度，请联系管理员核对入口计量、驱动和节点版本")
		}
	}
	return nil
}

func (r accountLimitRule) needsMeter() bool {
	return r.QuotaBytes > 0 || r.Dynamic != nil || r.admission()
}
func (r accountLimitRule) canEnforce(l spec.Listener) bool {
	controlled := strings.HasPrefix(l.ServiceID, "ss-") || strings.HasPrefix(l.ServiceID, "cs-")
	return (l.Meter || controlled && !r.needsMeter()) && l.Driver != "nftables" && l.Driver != "iptables"
}

// The projected owner is immutable for a given entry ID. Preserve retired
// entries through the longest supported cycle so removing a self-service
// route cannot erase usage or redirect delayed batches to its replacement.
type accountEntry struct {
	Node, Service, Retired string
}

type accountPoolState struct {
	Version      uint64
	Limited      bool
	RecoverAfter int64
	PausedSince  string
	Entries      map[string]accountEntry
}

type accountPool struct {
	rule         accountLimitRule
	key          string
	state        accountPoolState
	nodes        map[string]*accountFeedback
	unsupported  map[string]bool
	start, reset string
	rx, tx       uint64
	gap          bool
	reported     map[string]bool
	mbps         float64
	windowAt     time.Time
}

// Server.mu serializes the projection with version commits and policy edits.
// Usage and the batch receipt are already transactional. This cache is
// disposable, and discarded if any step of the heartbeat fails.
type accountLimitRuntime struct {
	revision, pending int64
	day               string
	pools             map[string]*accountPool
	byNode            map[string][]*accountPool
	byEntry           map[string]*accountPool
}

func (p *accountPool) save(tx *sql.Tx) error {
	return persist.Save(tx, accountLimitKey+"/"+p.rule.Account, p.state)
}

func (p *accountPool) add(u spec.Usage) {
	if u.Day < p.start || u.Role != "entry" {
		return
	}
	e := p.state.Entries[u.ListenerID]
	if e.Service != u.ServiceID || e.Node != u.NodeID || e.Retired != "" && u.Day > e.Retired {
		return
	}
	p.reported[u.ListenerID] = true
	p.gap = p.gap || u.Incomplete || math.MaxUint64-p.rx < u.RX || math.MaxUint64-p.tx < u.TX
	p.rx += min(math.MaxUint64-p.rx, u.RX)
	p.tx += min(math.MaxUint64-p.tx, u.TX)
}

// Apply the multiplier once after combining entries, preserving fractional
// bytes between samples and avoiding overflow at the largest quota.
func (p *accountPool) used() uint64 {
	raw := p.rx + min(math.MaxUint64-p.rx, p.tx)
	switch p.rule.Direction {
	case "upload":
		raw = p.rx
	case "download":
		raw = p.tx
	case "max":
		raw = max(p.rx, p.tx)
	}
	m := uint64(p.rule.MultiplierMilli)
	frac := raw % 1000 * m / 1000
	if raw/1000 > (math.MaxUint64-frac)/m {
		return math.MaxUint64
	}
	return raw/1000*m + frac
}

func (p *accountPool) evaluate(tx *sql.Tx) error {
	since := p.state.PausedSince
	if since == p.start {
		return nil
	}
	p.state.PausedSince = ""
	if p.rule.QuotaBytes > 0 && p.used() >= p.rule.QuotaBytes {
		p.state.PausedSince = p.start
	}
	if since == p.state.PausedSince {
		return nil
	}
	action := "account_quota_resume"
	if p.state.PausedSince != "" {
		action = "account_quota_pause"
	}
	if err := p.save(tx); err != nil {
		return err
	}
	for id := range p.nodes {
		persist.Notify(tx, "task", id)
	}
	return audit(tx, "system", action, p.rule.Account+" "+p.start)
}

const accountSubscriptions = "SELECT account,service FROM commerce_subscriptions UNION SELECT account,service FROM commerce_orders WHERE state='pending'"

// Both ownership and the exact listener tuple must agree. A free-form owner
// string or a service ID alone is not authority to charge a customer.
func (a *accountLimitRuntime) bind(tx *sql.Tx, snapshots ...snapshot) error {
	rows, err := tx.Query(accountSubscriptions)
	if err != nil {
		return err
	}
	subs := map[string]string{}
	for rows.Next() {
		var id, sid string
		if err := rows.Scan(&id, &sid); err != nil {
			rows.Close()
			return err
		}
		subs[sid] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	grants, err := meteredLoad(tx)
	if err != nil {
		return err
	}
	metered := map[string]*meteredGrant{}
	for _, g := range grants {
		if g.State != "failed" && g.End == "" {
			metered[g.ID] = g
		}
	}
	self := map[string]selfRecord{}
	active := map[string]bool{}
	dirty := map[*accountPool]bool{}
	for _, cur := range snapshots {
		owners := map[string]*accountPool{}
		paid := map[string]*meteredGrant{}
		for _, s := range cur.Catalog.Services {
			if s.Disabled {
				continue
			}
			switch {
			case strings.HasPrefix(s.Owner, "portal-"):
				if id := subs[s.ID]; id != "" && s.Owner == "portal-"+id {
					owners[s.ID] = a.pools[id]
				}
			case strings.HasPrefix(s.Owner, "selfservice-"):
				id := strings.TrimPrefix(s.Owner, "selfservice-")
				if a.pools[id] == nil {
					continue
				}
				if _, ok := self[id]; !ok {
					rec, e := selfLoad(tx, id)
					if e != nil {
						return e
					}
					self[id] = rec
				}
				if self[id].owns(id, s) {
					owners[s.ID] = a.pools[id]
				}
			case strings.HasPrefix(s.Owner, "metered-"):
				if g := metered[strings.TrimPrefix(s.Owner, "metered-")]; g != nil && g.Service == s.ID {
					owners[s.ID], paid[s.ID] = a.pools[g.Account], g
				}
			}
		}
		for _, l := range cur.Plan.Listeners {
			p := owners[l.ServiceID]
			if p == nil || l.Role != "entry" || active[l.ID] {
				continue
			}
			if g := paid[l.ServiceID]; g != nil && g.Entries[l.NodeID] != l.ID {
				continue
			}
			if !p.rule.canEnforce(l) {
				p.unsupported[l.NodeID] = true
				continue
			}
			if !l.Meter {
				p.reported[l.ID] = true
			}
			active[l.ID] = true
			entry := accountEntry{Node: l.NodeID, Service: l.ServiceID}
			if p.state.Entries[l.ID] != entry {
				p.state.Entries[l.ID] = entry
				dirty[p] = true
			}
			if p.nodes[l.NodeID] == nil {
				p.nodes[l.NodeID] = &accountFeedback{}
				a.byNode[l.NodeID] = append(a.byNode[l.NodeID], p)
			}
			node := p.nodes[l.NodeID]
			node.entries = append(node.entries, l.ID)
		}
	}

	today, _ := time.Parse(time.DateOnly, a.day)
	oldest := today.AddDate(0, 0, -31).Format(time.DateOnly)
	for _, p := range a.pools {
		for _, n := range p.nodes {
			slices.Sort(n.entries)
			// A changed entry set needs a distinct receipt, even if its count
			// and currently requested rate are unchanged.
			n.pool = identity.Hash(p.key + "/" + strings.Join(n.entries, "/"))
		}
		for id, e := range p.state.Entries {
			if !active[id] && e.Retired == "" {
				e.Retired = a.day
				p.state.Entries[id] = e
				dirty[p] = true
			}
			if e.Retired != "" && e.Retired < oldest {
				delete(p.state.Entries, id)
				dirty[p] = true
				continue
			}
			if a.byEntry[id] != nil {
				return errors.New("账户计量入口归属冲突")
			}
			a.byEntry[id] = p
		}
		if dirty[p] {
			if err := p.save(tx); err != nil {
				return err
			}
		}
	}
	for _, ps := range a.byNode {
		slices.SortFunc(ps, func(a, b *accountPool) int { return strings.Compare(a.key, b.key) })
	}
	return nil
}

func (a *accountLimitRuntime) add(u spec.Usage) {
	if p := a.byEntry[u.ListenerID]; p != nil && u.Day <= a.day {
		p.add(u)
	}
}

func (a *accountLimitRuntime) loadUsage(tx *sql.Tx) error {
	if len(a.byEntry) == 0 {
		return nil
	}
	first := a.day
	for _, p := range a.pools {
		first = min(first, p.start)
	}
	rows, err := tx.Query(meteredUsage, first, a.day)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		u := spec.Usage{Role: "entry"}
		if err := rows.Scan(&u.Day, &u.NodeID, &u.ServiceID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); err != nil {
			return err
		}
		a.add(u)
	}
	return rows.Err()
}

// Rebuild only at opt-in, revision, rollout or UTC-day boundaries. A fresh
// batch is already included in a rebuild and is otherwise applied once.
func (s *Server) accountRuntime(tx *sql.Tx, now time.Time, d deployment, batch *spec.Batch, refresh bool) (*accountLimitRuntime, error) {
	day := now.UTC().Format(time.DateOnly)
	var pending int64
	if d.Job.Status == "pending" || d.Job.Status == "rolling_back" {
		pending = d.Job.Revision
	}
	if a := s.accountLimits; a != nil && !refresh {
		if len(a.pools) == 0 {
			return a, nil
		}
		if s.heartbeat != nil && a.day == day && a.revision == s.heartbeat.revision && a.pending == pending && d.Job.Status != "succeeded" {
			if batch != nil {
				affected := map[*accountPool]bool{}
				for _, u := range batch.Usage {
					if p := a.byEntry[u.ListenerID]; p != nil {
						a.add(u)
						affected[p] = true
					}
				}
				for p := range affected {
					if err := p.evaluate(tx); err != nil {
						return nil, err
					}
				}
			}
			return a, nil
		}
	}
	rules, err := accountLimitRules(tx)
	if err != nil {
		return nil, err
	}
	a := &accountLimitRuntime{day: day, pending: pending, pools: map[string]*accountPool{}, byEntry: map[string]*accountPool{}, byNode: map[string][]*accountPool{}}
	for id, r := range rules {
		if !r.onNode() {
			continue
		}
		p := &accountPool{rule: r, key: identity.Hash(accountLimitKey + "/" + id), nodes: map[string]*accountFeedback{}, unsupported: map[string]bool{}, reported: map[string]bool{}}
		p.start, p.reset = (dispatchRule{Cycle: r.Cycle, ResetDay: r.ResetDay}).window(now)
		if err := persist.Load(tx, accountLimitKey+"/"+id, &p.state); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if p.state.Version != r.Version {
			p.state = accountPoolState{Version: r.Version, Entries: p.state.Entries}
		}
		if p.state.Entries == nil {
			p.state.Entries = map[string]accountEntry{}
		}
		a.pools[id] = p
	}
	if len(a.pools) > 0 {
		cur, e := current(tx)
		if e != nil {
			return nil, e
		}
		a.revision = cur.Revision
		snapshots := []snapshot{cur}
		if pending != 0 {
			snapshots = append(snapshots, d.Next)
		}
		if e = a.bind(tx, snapshots...); e != nil {
			return nil, e
		}
		if e = a.loadUsage(tx); e != nil {
			return nil, e
		}
		for id, p := range a.pools {
			if e = p.evaluate(tx); e != nil {
				return nil, e
			}
			if prev := s.accountLimits; prev != nil {
				if old := prev.pools[id]; old != nil && old.rule.Version == p.rule.Version && maps.EqualFunc(old.nodes, p.nodes, func(n, m *accountFeedback) bool { return slices.Equal(n.entries, m.entries) }) {
					p.nodes, p.mbps, p.windowAt = old.nodes, old.mbps, old.windowAt
				}
			}
		}
	}
	s.accountLimits = a
	return a, nil
}
