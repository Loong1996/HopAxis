package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const opsHostKey = "operator/hosts-v1"
const opsScheduleKey = "operator/schedule-v1"
const opsOutboxKey = "operator/dispatch-v1"

type opsRecipient struct {
	Name      string `json:"name"`
	Channel   string `json:"channel"`
	Recipient string `json:"recipient,omitempty"`
}
type opsSchedule struct {
	Version    uint64         `json:"version"`
	Enabled    bool           `json:"enabled"`
	Zone       string         `json:"zone"`
	Hour       int            `json:"hour"`
	Minute     int            `json:"minute"`
	Recipients []opsRecipient `json:"recipients"`
	Activated  int64          `json:"activated,omitempty"`
}
type hostBill struct {
	Provider     string `json:"provider"`
	Note         string `json:"note"`
	Currency     string `json:"currency"`
	Cost         int64  `json:"cost_minor"`
	Cycle        string `json:"cycle"`
	Due          string `json:"due"`
	Zone         string `json:"zone"`
	Warn         int    `json:"days_before"`
	Renewal      bool   `json:"renewal"`
	Traffic      bool   `json:"traffic"`
	Connectivity bool   `json:"connectivity"`
	MutedUntil   int64  `json:"muted_until,omitempty"`
}
type opsRenewal struct {
	At       int64  `json:"at"`
	Key      string `json:"key"`
	From     string `json:"from"`
	Due      string `json:"due"`
	Zone     string `json:"zone"`
	Cost     int64  `json:"cost_minor"`
	Currency string `json:"currency"`
	Note     string `json:"note"`
	Kind     string `json:"kind"`
}
type opsHost struct {
	Version uint64   `json:"version"`
	Anchor  int      `json:"anchor"`
	Bill    hostBill `json:"bill"`
	LastAt  int64    `json:"last_at"`
}
type hostBook map[string]opsHost
type opsRequest struct {
	Action  string      `json:"action"`
	ID      string      `json:"id"`
	Version uint64      `json:"version"`
	Catalog int64       `json:"catalog"`
	Confirm bool        `json:"confirm"`
	Bill    hostBill    `json:"bill"`
	Key     string      `json:"key"`
	Due     string      `json:"due"`
	Note    string      `json:"note"`
	Daily   opsSchedule `json:"daily"`
}

var opsCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

func textOps(s string, n int) bool {
	return len([]rune(s)) <= n && strings.IndexFunc(s, unicode.IsControl) < 0
}
func opsZone(s string) (*time.Location, error) {
	if s == "" || s == "Local" || len(s) > 64 || strings.ContainsAny(s, "\\\x00") || strings.Contains(s, "..") {
		return nil, problem(422, "请选择有效的 IANA 时区")
	}
	z, e := time.LoadLocation(s)
	if e != nil {
		return nil, problem(422, "请选择有效的 IANA 时区")
	}
	return z, nil
}
func opsDue(s, zone string) (time.Time, error) {
	z, e := opsZone(zone)
	if e != nil {
		return time.Time{}, e
	}
	d, e := time.ParseInLocation("2006-01-02T15:04", s, z)
	if e != nil || d.Year() < 1970 || d.Year() > 9998 || d.Format("2006-01-02T15:04") != s {
		return time.Time{}, problem(422, "到期时间无效或处于不存在的本地时间")
	}
	return d, nil
}
func (b hostBill) valid() (time.Time, error) {
	if strings.TrimSpace(b.Provider) == "" || !textOps(b.Provider, 80) || !textOps(b.Note, 256) || !opsCurrency.MatchString(b.Currency) || b.Cost < 0 || b.Cost > 1_000_000_000_000 || b.Warn < 0 || b.Warn > 180 || !slices.Contains([]string{"daily", "weekly", "monthly", "quarterly", "annual", "custom"}, b.Cycle) || b.MutedUntil < 0 || b.MutedUntil > 253400000000 {
		return time.Time{}, problem(422, "请核对服务商、币种、金额、周期及提醒设置")
	}
	return opsDue(b.Due, b.Zone)
}
func nextOpsDue(b opsHost) string {
	at, e := opsDue(b.Bill.Due, b.Bill.Zone)
	if e != nil {
		return ""
	}
	switch b.Bill.Cycle {
	case "daily":
		at = at.AddDate(0, 0, 1)
	case "weekly":
		at = at.AddDate(0, 0, 7)
	case "custom":
		return ""
	default:
		months := map[string]int{"monthly": 1, "quarterly": 3, "annual": 12}[b.Bill.Cycle]
		last := time.Date(at.Year(), at.Month()+time.Month(months)+1, 0, at.Hour(), at.Minute(), 0, 0, at.Location())
		at = last.AddDate(0, 0, min(0, max(1, b.Anchor)-last.Day()))
	}
	return at.Format("2006-01-02T15:04")
}
func loadHostBook(db persist.DB) (hostBook, error) {
	rows := hostBook{}
	e := tgLoad(db, opsHostKey, &rows)
	if rows == nil {
		rows = hostBook{}
	}
	return rows, e
}
func loadOpsSchedule(db persist.DB) (opsSchedule, error) {
	c := opsSchedule{Zone: "UTC", Hour: 1}
	e := tgLoad(db, opsScheduleKey, &c)
	return c, e
}
func opsTarget(r opsRecipient, c noticeSettings) (notify.Target, string, error) {
	if !textOps(r.Name, 48) || strings.TrimSpace(r.Name) == "" || len(r.Recipient) > 254 {
		return notify.Target{}, "", problem(422, "请填写管理员姓名和有效接收地址")
	}
	ch := c.find(r.Channel)
	t := ch.Destination
	if !ch.Enabled {
		return t, "", problem(422, "请先在通知渠道中开启对应渠道")
	}
	if r.Recipient != "" {
		switch r.Channel {
		case "smtp", "telegram":
			t.Recipient = r.Recipient
		default:
			return t, "", problem(422, "该渠道只能使用已授权的接收端点")
		}
	}
	if e := t.Validate(); e != nil {
		return t, "", problem(422, "请核对日报接收人或渠道设置")
	}
	return t, identity.Hash(t.Kind + "\x00" + t.Recipient), nil
}
func saveOpsSchedule(tx *sql.Tx, r opsRequest, now time.Time) error {
	v, e := loadOpsSchedule(tx)
	if e != nil {
		return e
	}
	d := r.Daily
	if v.Version != r.Version || !r.Confirm {
		return problem(409, "请重新核对日报版本和名单")
	}
	if d.Hour < 0 || d.Hour > 23 || d.Minute < 0 || d.Minute > 59 || len(d.Recipients) > 16 || d.Enabled && len(d.Recipients) == 0 {
		return problem(422, "请指定推送时间和 1–16 个接收人")
	}
	if _, e = opsZone(d.Zone); e != nil {
		return e
	}
	n, e := loadNotices(tx)
	if e != nil {
		return e
	}
	if d.Enabled {
		known := map[string]bool{}
		for _, target := range d.Recipients {
			_, id, e := opsTarget(target, n)
			if e != nil {
				return e
			}
			if known[id] {
				return problem(422, "同一渠道的同一接收人只能登记一次")
			}
			known[id] = true
		}
	} else {
		d.Recipients = nil
	}
	d.Activated = v.Activated
	if d.Enabled && (!v.Enabled || d.Zone != v.Zone) {
		d.Activated = now.Unix()
	}
	d.Version = v.Version + 1
	if e = persist.Save(tx, opsScheduleKey, d); e != nil {
		return e
	}
	return audit(tx, "admin", "operator_report_settings", fmt.Sprint(d.Version))
}

func opsHistoryKey(id string) string { return "operator/renewals-v1/" + id }
func opsHostChange(tx *sql.Tx, c opsRequest, now time.Time) (opsHost, error) {
	var zero opsHost
	cur, e := current(tx)
	if e != nil {
		return zero, e
	}
	if _, exists := getNode(cur.Catalog, c.ID); !exists {
		return zero, problem(404, "未找到主机")
	}
	if !c.Confirm || cur.Revision != c.Catalog || !textOps(c.Note, 256) {
		return zero, problem(409, "请重新核对主机和续费信息")
	}
	book, e := loadHostBook(tx)
	if e != nil {
		return zero, e
	}
	item, exists := book[c.ID]
	var history []opsRenewal
	if e = tgLoad(tx, opsHistoryKey(c.ID), &history); e != nil {
		return zero, e
	}
	if c.Action == "renew" || c.Action == "extend" {
		if len(c.Key) < 12 || len(c.Key) > 96 || !textOps(c.Key, 96) {
			return zero, problem(422, "缺少本次续费的唯一标识")
		}
		for _, v := range history {
			if v.Key == c.Key {
				if v.Due != c.Due || v.Kind != c.Action || v.Note != c.Note {
					return zero, problem(409, "重试内容不一致")
				}
				return item, nil
			}
		}
	}
	if c.Version != item.Version {
		return zero, problem(409, "主机台账已变化，请重新核对")
	}
	switch c.Action {
	case "save":
		due, e := c.Bill.valid()
		if e != nil {
			return zero, e
		}
		if !exists || item.Bill.Due != c.Bill.Due || item.Bill.Cycle != c.Bill.Cycle {
			item.Anchor = due.Day()
		}
		item.Bill = c.Bill
	case "renew", "extend":
		if !exists {
			return zero, problem(409, "请先登记主机成本")
		}
		next, e := opsDue(c.Due, item.Bill.Zone)
		if e != nil {
			return zero, e
		}
		prior, e := opsDue(item.Bill.Due, item.Bill.Zone)
		if e != nil || !next.After(prior) {
			return zero, problem(422, "新到期时间必须晚于原到期时间")
		}
		h := opsRenewal{At: now.Unix(), Due: c.Due, From: item.Bill.Due, Currency: item.Bill.Currency, Note: c.Note, Zone: item.Bill.Zone, Kind: c.Action, Key: c.Key}
		if c.Action == "renew" {
			h.Cost = item.Bill.Cost
		}
		if nextOpsDue(item) != c.Due {
			item.Anchor = next.Day()
		}
		item.Bill.Due = c.Due
		history = append(history, h)
		if e = persist.Save(tx, opsHistoryKey(c.ID), history); e != nil {
			return zero, e
		}
	case "remove":
		if !exists {
			return zero, problem(404, "未登记该主机")
		}
		item.Bill = hostBill{}
	default:
		return zero, problem(422, "未知主机维护操作")
	}
	item.LastAt = now.Unix()
	item.Version++
	book[c.ID] = item
	if e := persist.Save(tx, opsHostKey, book); e != nil {
		return zero, e
	}
	if e := audit(tx, "admin", "host_bill_"+c.Action, c.ID); e != nil {
		return zero, e
	}
	return item, nil
}
func pruneOpsHosts(tx *sql.Tx, c spec.Catalog) error {
	book, e := loadHostBook(tx)
	if e != nil {
		return e
	}
	n := len(book)
	for id, old := range book {
		if _, present := getNode(c, id); !present {
			var h []opsRenewal
			if e = tgLoad(tx, opsHistoryKey(id), &h); e != nil {
				return e
			}
			if e = persist.Save(tx, "operator/retired/"+identity.Random(), struct {
				ID      string
				Record  opsHost
				History []opsRenewal
			}{id, old, h}); e != nil {
				return e
			}
			if _, e = tx.Exec("DELETE FROM kv WHERE k=?", opsHistoryKey(id)); e != nil {
				return e
			}
			delete(book, id)
		}
	}
	if n != len(book) {
		return persist.Save(tx, opsHostKey, book)
	}
	return nil
}

func opsBillStatus(b hostBill, now time.Time) string {
	at, e := opsDue(b.Due, b.Zone)
	if e != nil {
		return "absent"
	}
	if !now.Before(at) {
		return "expired"
	}
	if !now.Before(at.AddDate(0, 0, -b.Warn)) {
		return "soon"
	}
	return "normal"
}
func opsBillConditions(book hostBook, st spec.State, reports map[string]*dispatchReport, now time.Time, next map[string]string) {
	for id, d := range reports {
		if strings.HasPrefix(id, "@") && d != nil && d.Warning {
			next["host-traffic/"+id] = fmt.Sprintf("商家池 %s 前置估算达到预警阈值 %d%% · %s", id, d.WarnThreshold, d.Start)
		}
	}
	for _, n := range st.Catalog.Nodes {
		v := book[n.ID]
		b := v.Bill
		label := n.Name
		if label == "" {
			label = n.ID
		}
		if d := reports[n.ID]; d != nil && d.Warning && !book.muted(n.ID, "traffic", now) {
			next["host-traffic/"+n.ID] = fmt.Sprintf("%s 主机流量达到预警阈值 %d%% · %s", label, d.WarnThreshold, d.Start)
		}
		if b.Provider == "" || b.MutedUntil > now.Unix() {
			continue
		}
		if b.Renewal {
			suffix := ""
			switch opsBillStatus(b, now) {
			case "soon":
				suffix = "即将到期"
			case "expired":
				suffix = "已到期"
			}
			if suffix != "" {
				next["renew/"+n.ID] = label + " · " + b.Provider + " " + suffix + " · " + b.Due + " " + b.Zone
			}
		}
		if d := reports[n.ID]; d != nil && d.Enabled && d.WarnThreshold == 0 && d.Reported && b.Traffic && d.Used >= d.Limit {
			next["host-traffic/"+n.ID] = label + " 主机流量达到提醒阈值 · " + d.Start
		}
	}
}
func (book hostBook) muted(id, kind string, now time.Time) bool {
	v, ok := book[id]
	if !ok || v.Bill.Provider == "" {
		return false
	}
	if v.Bill.MutedUntil > now.Unix() {
		return true
	}
	switch kind {
	case "connectivity":
		return !v.Bill.Connectivity
	case "renew":
		return !v.Bill.Renewal
	case "traffic":
		return !v.Bill.Traffic
	}
	return false
}
func opsCostTotals(book hostBook) map[string]map[string]int64 {
	sums := map[string]map[string]int64{}
	for _, r := range book {
		b := r.Bill
		if b.Provider == "" {
			continue
		}
		if sums[b.Currency] == nil {
			sums[b.Currency] = map[string]int64{}
		}
		sums[b.Currency][b.Cycle] += b.Cost
	}
	return sums
}

func opsRead(db persist.DB, c spec.Catalog, now time.Time) (any, error) {
	book, e := loadHostBook(db)
	if e != nil {
		return nil, e
	}
	type row struct {
		opsHost
		State string `json:"state"`
		Next  string `json:"next"`
	}
	out := map[string]row{}
	for _, n := range c.Nodes {
		v := book[n.ID]
		out[n.ID] = row{v, opsBillStatus(v.Bill, now), nextOpsDue(v)}
	}
	return map[string]any{"hosts": out, "costs": opsCostTotals(book)}, nil
}
func (s *Server) operatorHosts(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /notifications/hosts", func(r *http.Request) (any, error) {
		var out any
		e := s.db.Update(func(tx *sql.Tx) error {
			cur, err := current(tx)
			if err != nil {
				return err
			}
			if id := r.URL.Query().Get("id"); id != "" {
				if _, ok := getNode(cur.Catalog, id); !ok {
					return problem(404, "该主机不存在")
				}
				list := []opsRenewal{}
				if e := tgLoad(tx, opsHistoryKey(id), &list); e != nil {
					return e
				}
				slices.Reverse(list)
				out = map[string]any{"history": list}
				return nil
			}
			view, err := opsRead(tx, cur.Catalog, time.Now())
			if err != nil {
				return err
			}
			out = map[string]any{"catalog": cur.Revision, "book": view}
			return nil
		})
		return out, e
	})
	s.adminRoute(mux, "POST /notifications/hosts", func(r *http.Request) (any, error) {
		var c opsRequest
		if e := decode(r, &c); e != nil {
			return nil, e
		}
		if !noticeDispatch.TryLock() {
			return nil, problem(409, "正在投递，请稍后重试")
		}
		defer noticeDispatch.Unlock()
		var out opsHost
		err := s.db.Update(func(tx *sql.Tx) error { var e error; out, e = opsHostChange(tx, c, time.Now()); return e })
		return out, err
	})
}

// Existing channels remain responsible for retry and de-duplication. Suppress
// muted keys from both pending/recovery cursors as well as new alerts.
func (s *Server) filterHostAlerts(st spec.State, now time.Time, next map[string]string, states map[string]noticeState) error {
	book, e := loadHostBook(s.db)
	if e != nil || len(book) == 0 {
		return e
	}
	cfg, e := loadNoticeRules(s.db)
	if e != nil {
		return e
	}
	metric := map[string]string{}
	for _, v := range cfg.Rules {
		metric[v.ID] = v.Metric
	}
	allowed := map[string]bool{}
	affected := map[string]bool{}
	for _, r := range st.Plan.Routes {
		affected[r.ServiceID] = true
		if !book.muted(r.Entry, "traffic", now) {
			allowed[r.ServiceID] = true
		}
	}
	filter := func(key string, _ bool) bool {
		parts := strings.Split(key, "/")
		if len(parts) < 2 {
			return false
		}
		id, kind := parts[1], "standard"
		switch parts[0] {
		case "renew":
			kind = "renew"
		case "offline":
			kind = "connectivity"
		case "usage":
			return affected[id] && !allowed[id]
		case "rate", "meter", "paused", "host-traffic":
			kind = "traffic"
		case "rule":
			if len(parts) < 3 {
				return false
			}
			id = parts[2]
			switch metric[parts[1]] {
			case "offline":
				kind = "connectivity"
			case "tx", "rx", "bandwidth":
				kind = "traffic"
			}
		}
		return book.muted(id, kind, now)
	}
	for key := range next {
		if filter(key, false) {
			delete(next, key)
		}
	}
	return s.db.Update(func(tx *sql.Tx) error {
		return pruneNoticeLedger(tx, states, func(key string, delivered bool) bool {
			if strings.HasPrefix(key, "renew/") || strings.HasPrefix(key, "host-traffic/") {
				// An expired retry must not send a stale invoice after renewal.
				if next[key] == "" {
					return true
				}
				for _, v := range states {
					if v.Pending != nil && v.Pending.Open[key] != "" && v.Pending.Open[key] != next[key] {
						return true
					}
				}
			}
			return filter(key, delivered)
		})
	})
}
