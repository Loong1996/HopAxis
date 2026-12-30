package control

import (
	"database/sql"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const dispatchKey = "dispatch-quota/v1"
const dispatchUsage = "SELECT day,node,listener,rx,tx,incomplete FROM usage WHERE role='host' AND service='' AND day BETWEEN ? AND ?"

type dispatchRule struct {
	IncludeEntries bool   `json:"include_entries,omitempty"`
	Interface      string `json:"interface,omitempty"`
	Node           string `json:"node"`
	Version        uint64 `json:"version"`
	Enabled        bool   `json:"enabled"`
	QuotaBytes     uint64 `json:"quota_bytes"`
	Threshold      int    `json:"threshold"`
	Direction      string `json:"direction"`
	Cycle          string `json:"cycle"`
	ResetDay       int    `json:"reset_day"`
}

type dispatchPolicy struct {
	Adjustments []dispatchAdjustment
	Rule        dispatchRule
	// Remember a confirmed exclusion through late gap reports and restarts.
	ExcludedSince string
}

type dispatchReport struct {
	Raw        uint64              `json:"raw"`
	Adjustment *dispatchAdjustment `json:"adjustment,omitempty"`
	dispatchRule
	Name     string `json:"name"`
	Start    string `json:"start"`
	Reset    string `json:"reset"`
	RX       uint64 `json:"rx"`
	TX       uint64 `json:"tx"`
	Used     uint64 `json:"used"`
	Limit    uint64 `json:"limit"`
	Reported bool   `json:"reported"`
	Gap      bool   `json:"gap"`
	Excluded bool   `json:"excluded"`
}

func init() { register(module{Routes: (*Server).dispatchQuotaRoutes}) }

func loadDispatch(db persist.DB) (map[string]dispatchPolicy, error) {
	rules := map[string]dispatchPolicy{}
	err := persist.Load(db, dispatchKey, &rules)
	if errors.Is(err, sql.ErrNoRows) {
		return rules, nil
	}
	if err != nil {
		return nil, err
	}
	if rules == nil {
		return nil, errors.New("节点调度额度配置损坏")
	}
	for id, p := range rules {
		if id != p.Rule.Node || !p.Rule.valid() {
			return nil, errors.New("节点调度额度规则无效")
		}
	}
	return rules, nil
}

// Called by commitVersion so a recycled node ID cannot inherit an opt-in.
func pruneDispatchQuotas(tx *sql.Tx, next spec.Catalog) error {
	rules, err := loadDispatch(tx)
	if err != nil {
		return err
	}
	before := len(rules)
	for id := range rules {
		if _, ok := getNode(next, id); !ok {
			delete(rules, id)
		}
	}
	if before != len(rules) {
		return persist.Save(tx, dispatchKey, rules)
	}
	return nil
}

func (r dispatchRule) valid() bool {
	return r.Node != "" && r.QuotaBytes > 0 && r.QuotaBytes <= 1<<53-1 && r.Threshold >= 1 && r.Threshold <= 100 &&
		(r.Direction == "both" || r.Direction == "tx" || r.Direction == "rx" || r.Direction == "max") &&
		(r.Cycle == "monthly" || r.Cycle == "daily" || r.Cycle == "weekly") && r.ResetDay >= 1 && r.ResetDay <= 31
}

// Compute both boundaries from the original requested day. Adding a month
// to a clamped February date would shift a March 31 reset to March 28.
func (r dispatchRule) window(now time.Time) (string, string) {
	day := now.UTC().Truncate(24 * time.Hour)
	start, end := day, day.AddDate(0, 0, 1)
	switch r.Cycle {
	case "weekly":
		start = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
		end = start.AddDate(0, 0, 7)
	case "monthly":
		boundary := func(offset int) time.Time {
			last := time.Date(day.Year(), day.Month()+time.Month(offset)+1, 0, 0, 0, 0, 0, time.UTC)
			return last.AddDate(0, 0, min(0, r.ResetDay-last.Day()))
		}
		start = boundary(0)
		if day.Before(start) {
			start, end = boundary(-1), start
		} else {
			end = boundary(1)
		}
	}
	return start.Format(time.DateOnly), end.Format(time.DateOnly)
}

func (d *dispatchReport) add(rx, tx uint64, gap bool) {
	d.Reported = true
	if gap || math.MaxUint64-d.RX < rx || math.MaxUint64-d.TX < tx {
		d.Gap = true
		return
	}
	d.RX += rx
	d.TX += tx
}

func (d *dispatchReport) calculate() {
	// Round up to a whole byte. The browser-safe quota bound also keeps the product in range.
	d.Limit = (d.QuotaBytes*uint64(d.Threshold) + 99) / 100
	switch d.Direction {
	case "rx":
		d.Used = d.RX
	case "tx":
		d.Used = d.TX
	case "max":
		d.Used = max(d.RX, d.TX)
	case "both":
		if math.MaxUint64-d.RX < d.TX {
			d.Gap = true
			return
		}
		d.Used = d.RX + d.TX
	}
}

func dispatchReports(db persist.DB, rules map[string]dispatchPolicy, now time.Time, preview bool) (map[string]*dispatchReport, error) {
	reports := map[string]*dispatchReport{}
	today := now.UTC().Format(time.DateOnly)
	first := today
	for id, p := range rules {
		if !p.Rule.Enabled && !preview {
			continue
		}
		start, reset := p.Rule.window(now)
		first = min(first, start)
		reports[id] = &dispatchReport{dispatchRule: p.Rule, Start: start, Reset: reset, Excluded: p.Rule.Enabled && p.ExcludedSince == start}
	}
	if len(reports) == 0 {
		return reports, nil
	}
	rows, err := db.Query(dispatchUsage, first, today)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u spec.Usage
		if err := rows.Scan(&u.Day, &u.NodeID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); err != nil {
			return nil, err
		}
		if d := reports[u.NodeID]; d != nil && u.Day >= d.Start && (d.Interface == "" || d.Interface == u.ListenerID) {
			d.add(u.RX, u.TX, u.Incomplete)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, d := range reports {
		d.calculate()
		d.correct(rules[id].Adjustments)
		if !preview && d.Excluded {
			continue
		}
		reached := d.Reported && !d.Gap && d.Used >= d.Limit
		if preview || reached {
			st, err := status(db, id)
			if err != nil {
				return nil, err
			}
			d.Gap = d.Gap || st.MeterError != ""
		}
		if d.Enabled && reached && !d.Gap {
			d.Excluded = true
		}
	}
	return reports, nil
}

// The caller intersects these IDs with its own authorized dynamic candidates.
// No fixed paths, assignments, service flags or DNS records are edited here.
func (s *Server) excludedNodes(db persist.DB, now time.Time) (map[string]bool, error) {
	if store, ok := db.(*persist.Store); ok {
		var result map[string]bool
		err := store.Update(func(tx *sql.Tx) error {
			var err error
			result, err = s.excludedNodes(tx, now)
			return err
		})
		return result, err
	}
	rules, err := loadDispatch(db)
	if err != nil {
		return nil, err
	}
	reports, err := dispatchReports(db, rules, now, false)
	if err != nil {
		return nil, err
	}
	excluded := map[string]bool{}
	changed := false
	for id, d := range reports {
		p := rules[id]
		since, action := "", "dispatch_resume"
		if d.Excluded {
			excluded[id] = true
			since = d.Start
			action = "dispatch_exclude"
		}
		if p.ExcludedSince != since {
			p.ExcludedSince = since
			rules[id] = p
			changed = true
			if err := audit(db, "system", action, id+" "+d.Start); err != nil {
				return nil, err
			}
		}
	}
	if changed {
		if err := persist.Save(db, dispatchKey, rules); err != nil {
			return nil, err
		}
	}
	return excluded, nil
}

func (s *Server) dispatchQuotaRoutes(mux *http.ServeMux) {
	s.dispatchCorrections(mux)
	s.adminRoute(mux, "GET /dispatch-quota", func(r *http.Request) (any, error) {
		out := []*dispatchReport{}
		err := s.db.Update(func(tx *sql.Tx) error {
			cur, err := current(tx)
			if err != nil {
				return err
			}
			rules, err := loadDispatch(tx)
			if err != nil {
				return err
			}
			for _, node := range cur.Catalog.Nodes {
				if _, ok := rules[node.ID]; !ok {
					rules[node.ID] = dispatchPolicy{Rule: dispatchRule{Node: node.ID, QuotaBytes: 1 << 40, Threshold: 90, Direction: "both", Cycle: "monthly", ResetDay: 1}}
				}
			}
			reports, err := dispatchReports(tx, rules, time.Now(), true)
			if err != nil {
				return err
			}
			for _, node := range cur.Catalog.Nodes {
				d := reports[node.ID]
				d.Name = node.Name
				out = append(out, d)
			}
			return nil
		})
		return out, err
	})
	s.adminRoute(mux, "POST /dispatch-quota", func(r *http.Request) (any, error) {
		var rule dispatchRule
		if err := decode(r, &rule); err != nil {
			return nil, err
		}
		if !rule.valid() {
			return nil, problem(422, "请检查节点、正整数字节额度、1–100% 阈值、计量方向、周期和 1–31 日重置日")
		}
		err := s.db.Update(func(tx *sql.Tx) error {
			cur, err := current(tx)
			if err != nil {
				return err
			}
			if _, ok := getNode(cur.Catalog, rule.Node); !ok {
				return problem(404, "未找到节点")
			}
			rules, err := loadDispatch(tx)
			if err != nil {
				return err
			}
			prior := rules[rule.Node]
			if prior.Rule.Version != rule.Version {
				return problem(409, "节点调度额度已更新，请刷新后重试")
			}
			if prior.Rule == rule {
				return nil
			}
			if err := powerCancel(tx, []string{rule.Node}, "计量范围变更，需要重新授权"); err != nil {
				return err
			}
			rule.Version++
			if err := validateDispatchScope(tx, cur, rule); err != nil {
				return err
			}
			rules[rule.Node] = dispatchPolicy{Rule: rule, Adjustments: prior.Adjustments}
			dispatchWake(tx, cur, rule.Node)
			if err := persist.Save(tx, dispatchKey, rules); err != nil {
				return err
			}
			action := "dispatch_disable"
			if rule.Enabled {
				action = "dispatch_enable"
			}
			return audit(tx, "admin", action, rule.Node)
		})
		return rule, err
	})
}
