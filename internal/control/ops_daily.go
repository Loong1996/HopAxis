package control

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const opsTrackKey = "operator/availability-v1"
const opsCutPrefix = "operator/cut-v1/"

type opsAvailability struct {
	At   int64
	Zone string
	Down []string
	Days map[string]*opsWindow
	Cuts map[string]int64
}
type opsWindow struct {
	Seconds map[string]uint64
	Covered int64
}
type opsRank struct {
	Label string `json:"label"`
	Value uint64 `json:"value"`
}
type opsSummary struct {
	Day         string            `json:"day"`
	Zone        string            `json:"zone"`
	Online      int               `json:"online"`
	Hosts       int               `json:"hosts"`
	Traffic     logicalBytes      `json:"traffic"`
	Customers   []opsRank         `json:"customers"`
	Rules       []opsRank         `json:"rules"`
	Offline     []opsRank         `json:"offline"`
	Observed    int64             `json:"observed_seconds"`
	Period      int64             `json:"period_seconds"`
	Amounts     map[string]string `json:"amounts"`
	HasReceipts bool              `json:"receipts_enabled"`
}
type opsDelivery struct {
	Day      string `json:"day"`
	Zone     string `json:"zone"`
	Admin    string `json:"admin"`
	Channel  string `json:"channel"`
	At       int64  `json:"at"`
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
}
type opsJournal map[string]opsDelivery

func startOpsDay(now time.Time, z *time.Location) time.Time {
	t := now.In(z)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, z)
}
func loadOpsTrack(db persist.DB) (opsAvailability, error) {
	v := opsAvailability{}
	e := tgLoad(db, opsTrackKey, &v)
	if v.Days == nil {
		v.Days = map[string]*opsWindow{}
	}
	if v.Cuts == nil {
		v.Cuts = map[string]int64{}
	}
	return v, e
}
func opsCut(tx *sql.Tx, start time.Time, now time.Time) error {
	// UTC usage observations cannot be split retroactively. Record the
	// actually received counter at each local midnight, without extrapolation.
	rows, e := stateUsageDay(tx, start.UTC().Format(time.DateOnly))
	if e != nil {
		return e
	}
	rows = slices.DeleteFunc(rows, func(u spec.Usage) bool { return u.Role != "entry" })
	return persist.Save(tx, opsCutPrefix+start.Format(time.DateOnly), rows)
}
func recordOpsTime(tx *sql.Tx, c opsSchedule, nodes []spec.NodeStatus, now time.Time) error {
	z, e := opsZone(c.Zone)
	if e != nil {
		return e
	}
	v, e := loadOpsTrack(tx)
	if e != nil {
		return e
	}
	if v.Zone != c.Zone || v.At < c.Activated {
		for day := range v.Cuts {
			if _, e = tx.Exec("DELETE FROM kv WHERE k=?", opsCutPrefix+day); e != nil {
				return e
			}
		}
		v = opsAvailability{Zone: c.Zone, Days: map[string]*opsWindow{}, Cuts: map[string]int64{}}
	}
	if v.At >= now.Unix() {
		return nil
	}
	start := startOpsDay(now, z)
	day := start.Format(time.DateOnly)
	if v.Cuts[day] == 0 && c.Zone != "UTC" && now.Sub(start) < 90*time.Second {
		if e = opsCut(tx, start, now); e != nil {
			return e
		}
		v.Cuts[day] = now.Unix()
	}
	// A long management outage is missing coverage, not Node downtime.
	if v.At > 0 && now.Unix()-v.At <= 90 {
		beg := time.Unix(v.At, 0).In(z)
		for beg.Unix() < now.Unix() {
			k := beg.Format(time.DateOnly)
			next := min(startOpsDay(beg, z).AddDate(0, 0, 1).Unix(), now.Unix())
			seconds := next - beg.Unix()
			if seconds <= 0 {
				break
			}
			d := v.Days[k]
			if d == nil {
				d = &opsWindow{Seconds: map[string]uint64{}}
				v.Days[k] = d
			}
			for _, id := range v.Down {
				d.Seconds[id] += uint64(seconds)
			}
			d.Covered += seconds
			beg = time.Unix(next, 0).In(z)
		}
	}
	v.At = now.Unix()
	v.Down = nil
	for _, node := range nodes {
		if node.Enrolled && !node.Online && node.LastSeen != nil {
			v.Down = append(v.Down, node.ID)
		}
	}
	before := start.AddDate(0, 0, -35).Format(time.DateOnly)
	maps.DeleteFunc(v.Days, func(k string, _ *opsWindow) bool { return k < before })
	for k := range v.Cuts {
		if k < before {
			if _, e = tx.Exec("DELETE FROM kv WHERE k=?", opsCutPrefix+k); e != nil {
				return e
			}
			delete(v.Cuts, k)
		}
	}
	return persist.Save(tx, opsTrackKey, v)
}

func dayUsageForOps(db persist.DB, track opsAvailability, start, end time.Time) ([]spec.Usage, bool, error) {
	t0, t1 := start.UTC(), end.UTC()
	if t0.Equal(t0.Truncate(24*time.Hour)) && t1.Sub(t0) == 24*time.Hour {
		u, e := stateUsageDay(db, t0.Format(time.DateOnly))
		return u, false, e
	}
	if track.Zone != start.Location().String() {
		return nil, true, nil
	}
	var out []spec.Usage
	missing := false
	for _, day := range []time.Time{t0.Truncate(24 * time.Hour), t0.Truncate(24*time.Hour).AddDate(0, 0, 1), t0.Truncate(24*time.Hour).AddDate(0, 0, 2)} {
		if !day.Before(t1) {
			break
		}
		var before, after []spec.Usage
		if day.Before(t0) {
			k := start.Format(time.DateOnly)
			if track.Cuts[k] == 0 {
				missing = true
				continue
			}
			if e := persist.Load(db, opsCutPrefix+k, &before); e != nil {
				return nil, true, e
			}
		}
		if day.AddDate(0, 0, 1).After(t1) {
			k := end.Format(time.DateOnly)
			if track.Cuts[k] == 0 {
				missing = true
				continue
			}
			if e := persist.Load(db, opsCutPrefix+k, &after); e != nil {
				return nil, true, e
			}
		} else {
			var e error
			after, e = stateUsageDay(db, day.Format(time.DateOnly))
			if e != nil {
				return nil, true, e
			}
		}
		type key struct{ Node, Service, Listener string }
		older := map[key]spec.Usage{}
		for _, u := range before {
			older[key{u.NodeID, u.ServiceID, u.ListenerID}] = u
		}
		for _, u := range after {
			if u.Role != "entry" {
				continue
			}
			k := key{u.NodeID, u.ServiceID, u.ListenerID}
			a := older[k]
			delete(older, k)
			if a.RX > u.RX || a.TX > u.TX {
				missing = true
				continue
			}
			u.RX -= a.RX
			u.TX -= a.TX
			u.Incomplete = u.Incomplete || a.Incomplete
			out = append(out, u)
		}
		if len(older) > 0 {
			missing = true
		}
	}
	return out, missing, nil
}
func opsTop(values map[string]uint64) []opsRank {
	r := make([]opsRank, 0, len(values))
	for k, v := range values {
		if v > 0 {
			r = append(r, opsRank{k, v})
		}
	}
	slices.SortFunc(r, func(a, b opsRank) int {
		if a.Value != b.Value {
			return cmp.Compare(b.Value, a.Value)
		}
		return cmp.Compare(a.Label, b.Label)
	})
	return r[:min(len(r), 3)]
}

func (s *Server) opsSummary(tx *sql.Tx, start time.Time, nodes []spec.NodeStatus) (opsSummary, error) {
	end := start.AddDate(0, 0, 1)
	r := opsSummary{Day: start.Format(time.DateOnly), Zone: start.Location().String(), Period: end.Unix() - start.Unix(), Hosts: len(nodes)}
	for _, n := range nodes {
		if n.Online {
			r.Online++
		}
	}
	v, e := loadOpsTrack(tx)
	if e != nil {
		return r, e
	}
	if d := v.Days[r.Day]; v.Zone == r.Zone && d != nil {
		r.Offline = opsTop(d.Seconds)
		r.Observed = d.Covered
	}
	u, gap, e := dayUsageForOps(tx, v, start, end)
	if e != nil {
		return r, e
	}
	r.Traffic.Missing = gap
	users := map[string]uint64{}
	rules := map[string]uint64{}
	cur, e := current(tx)
	if e != nil {
		return r, e
	}
	refs, _, e := logicalLinks(tx, cur, time.Now().UTC().Format(time.DateOnly))
	if e != nil {
		return r, e
	}
	count := 0
	for _, row := range u {
		if row.Role != "entry" {
			continue
		}
		count++
		r.Traffic.add(row.RX, row.TX, row.Incomplete)
		link := refs[row.ListenerID]
		if link.Service != row.ServiceID || link.Node != row.NodeID {
			r.Traffic.Missing = true
			continue
		}
		// Pseudonymous, stable labels are not host addresses, targets or mail.
		add := func(t map[string]uint64, key string) {
			v := logicalBytes{RX: t[key]}
			v.add(row.RX, row.TX, false)
			t[key] = v.Total
		}
		add(rules, "R-"+identity.Hash(link.Owner + "\x00" + link.Service)[:10])
		if link.Owner != "" {
			add(users, "U-"+identity.Hash(link.Owner)[:10])
		}
	}
	if count == 0 {
		r.Traffic.Missing = true
	}
	r.Customers, r.Rules = opsTop(users), opsTop(rules)
	if s.appEnabled("payments") && s.appEnabled("accounting") {
		r.Amounts, e = commerceReceiptAmounts(tx, start.Unix(), end.Unix())
		if e != nil {
			return r, e
		}
		r.HasReceipts = true
	}
	return r, nil
}
func (r opsSummary) message() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s 运维日报\n管理在线 %d/%d\n", r.Day, r.Zone, r.Online, r.Hosts)
	suffix := ""
	if r.Traffic.Missing {
		suffix = "（采样不完整）"
	}
	fmt.Fprintf(&b, "已报入口流量 ↑ %d B ↓ %d B%s\n", r.Traffic.RX, r.Traffic.TX, suffix)
	rank := func(name, unit string, rows []opsRank) {
		fmt.Fprintf(&b, "%s前三", name)
		if len(rows) == 0 {
			b.WriteString(" 暂无记录")
		}
		for _, row := range rows {
			fmt.Fprintf(&b, "  %s %d%s", row.Label, row.Value, unit)
		}
		b.WriteByte('\n')
	}
	rank("用户", " B", r.Customers)
	rank("规则", " B", r.Rules)
	rank("管理离线", " 秒", r.Offline)
	fmt.Fprintf(&b, "在线监测覆盖 %d/%d 秒\n", r.Observed, r.Period)
	if r.HasReceipts {
		b.WriteString("在线实收")
		if len(r.Amounts) == 0 {
			b.WriteString(" 暂无入账")
		}
		for _, currency := range slices.Sorted(maps.Keys(r.Amounts)) {
			fmt.Fprintf(&b, "  %s %s", currency, r.Amounts[currency])
		}
	}
	return strings.TrimSpace(b.String())
}
func opsReportDays(now time.Time, c opsSchedule, z *time.Location) []time.Time {
	today := startOpsDay(now, z)
	var days []time.Time
	for i := 7; i >= 0; i-- {
		when := today.AddDate(0, 0, -i)
		if when.Before(startOpsDay(time.Unix(c.Activated, 0), z)) {
			continue
		}
		if when.Equal(today) && now.In(z).Hour()*60+now.In(z).Minute() < c.Hour*60+c.Minute {
			continue
		}
		days = append(days, when.AddDate(0, 0, -1))
	}
	return days
}
func loadOpsJournal(db persist.DB) (opsJournal, error) {
	v := opsJournal{}
	e := tgLoad(db, opsOutboxKey, &v)
	return v, e
}
func (s *Server) runOpsDaily(ctx context.Context, c noticeSettings, schedule opsSchedule, st spec.State, now time.Time, send func(context.Context, notify.Target, string) error) error {
	z, e := opsZone(schedule.Zone)
	if e != nil {
		return e
	}
	if e = s.db.Update(func(tx *sql.Tx) error { return recordOpsTime(tx, schedule, st.Nodes, now) }); e != nil {
		return e
	}
	log, e := loadOpsJournal(s.db)
	if e != nil {
		return e
	}
	maps.DeleteFunc(log, func(_ string, v opsDelivery) bool { return v.At < now.AddDate(0, 0, -36).Unix() })
	sent := 0
	for _, day := range opsReportDays(now, schedule, z) {
		msg := ""
		for _, receiver := range schedule.Recipients {
			dest, id, e := opsTarget(receiver, c)
			if e != nil {
				continue
			}
			key := identity.Hash(day.Format(time.DateOnly) + "/" + schedule.Zone + "/" + id)
			item := log[key]
			if item.State == "sent" || item.State == "sending" || item.At != 0 && now.Unix()-item.At < 300 {
				continue
			}
			if sent >= 8 || ctx.Err() != nil || !s.appEnabled("notifications") {
				return ctx.Err()
			}
			if msg == "" {
				e = s.db.Update(func(tx *sql.Tx) error {
					status, e := stateNodes(tx, st.Catalog.Nodes)
					if e != nil {
						return e
					}
					report, e := s.opsSummary(tx, day, status)
					if e == nil {
						msg = report.message()
					}
					return e
				})
				if e != nil {
					return e
				}
			}
			sent++
			item = opsDelivery{Day: day.Format(time.DateOnly), Zone: schedule.Zone, Admin: receiver.Name, Channel: receiver.Channel, Attempts: item.Attempts + 1, At: now.Unix(), State: "sending"}
			log[key] = item
			// If the process dies after the external send but before the local
			// receipt, require an operator to reconcile that ambiguous delivery.
			if e = persist.Save(s.db, opsOutboxKey, log); e != nil {
				return e
			}
			result := send(ctx, dest, msg)
			if result != nil {
				item.State = "retry"
			} else {
				item.State = "sent"
			}
			log[key] = item
			if e = persist.Save(s.db, opsOutboxKey, log); e != nil {
				return e
			}
			if e = s.recordNotice(receiver.Channel, "运维日报 "+item.Day+" · "+receiver.Name, result); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s *Server) operatorReports(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /notifications/daily", func(r *http.Request) (any, error) {
		var out any
		e := s.db.Update(func(tx *sql.Tx) error {
			c, e := loadOpsSchedule(tx)
			if e != nil {
				return e
			}
			z, e := opsZone(c.Zone)
			if e != nil {
				return e
			}
			day := startOpsDay(time.Now(), z).AddDate(0, 0, -1)
			if raw := r.URL.Query().Get("day"); raw != "" {
				t, e := time.ParseInLocation(time.DateOnly, raw, z)
				if e != nil || t.After(day) || t.Before(day.AddDate(0, 0, -34)) {
					return problem(422, "可预览最近 35 个完整自然日")
				}
				day = t
			}
			cur, e := current(tx)
			if e != nil {
				return e
			}
			nodes, e := stateNodes(tx, cur.Catalog.Nodes)
			if e != nil {
				return e
			}
			view, e := s.opsSummary(tx, day, nodes)
			if e != nil {
				return e
			}
			log, e := loadOpsJournal(tx)
			if e != nil {
				return e
			}
			n, e := loadNotices(tx)
			if e != nil {
				return e
			}
			var active []string
			for _, ch := range n.Channels {
				if ch.Enabled {
					active = append(active, ch.Destination.Kind)
				}
			}
			out = map[string]any{"schedule": c, "channels": active, "report": view, "preview": view.message(), "deliveries": log}
			return nil
		})
		return out, e
	})
	s.adminRoute(mux, "POST /notifications/daily", func(r *http.Request) (any, error) {
		var cmd opsRequest
		if e := decode(r, &cmd); e != nil {
			return nil, e
		}
		if !noticeDispatch.TryLock() {
			return nil, problem(409, "正在发送通知，稍后重试")
		}
		defer noticeDispatch.Unlock()
		err := s.db.Update(func(tx *sql.Tx) error {
			if cmd.Action == "schedule" {
				return saveOpsSchedule(tx, cmd, time.Now())
			}
			v, e := loadOpsSchedule(tx)
			if e != nil {
				return e
			}
			log, e := loadOpsJournal(tx)
			if e != nil {
				return e
			}
			item, ok := log[cmd.ID]
			if !cmd.Confirm || v.Version != cmd.Version || !ok || item.State != "sending" || !slices.Contains([]string{"sent", "retry"}, cmd.Action) {
				return problem(409, "请先人工核对该笔发送记录")
			}
			item.State = cmd.Action
			log[cmd.ID] = item
			if e = persist.Save(tx, opsOutboxKey, log); e != nil {
				return e
			}
			return audit(tx, "admin", "operator_report_"+cmd.Action, cmd.ID)
		})
		return map[string]bool{"saved": err == nil}, err
	})
}
