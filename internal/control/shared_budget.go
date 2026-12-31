package control

import (
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const allocationIndexKey = "shared/v1/index"

var quotaID = regexp.MustCompile(`^[a-f0-9]{24}$`)

type allocationPolicy struct {
	Policy spec.SharedQuota
	Nodes  map[string]bool
}
type budgetMember struct {
	Session             string
	Serial              uint64
	Held, Desired, Used [2]uint64
	LastDemand          [2]int64
	Waiting             [2]bool
	Closed, Gap         bool
}
type budgetLedger struct {
	CreditCap uint64             `json:",omitempty"`
	Bonus     *spec.BonusBalance `json:",omitempty"`
	Window    int64
	Policy    spec.SharedQuota
	Members   map[string]budgetMember
	Retired   [2]uint64
}

func sharedKey(id string) string { return "shared/v1/pool/" + id }
func sharedIndex(plan spec.Plan) map[string]allocationPolicy {
	var out map[string]allocationPolicy
	for _, l := range plan.Listeners {
		for _, b := range l.Shared {
			if out == nil {
				out = map[string]allocationPolicy{}
			}
			p := out[b.ID]
			if p.Nodes == nil {
				p = allocationPolicy{Policy: b.Policy, Nodes: map[string]bool{}}
			}
			p.Nodes[l.NodeID] = true
			out[b.ID] = p
		}
	}
	return out
}
func loadBudget(db persist.DB, id string) (budgetLedger, error) {
	var p budgetLedger
	err := persist.Load(db, sharedKey(id), &p)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return p, err
}
func (p *budgetLedger) totals() (used, held [2]uint64) {
	used, held = p.Retired, p.Retired
	for _, m := range p.Members {
		for i := range held {
			used[i] += m.Used[i]
			held[i] += m.Held[i]
		}
	}
	return
}
func resetBudget(p *budgetLedger, q spec.SharedQuota, now time.Time) error {
	if p.Members != nil {
		old := p.Policy
		if old.MeterCredit() != q.MeterCredit() || old.Direction != q.Direction || old.MultiplierMilli != q.MultiplierMilli || old.Reset != q.Reset || old.ResetDay != q.ResetDay {
			return problem(409, "变更共享额度的口径或周期须预览并确认新基线")
		}
		if p.Window > q.Window(now) {
			return problem(409, "时钟早于已确认的额度周期")
		}
	}
	if e := rollSharedCredits(p, q, now); e != nil {
		return e
	}
	_, held := p.totals()
	for i, cap := range q.Budget() {
		if held[i] > cap {
			return problem(409, "共享额度低于已用及尚未收回的份额，请先停用相关规则并等待回收")
		}
	}
	p.Policy = q
	return nil
}
func checkSharedPlan(db persist.DB, plan spec.Plan) error {
	for id, r := range sharedIndex(plan) {
		p, err := loadBudget(db, id)
		if err != nil {
			return err
		}
		if err = resetBudget(&p, r.Policy, time.Now()); err != nil {
			return err
		}
	}
	return nil
}
func syncBudgets(tx *sql.Tx, plan spec.Plan) error {
	index := sharedIndex(plan)
	var previous map[string]allocationPolicy
	if err := tgLoad(tx, allocationIndexKey, &previous); err != nil {
		return err
	}
	if reflect.DeepEqual(previous, index) {
		return nil
	}
	for id, r := range index {
		if reflect.DeepEqual(previous[id], r) {
			continue
		}
		p, err := loadBudget(tx, id)
		if err != nil {
			return err
		}
		if err = resetBudget(&p, r.Policy, time.Now()); err != nil {
			return err
		}
		if err = persist.Save(tx, sharedKey(id), p); err != nil {
			return err
		}
		for node := range r.Nodes {
			persist.Notify(tx, "task", node)
		}
	}
	return persist.Save(tx, allocationIndexKey, index)
}
func (m budgetMember) lease(id string, window int64) spec.SharedLease {
	return spec.SharedLease{ID: id, Window: window, Session: m.Session, Serial: m.Serial, Cap: m.Desired, Release: m.Closed}
}

// Authorize absolute, monotonically numbered ceilings. When withdrawing
// credit, the old ceiling stays encumbered until that Node proves it has
// durably installed the smaller ceiling (including already in-flight bytes).
func (p *budgetLedger) exchange(node string, eligible map[string]bool, sample spec.SharedSample, now time.Time, frozen bool) (spec.SharedLease, bool) {
	var none spec.SharedLease
	if sample.Window != p.Window || sample.Release || (!eligible[node] && !sample.Closed) {
		return none, false
	}
	prev, known := p.Members[node]
	if len(sample.Session) < 20 || len(sample.Session) > 128 {
		return none, false
	}
	if known && prev.Session != sample.Session {
		if !prev.Closed || sample.Serial != 0 || sample.Cap != [2]uint64{} || sample.Closed {
			return none, false
		}
		for i := range p.Retired {
			p.Retired[i] += prev.Used[i]
		}
		delete(p.Members, node)
		prev = budgetMember{}
		known = false
	}
	if !known {
		if sample.Closed && sample.Cap == ([2]uint64{}) && sample.Used == sample.Cap {
			l := sample.SharedLease
			l.Release = true
			return l, false
		}
		if !eligible[node] || sample.Serial != 0 || sample.Cap != [2]uint64{} || sample.Used != [2]uint64{} {
			return none, false
		}
		prev.Session = sample.Session
	}
	if sample.Serial > prev.Serial {
		return none, false
	}
	if sample.Serial < prev.Serial {
		return prev.lease(sample.ID, p.Window), false
	}
	if sample.Closed && sample.Used != sample.Cap {
		return none, false
	}
	if prev.Closed && sample.Closed {
		return prev.lease(sample.ID, p.Window), false
	}
	m := prev
	for i := range m.Used {
		if sample.Cap[i] > m.Held[i] || sample.Used[i] > sample.Cap[i] || sample.Used[i] < m.Used[i] {
			return none, false
		}
		if !sample.Closed && sample.Cap[i] < m.Desired[i] {
			return none, false
		}
		m.Held[i] = sample.Cap[i]
		m.Desired[i] = sample.Cap[i]
		m.Used[i] = sample.Used[i]
	}
	m.Gap = m.Gap || sample.Gap
	m.Closed = sample.Closed
	if m.Closed {
		m.Serial++
		m.Waiting = [2]bool{}
		p.Members[node] = m
		return m.lease(sample.ID, p.Window), true
	}
	p.Members[node] = m
	_, held := p.totals()
	for i, cap := range p.effectiveBudget() {
		if cap == 0 || frozen || p.Policy.Expired(now) || cap < held[i] {
			continue
		}
		n := uint64(max(1, len(eligible)))
		share := cap / n
		if cap%n != 0 {
			share++
		}
		if sample.Demand[i] || !known || prev.Closed || m.Used[i] > prev.Used[i] {
			m.LastDemand[i] = now.Unix()
		}
		left := m.Held[i] - m.Used[i]
		demand := sample.Demand[i] && left <= max(uint64(65536), share/4)
		m.Waiting[i] = demand || (!known && left == 0)
		other := false
		for name, member := range p.Members {
			if name != node && eligible[name] && member.Waiting[i] && member.LastDemand[i] >= now.Unix()-30 {
				other = true
				break
			}
		}
		free := cap - held[i]
		if other && now.Unix()-m.LastDemand[i] >= 15 && left != 0 {
			// Do not lower Held here. A duplicate or lost response is harmless.
			m.Desired[i] = m.Used[i]
		} else if free > 0 && (!known || prev.Closed || demand || m.Waiting[i] || sample.Demand[i] && left == 0) {
			grant := p.boundCredit(min(free, share), held[i], m, sample, i)
			m.Desired[i] += grant
			m.Held[i] += grant
			if grant > 0 {
				m.Waiting[i] = false
			}
		}
	}
	if m.Desired != prev.Desired || prev.Closed || m.Serial == 0 {
		m.Serial++
	}
	p.Members[node] = m
	return m.lease(sample.ID, p.Window), !known || m != prev
}

func (s *Server) sharedExchange(tx *sql.Tx, r spec.Report, reply *spec.Reply, diverged bool, now time.Time, d deployment) error {
	if diverged || !slices.Contains(r.Status.Drivers, spec.SharedFeature) || len(r.SharedUsage) == 0 {
		return nil
	}
	if len(r.SharedUsage) > spec.MaxServices*spec.MaxSharedBindings {
		return problem(400, "共享额度回执过多")
	}
	var index map[string]allocationPolicy
	if err := tgLoad(tx, allocationIndexKey, &index); err != nil {
		return err
	}
	seen := make(map[string]bool, len(r.SharedUsage))
	for _, v := range r.SharedUsage {
		if !quotaID.MatchString(v.ID) || seen[v.ID] {
			return problem(400, "共享额度回执无效")
		}
		seen[v.ID] = true
		a := index[v.ID]
		node := r.Status.ID
		if a.Policy.MeterCredit() && !slices.Contains(r.Status.Drivers, spec.ContinuityFeature) {
			continue
		}
		if !a.Nodes[node] && !v.Closed {
			continue
		}
		p, err := loadBudget(tx, v.ID)
		if err != nil {
			return err
		}
		if p.Members == nil {
			if v.Closed && v.Used == [2]uint64{} && v.Cap == v.Used {
				l := v.SharedLease
				l.Release = true
				reply.SharedLeases = append(reply.SharedLeases, l)
			}
			continue
		}
		if v.Closed && v.Window < p.Window {
			l := v.SharedLease
			l.Release = true
			reply.SharedLeases = append(reply.SharedLeases, l)
			continue
		}
		if a.Nodes[node] {
			if err = resetBudget(&p, a.Policy, now); err != nil {
				return err
			}
		}
		lease, dirty := p.exchange(node, a.Nodes, v, now, d.Job.ID != "" && d.Job.Status == "pending")
		if dirty {
			if err = persist.Save(tx, sharedKey(v.ID), p); err != nil {
				return err
			}
			if lease.Release {
				for id := range a.Nodes {
					persist.Notify(tx, "task", id)
				}
			}
		}
		if lease.Session != "" && (lease.Release || lease.Serial != v.Serial) {
			reply.SharedLeases = append(reply.SharedLeases, lease)
		}
	}
	return nil
}

type budgetView struct {
	Service   string       `json:"service"`
	Scope     string       `json:"scope"`
	Window    int64        `json:"window"`
	Quota     uint64       `json:"quota"`
	Consumed  uint64       `json:"consumed"`
	Held      uint64       `json:"held"`
	Remaining uint64       `json:"remaining"`
	Entries   []budgetPort `json:"entries"`
	Gap       bool         `json:"gap,omitempty"`
}
type budgetPort struct {
	Node       string    `json:"node"`
	Used       [2]uint64 `json:"used"`
	Held       [2]uint64 `json:"held"`
	Reclaiming bool      `json:"reclaiming,omitempty"`
	Retired    bool      `json:"retired,omitempty"`
}

func budgetViewOf(p budgetLedger, service, scope string) budgetView {
	v := budgetView{Service: service, Scope: scope, Window: p.Window, Quota: p.Policy.QuotaBytes}
	weight := uint64(p.Policy.MultiplierMilli)
	if weight == 0 {
		weight = 1000
	}
	used, held := p.totals()
	if p.Policy.MeterCredit() {
		v.Quota = p.CreditCap
	}
	if p.Bonus != nil {
		v.Quota = p.Bonus.Ceiling() * weight / 1000
	}
	v.Consumed = max(used[0], used[1]) * weight / 1000
	v.Held = max(held[0], held[1]) * weight / 1000
	v.Remaining = v.Quota - min(v.Quota, v.Consumed)
	for _, node := range slices.Sorted(maps.Keys(p.Members)) {
		m := p.Members[node]
		v.Gap = v.Gap || m.Gap
		v.Entries = append(v.Entries, budgetPort{node, m.Used, m.Held, m.Held != m.Desired, m.Closed})
	}
	return v
}
func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /shared-quotas", func(r *http.Request) (any, error) {
			sid := r.URL.Query().Get("service")
			if sid == "" {
				return nil, problem(422, "请选择线路")
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			cur, err := current(s.db)
			if err != nil {
				return nil, err
			}
			rows := []budgetView{}
			for _, l := range cur.Plan.Listeners {
				if l.ServiceID != sid || l.Role != "entry" {
					continue
				}
				for i, b := range l.Shared {
					if b.Policy.MeterCredit() {
						continue
					}
					p, err := loadBudget(s.db, b.ID)
					if err != nil {
						return nil, err
					}
					scope := "rule"
					for _, v := range cur.Catalog.Services {
						if v.ID == sid && v.GrantQuota != nil && (v.SharedQuota == nil || i > 0) {
							scope = "grant"
							break
						}
					}
					rows = append(rows, budgetViewOf(p, sid, scope))
				}
				break
			}
			return rows, nil
		})
	}})
}
