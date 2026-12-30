package control

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type overviewFilter struct {
	From    string `json:"from"`
	Until   string `json:"until"`
	Account string `json:"account"`
}
type overviewRank struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	logicalBytes
}
type overviewHost struct {
	overviewRank
	Online   bool `json:"online"`
	Enrolled bool `json:"enrolled"`
}
type overviewEvent struct {
	ID   string `json:"id"`
	At   int64  `json:"at"`
	Kind string `json:"kind"`
}
type hostOverview struct {
	overviewFilter
	At int64 `json:"at"`
	logicalBytes
	Days        []logicalDay     `json:"days"`
	Users       []*overviewRank  `json:"users"`
	Services    []*overviewRank  `json:"services"`
	Hosts       []overviewHost   `json:"hosts"`
	Events      []overviewEvent  `json:"events"`
	Areas       []sourceGeoArea  `json:"areas"`
	SourceState string           `json:"source_state"`
	SourceFrom  string           `json:"source_from,omitempty"`
	Receipts    []statementTotal `json:"receipts"`
	Finance     bool             `json:"finance"`
	Commerce    bool             `json:"commerce"`
	Alerts      bool             `json:"alerts"`
}

func (s *Server) hostOverview(r *http.Request) (any, error) {
	var q overviewFilter
	if err := decode(r, &q); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	from, e1 := time.Parse(time.DateOnly, q.From)
	until, e2 := time.Parse(time.DateOnly, q.Until)
	if e1 != nil || e2 != nil || until.Before(from) || until.After(now) || from.Before(now.Truncate(24*time.Hour).AddDate(0, 0, -34)) {
		return nil, problem(422, "请选择最近 35 天以内的连续 UTC 日期")
	}
	s.apps.gate.RLock()
	defer s.apps.gate.RUnlock()
	q.Account = strings.TrimSpace(q.Account)
	out := hostOverview{overviewFilter: q, At: now.Unix(), Commerce: s.appEnabled("commerce"), Alerts: s.appEnabled("notifications"), SourceState: "disabled"}
	out.Finance = out.Commerce && s.appEnabled("accounting") && s.appEnabled("payments")
	end := until.AddDate(0, 0, 1)
	err := s.db.Update(func(tx *sql.Tx) error {
		if q.Account != "" {
			if !out.Commerce {
				return problem(403, "用户管理未启用")
			}
			if len(q.Account) > 320 {
				return problem(422, "用户筛选条件过长")
			}
			a, err := accountRef(tx, q.Account)
			if err != nil {
				return err
			}
			out.Account = a.ID
		}
		if err := out.usage(tx, from, end, now); err != nil {
			return err
		}
		if out.Finance {
			return out.payments(tx, from.Unix(), end.Unix())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if s.appEnabled("sources") {
		if err = out.geography(s, from, end, now); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (out *hostOverview) usage(tx *sql.Tx, from, end, now time.Time) error {
	cur, e := current(tx)
	if e != nil {
		return e
	}
	links, _, e := logicalLinks(tx, cur, now.Format(time.DateOnly))
	if e != nil {
		return e
	}
	accounts := map[string]string{}
	if out.Commerce {
		owners, e := sourceOwnerIndex(tx, cur)
		if e != nil {
			return e
		}
		active := map[string]string{}
		for _, v := range cur.Catalog.Services {
			active[v.ID] = v.Owner
		}
		for id, l := range links {
			if l.Owner == "" || active[l.Service] != l.Owner {
				continue
			}
			account, e := owners.account(tx, l.Service, id, l.Node)
			if e != nil {
				return e
			}
			accounts[id] = account
		}
	}
	nodes, e := stateNodes(tx, cur.Catalog.Nodes)
	if e != nil {
		return e
	}
	dayIndex := map[string]int{}
	for d := from; d.Before(end); d = d.AddDate(0, 0, 1) {
		k := d.Format(time.DateOnly)
		dayIndex[k] = len(out.Days)
		out.Days = append(out.Days, logicalDay{Day: k})
	}
	users, services, hosts := map[string]*overviewRank{}, map[string]*overviewRank{}, map[string]*overviewRank{}
	type observation struct{ day, id string }
	touched := map[observation]bool{}
	rows, e := tx.Query(meteredUsage, out.From, out.Until)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var u spec.Usage
		if e = rows.Scan(&u.Day, &u.NodeID, &u.ServiceID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); e != nil {
			return e
		}
		a := accounts[u.ListenerID]
		l, linked := links[u.ListenerID]
		linked = linked && l.Node == u.NodeID && l.Service == u.ServiceID
		if out.Account != "" && (!linked || a != out.Account) {
			continue
		}
		d, ok := dayIndex[u.Day]
		if !ok {
			continue
		}
		gap := u.Incomplete || !linked
		out.add(u.RX, u.TX, gap)
		out.Days[d].add(u.RX, u.TX, gap)
		touched[observation{u.Day, u.NodeID}] = true
		add := func(m map[string]*overviewRank, id, label string) {
			if m[id] == nil {
				m[id] = &overviewRank{ID: id, Label: label}
			}
			m[id].add(u.RX, u.TX, gap)
		}
		add(hosts, u.NodeID, u.NodeID)
		if !linked {
			continue
		}
		if a != "" {
			add(users, a, a)
		}
		add(services, u.ServiceID, l.Label)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	ranked := func(m map[string]*overviewRank) []*overviewRank {
		list := slices.Collect(maps.Values(m))
		slices.SortFunc(list, func(a, b *overviewRank) int { return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(a.ID, b.ID)) })
		return list[:min(12, len(list))]
	}
	out.Users, out.Services = ranked(users), ranked(services)
	for i, n := range nodes {
		row := hosts[n.ID]
		if row == nil {
			if out.Account != "" {
				continue
			}
			row = &overviewRank{ID: n.ID}
		}
		row.Label = cur.Catalog.Nodes[i].Name
		out.Hosts = append(out.Hosts, overviewHost{*row, n.Online, n.Enrolled})
	}
	slices.SortStableFunc(out.Hosts, func(a, b overviewHost) int { return cmp.Compare(b.Total, a.Total) })
	if !out.Alerts {
		return nil
	}
	event := func(id string, at int64, kind string) {
		if at < from.Unix() || at >= end.Unix() || out.Account != "" && !touched[observation{time.Unix(at, 0).UTC().Format(time.DateOnly), id}] {
			return
		}
		out.Events = append(out.Events, overviewEvent{id, at, kind})
	}
	var j hostJournal
	if e = tgLoad(tx, hostJournalKey, &j); e != nil {
		return e
	}
	for _, ev := range j.Events {
		kind := "管理离线"
		if ev.Online {
			kind = "管理上线"
		}
		event(ev.ID, ev.At, kind)
	}
	var records []noticeIncident
	if e = tgLoad(tx, noticeHistoryKey, &records); e != nil {
		return e
	}
	t, e := loadNoticeTracker(tx)
	if e != nil {
		return e
	}
	for _, w := range t.Watches {
		if w.Event != nil {
			records = append(records, *w.Event)
		}
	}
	for _, ev := range records {
		event(ev.Node, ev.FiredAt.Unix(), noticeMetrics[ev.Metric]+" · 告警")
		if ev.EndedAt != nil {
			kind := "结束"
			if ev.Reason == "recovered" {
				kind = "恢复"
			}
			event(ev.Node, ev.EndedAt.Unix(), noticeMetrics[ev.Metric]+" · "+kind)
		}
	}
	slices.SortFunc(out.Events, func(a, b overviewEvent) int {
		return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Kind, b.Kind))
	})
	out.Events = out.Events[:min(100, len(out.Events))]
	return nil
}

// The same frozen snapshots and exact decimal math as the reconciliation
// report. Only aggregate amounts leave this handler.
func (out *hostOverview) payments(tx *sql.Tx, start, end int64) error {
	rows, e := tx.Query(statementPayments, out.Account, out.Account, start, end)
	if e != nil {
		return e
	}
	defer rows.Close()
	b := statementBuilder{sums: map[string]*statementTotal{}}
	for rows.Next() {
		var id, user, channel, state, transaction string
		var live bool
		var cents, created, settled int64
		var raw []byte
		if e = rows.Scan(&id, &user, &channel, &live, &cents, &state, &created, &settled, &transaction, &raw); e != nil {
			return e
		}
		if !live || state != "paid" || settled < start || settled >= end || out.Account != "" && user != out.Account {
			continue
		}
		d := paymentDetail{Price: paymentPrice{Cents: cents, Minor: cents, Currency: "CNY", Precision: 2}}
		if len(raw) > 0 {
			if e = json.Unmarshal(raw, &d); e != nil {
				return e
			}
		}
		if d.Price.Cents != cents || d.Price.Minor < 1 || d.Price.Precision < 0 || d.Price.Precision > 2 || d.Price.Currency == "" {
			return problem(409, "支付订单快照错误")
		}
		currency, amount, digits, e := receiptAmount(d)
		if e != nil {
			return e
		}
		kind := "topup"
		if d.Business != nil {
			kind = "subscription"
		}
		b.sum("total", currency, digits, amount)
		b.sum("kind/"+kind, currency, digits, amount)
		b.sum("channel/"+channel, currency, digits, amount)
		b.sum("day/"+time.Unix(settled, 0).UTC().Format(time.DateOnly), currency, digits, amount)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	for _, k := range slices.Sorted(maps.Keys(b.sums)) {
		v := b.sums[k]
		v.Amount = v.value.FloatString(v.Precision)
		out.Receipts = append(out.Receipts, *v)
	}
	return nil
}

// Read the authorized source window separately from the SQL transaction.
// Do not keep client IPs or the unrestricted owner/route pickers in a result.
func (out *hostOverview) geography(s *Server, from, end, now time.Time) error {
	a := &s.sources
	a.mu.Lock()
	session := a.session
	if session == "" {
		a.mu.Unlock()
		return nil
	}
	hour := now.Unix() / 3600
	a.prune(hour)
	first := (hour - int64(a.hours) + 1) * 3600
	out.SourceFrom = time.Unix(first, 0).UTC().Format(time.RFC3339)
	out.SourceState = "ok"
	if first > from.Unix() || a.gapAt != 0 || a.limitedAt != 0 {
		out.SourceState = "partial"
	}
	data := map[sourceRecord]sourceCounters{}
	for k, v := range a.records {
		if k.hour >= from.Unix()/3600 && k.hour < end.Unix()/3600 && (out.Account == "" || k.owner == out.Account) {
			data[k] = v
		}
	}
	a.mu.Unlock()
	var cfg sourceSettings
	if e := tgLoad(s.db, sourceSettingsKey, &cfg); e != nil {
		return e
	}
	_, db, e := a.geo.current(s.db)
	if e != nil {
		out.SourceState = "partial"
	}
	var geo sourceGeoReport
	geo.aggregate(data, geoResolver(db, cfg.Regions))
	a.mu.Lock()
	defer a.mu.Unlock()
	if session != a.session {
		return problem(409, "来源采集授权已变化，请刷新")
	}
	out.Areas = geo.Areas[:min(20, len(geo.Areas))]
	return nil
}
func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "POST /hosts/overview", s.hostOverview)
	}})
}
