package control

import (
	"database/sql"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const hostMatrixKey = "operator/connectivity-v1"
const hostJournalKey = "operator/connectivity-log-v1"

type hostPolicy struct {
	Muted bool `json:"muted"`
	// Missing channels inherit the enabled offline/recovery pair.
	Channels map[string]string `json:"channels"`
}
type hostMatrix struct {
	Revision int64                 `json:"revision"`
	Hosts    map[string]hostPolicy `json:"hosts"`
}
type hostTransition struct {
	At     int64  `json:"at"`
	ID     string `json:"id"`
	Online bool   `json:"online"`
}
type hostJournal struct {
	Last   map[string]bool
	Events []hostTransition
}

// Store state transitions independently of delivery, rule duration, billing
// reminders and failover. Never treat removal or first enrollment as recovery.
func recordHostTransitions(tx *sql.Tx, nodes []spec.NodeStatus, now time.Time) error {
	var j hostJournal
	if e := tgLoad(tx, hostJournalKey, &j); e != nil {
		return e
	}
	next := map[string]bool{}
	for _, n := range nodes {
		if !n.Enrolled || n.LastSeen == nil {
			continue
		}
		next[n.ID] = n.Online
		if prev, ok := j.Last[n.ID]; prev && prev == n.Online || !ok && n.Online {
			continue
		}
		j.Events = append(j.Events, hostTransition{now.Unix(), n.ID, n.Online})
	}
	if maps.Equal(j.Last, next) {
		return nil
	}
	j.Last = next
	if len(j.Events) > 1000 {
		j.Events = j.Events[len(j.Events)-1000:]
	}
	return persist.Save(tx, hostJournalKey, j)
}
func (s *Server) trackHostTransitions() error {
	return s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		nodes, e := stateNodes(tx, cur.Catalog.Nodes)
		if e != nil {
			return e
		}
		return recordHostTransitions(tx, nodes, time.Now())
	})
}
func readHostMatrix(db persist.DB) (hostMatrix, error) {
	m := hostMatrix{Revision: 1, Hosts: map[string]hostPolicy{}}
	e := tgLoad(db, hostMatrixKey, &m)
	return m, e
}

func offlineKeys(db persist.DB) (func(string) string, error) {
	rules, e := loadNoticeRules(db)
	if e != nil {
		return nil, e
	}
	offline := map[string]bool{}
	for _, rule := range rules.Rules {
		offline[rule.ID] = rule.Metric == "offline"
	}
	return func(key string) string {
		if id, ok := strings.CutPrefix(key, "offline/"); ok {
			return id
		}
		if rest, ok := strings.CutPrefix(key, "rule/"); ok {
			rule, id, _ := strings.Cut(rest, "/")
			if offline[rule] {
				return id
			}
		}
		return ""
	}, nil
}

// Suppress both halves of a muted incident, including retries. A down-only
// channel retains its open cursor until recovery so an ongoing alert does
// not repeat. Pending power warnings keep their separate confirmation path.
func (m hostMatrix) suppress(tx *sql.Tx, states map[string]noticeState, next map[string]string) (map[string]noticeMute, error) {
	if len(m.Hosts) == 0 {
		return nil, nil
	}
	host, e := offlineKeys(tx)
	if e != nil {
		return nil, e
	}
	modes := func(channel, key string) string {
		p := m.Hosts[host(key)]
		if p.Muted {
			return "off"
		}
		return p.Channels[channel]
	}
	masks := map[string]noticeMute{}
	changed := false
	for channel, v := range states {
		dirty := false
		for k := range v.Open {
			mode := modes(channel, k)
			if mode == "off" || mode == "down" && (next != nil && next[k] == "" || v.Pending != nil && v.Pending.Open[k] == "") {
				delete(v.Open, k)
				dirty = true
			}
		}
		if b := v.Pending; b != nil {
			for k := range b.Open {
				if modes(channel, k) == "off" {
					delete(b.Open, k)
					dirty = true
				}
			}
			if dirty && len(b.PowerKeys) == 0 {
				summary := ""
				if b.Day != v.Day {
					summary, _, _ = strings.Cut(b.Message, "\n")
				}
				v.Pending = noticeDiff(v.Open, b.Open, b.Day, summary)
				if v.Pending == nil {
					v.Error = ""
				}
			}
		}
		if dirty {
			states[channel] = v
			changed = true
		}
	}
	for k := range next {
		if _, ok := m.Hosts[host(k)]; !ok {
			continue
		}
		for ch := range noticeNames {
			if modes(ch, k) == "off" {
				if masks[ch] == nil {
					masks[ch] = noticeMute{}
				}
				masks[ch][k] = true
			}
		}
	}
	if changed {
		e = persist.Save(tx, "notification-state", noticeLedger{Channels: states})
	}
	return masks, e
}
func (s *Server) hostDeliveryMasks(st spec.State, now time.Time, next map[string]string, states map[string]noticeState) (map[string]noticeMute, error) {
	var masks map[string]noticeMute
	err := s.db.Update(func(tx *sql.Tx) error {
		if e := recordHostTransitions(tx, st.Nodes, now); e != nil {
			return e
		}
		m, e := readHostMatrix(tx)
		if e != nil {
			return e
		}
		masks, e = m.suppress(tx, states, next)
		return e
	})
	return masks, err
}
func (s *Server) hostNotifications(r *http.Request) (any, error) {
	var in struct {
		ID       string     `json:"id"`
		Revision int64      `json:"revision"`
		Policy   hostPolicy `json:"policy"`
	}
	if r.Method == http.MethodPost {
		if e := decode(r, &in); e != nil {
			return nil, e
		}
		if in.Policy.Channels == nil {
			return nil, problem(422, "需要完整的通知设置")
		}
		for ch, mode := range in.Policy.Channels {
			if noticeNames[ch] == "" || !slices.Contains([]string{"off", "down"}, mode) {
				return nil, problem(422, "未知的通知渠道或状态")
			}
		}
		if !noticeDispatch.TryLock() {
			return nil, problem(409, "通知正在发送，请稍后重试")
		}
		defer noticeDispatch.Unlock()
	}
	var out any
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		m, e := readHostMatrix(tx)
		if e != nil {
			return e
		}
		c, e := loadNotices(tx)
		if e != nil {
			return e
		}
		if r.Method == http.MethodPost {
			if _, ok := getNode(cur.Catalog, in.ID); !ok {
				return problem(404, "主机不存在")
			}
			if in.Revision != m.Revision {
				return problem(409, "通知设置已变化，请重新打开")
			}
			m.Revision++
			if in.Policy.Muted || len(in.Policy.Channels) > 0 {
				m.Hosts[in.ID] = in.Policy
			} else {
				delete(m.Hosts, in.ID)
			}
			if e = persist.Save(tx, hostMatrixKey, m); e != nil {
				return e
			}
			states, e := loadNoticeLedger(tx, c)
			if e != nil {
				return e
			}
			if _, e = m.suppress(tx, states, nil); e != nil {
				return e
			}
			if e = audit(tx, "admin", "hosts.connectivity", in.ID); e != nil {
				return e
			}
		}
		book, e := loadHostBook(tx)
		if e != nil {
			return e
		}
		gates := map[string]bool{}
		for _, n := range cur.Catalog.Nodes {
			gates[n.ID] = book.muted(n.ID, "connectivity", time.Now())
		}
		enabled := map[string]bool{}
		for ch := range noticeNames {
			enabled[ch] = c.find(ch).Enabled
		}
		var j hostJournal
		if e = tgLoad(tx, hostJournalKey, &j); e != nil {
			return e
		}
		out = map[string]any{"matrix": m, "channels": noticeNames, "enabled": enabled, "bill_mutes": gates, "history": j.Events}
		return nil
	})
	return out, err
}
func init() {
	register(module{App: "notifications", Routes: func(s *Server, mux *http.ServeMux) {
		for _, method := range []string{"GET", "POST"} {
			s.adminRoute(mux, method+" /hosts/notifications", s.hostNotifications)
		}
	}})
}
