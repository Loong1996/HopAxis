package control

import (
	"database/sql"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const dispatchKey = "dispatch-quota/v1"
const dispatchUsage = "SELECT day,node,listener,rx,tx,incomplete FROM usage WHERE (role='host' OR (role='transit' AND listener LIKE 'vendor/@%')) AND service='' AND day BETWEEN ? AND ?"

type dispatchRule struct {
	IncludeEntries bool   `json:"include_entries,omitempty"`
	Interface      string `json:"interface,omitempty"`
	Node           string `json:"node"`
	Version        uint64 `json:"version"`
	Enabled        bool   `json:"enabled"`
	QuotaBytes     uint64 `json:"quota_bytes"`
	Threshold      int    `json:"threshold"`
	WarnThreshold  int    `json:"warn_threshold,omitempty"`
	StopThreshold  int    `json:"stop_threshold,omitempty"`
	Direction      string `json:"direction"`
	Cycle          string `json:"cycle"`
	ResetDay       int    `json:"reset_day"`
}

type dispatchPolicy struct {
	Adjustments []dispatchAdjustment
	Rule        dispatchRule
	// Remember a confirmed exclusion through late gap reports and restarts.
	ExcludedSince string
	StoppedSince  string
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
	Warning  bool   `json:"warning,omitempty"`
	Stopped  bool   `json:"stopped,omitempty"`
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

func dispatchResources(c spec.Catalog) []spec.Node {
	out := slices.Clone(c.Nodes)
	seen := map[string]bool{}
	for _, m := range c.Mappings {
		if m.Pool != "" && !seen[m.Pool] {
			out = append(out, spec.Node{ID: "@" + m.Pool, Name: "商家池 · " + m.Pool})
			seen[m.Pool] = true
		}
	}
	return out
}
func dispatchResource(c spec.Catalog, id string) bool {
	if strings.HasPrefix(id, "@") {
		return slices.ContainsFunc(c.Mappings, func(m spec.Mapping) bool { return m.Pool != "" && "@"+m.Pool == id })
	}
	_, ok := getNode(c, id)
	return ok
}

// Called by commitVersion so a recycled node ID cannot inherit an opt-in.
func pruneDispatchQuotas(tx *sql.Tx, next spec.Catalog) error {
	rules, err := loadDispatch(tx)
	if err != nil {
		return err
	}
	before := len(rules)
	for id := range rules {
		if !dispatchResource(next, id) {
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
		r.WarnThreshold >= 0 && r.WarnThreshold < r.Threshold &&
		(r.StopThreshold == 0 || r.StopThreshold >= r.Threshold && r.StopThreshold <= 100) &&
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

func (r dispatchRule) thresholdBytes(percent int) uint64 {
	// QuotaBytes <= 2^53-1, so even a 100 percent threshold fits.
	return (r.QuotaBytes*uint64(percent) + 99) / 100
}

func (d *dispatchReport) calculate() {
	// Round up to a whole byte. The browser-safe quota bound also keeps the product in range.
	d.Limit = d.thresholdBytes(d.Threshold)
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
		reports[id] = &dispatchReport{
			dispatchRule: p.Rule, Start: start, Reset: reset,
			Excluded: p.Rule.Enabled && p.ExcludedSince == start,
			Stopped:  p.Rule.Enabled && p.Rule.StopThreshold > 0 && p.StoppedSince == start,
		}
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
		if strings.HasPrefix(u.ListenerID, spec.VendorMeterPrefix+"@") {
			u.NodeID = strings.TrimPrefix(u.ListenerID, spec.VendorMeterPrefix)
			u.ListenerID = ""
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
		warn := d.Reported && d.WarnThreshold > 0 && d.Used >= d.thresholdBytes(d.WarnThreshold)
		reached := d.Reported && d.Used >= d.Limit
		stop := d.StopThreshold > 0 && d.Used >= d.thresholdBytes(d.StopThreshold)
		if !strings.HasPrefix(id, "@") && (preview || !d.Gap && (warn || reached && !d.Excluded || stop && !d.Stopped)) {
			st, err := status(db, id)
			if err != nil {
				return nil, err
			}
			d.Gap = d.Gap || st.MeterError != ""
		}
		if d.Enabled && !d.Gap {
			d.Warning = warn
			d.Excluded = d.Excluded || reached
			d.Stopped = d.Stopped || reached && stop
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
	excluded, _, err := dispatchMasks(db, now)
	return excluded, err
}

func dispatchMasks(db persist.DB, now time.Time) (map[string]bool, map[string]bool, error) {
	rules, err := loadDispatch(db)
	if err != nil {
		return nil, nil, err
	}
	reports, err := dispatchReports(db, rules, now, false)
	if err != nil {
		return nil, nil, err
	}
	excluded, stopped := map[string]bool{}, map[string]bool{}
	changed := false
	for id, d := range reports {
		p := rules[id]
		since, action := "", "dispatch_resume"
		if d.Excluded {
			excluded[id] = true
			since = d.Start
			action = "dispatch_exclude"
		}
		stopSince := ""
		if d.Stopped {
			stopped[id] = true
			stopSince = d.Start
		}
		if p.StoppedSince != stopSince {
			p.StoppedSince = stopSince
			changed = true
			if d.Stopped {
				if err := audit(db, "system", "dispatch_stop_native", id+" "+d.Start); err != nil {
					return nil, nil, err
				}
			}
		}
		if p.ExcludedSince != since {
			p.ExcludedSince = since
			changed = true
			if err := audit(db, "system", action, id+" "+d.Start); err != nil {
				return nil, nil, err
			}
		}
		rules[id] = p
	}
	if changed {
		if err := persist.Save(db, dispatchKey, rules); err != nil {
			return nil, nil, err
		}
	}
	return excluded, stopped, nil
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
			for _, node := range dispatchResources(cur.Catalog) {
				if _, ok := rules[node.ID]; !ok {
					rules[node.ID] = dispatchPolicy{Rule: dispatchRule{Node: node.ID, QuotaBytes: 1 << 40, Threshold: 90, Direction: "both", Cycle: "monthly", ResetDay: 1}}
				}
			}
			reports, err := dispatchReports(tx, rules, time.Now(), true)
			if err != nil {
				return err
			}
			for _, node := range dispatchResources(cur.Catalog) {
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
			return nil, problem(422, "请核对节点、额度、方向和账期。预警须低于退出阈值，强制断开不得早于退出，百分比为 1–100")
		}
		err := s.db.Update(func(tx *sql.Tx) error {
			cur, err := current(tx)
			if err != nil {
				return err
			}
			if !dispatchResource(cur.Catalog, rule.Node) {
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

// Notify once per active template, even when many ports and entries share it.
func nativeQuotaAlerts(st spec.State, reports map[string]*dispatchReport, next map[string]string) {
	if len(reports) == 0 {
		return
	}
	active := map[string]bool{}
	for _, svc := range st.Catalog.Services {
		if !svc.Disabled {
			active[svc.TemplateID] = true
		}
	}
	for _, t := range st.Catalog.Templates {
		if !active[t.ID] || t.Driver != "native" || t.Policy == nil || len(t.Policy.Exits) < 2 {
			continue
		}
		exhausted := true
		for _, id := range t.Policy.Exits {
			if d := reports[id]; d == nil || !d.Excluded {
				exhausted = false
				break
			}
		}
		if exhausted {
			next["native-exhausted/"+t.ID] = t.Name + " (" + t.ID + ") 全部内置出口已达调度额度，暂停新会话"
		}
	}
}
