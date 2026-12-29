package control

import (
	"database/sql"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The tracker contains only ongoing observations. Closed incidents live in
// a separate bounded archive so a quiet tick need not rewrite the archive.
type noticeTracker struct {
	CheckedAt time.Time
	Sequence  uint64
	Watches   map[string]noticeWatch
}

type noticeWatch struct {
	RuleID      string
	Since       time.Time
	NormalSince time.Time
	LastSample  time.Time `json:",omitzero"`
	SampleSince time.Time `json:",omitzero"`
	Event       *noticeIncident
}

type noticeIncident struct {
	ID        uint64     `json:"id"`
	RuleID    string     `json:"rule_id"`
	Name      string     `json:"name"`
	Node      string     `json:"node"`
	Metric    string     `json:"metric"`
	Threshold float64    `json:"threshold"`
	Value     float64    `json:"value"`
	Since     time.Time  `json:"since"`
	FiredAt   time.Time  `json:"fired_at"`
	Silenced  bool       `json:"silenced"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	Reason    string     `json:"reason,omitempty"`
}

func loadNoticeTracker(db persist.DB) (noticeTracker, error) {
	var t noticeTracker
	err := loadNoticeValue(db, noticeTrackerKey, &t)
	return t, err
}

// Use a stable snapshot and the validated node ID. Never include the node's
// addresses, free-form diagnostics, interface names or delivery credentials.
func (ev noticeIncident) message() string {
	condition := noticeMetrics[ev.Metric]
	if ev.Metric != "offline" {
		unit := "%"
		if ev.Metric == "rx" || ev.Metric == "tx" || ev.Metric == "bandwidth" {
			unit = " Mbit/s"
		}
		condition += fmt.Sprintf(" ≥ %g%s", ev.Threshold, unit)
	}
	return fmt.Sprintf("%s · %s · %s", ev.Name, ev.Node, condition)
}

// A missing sample interrupts a pending window, but cannot prove recovery.
func (r noticeRule) reading(n spec.NodeStatus, now time.Time) (value float64, breached, valid bool) {
	if r.Metric == "offline" {
		if n.LastSeen == nil {
			return 0, false, false
		}
		if !n.Online {
			return 1, true, true
		}
		return 0, false, true
	}
	if !n.Online {
		return 0, false, false
	}
	switch r.Metric {
	case "rx", "tx", "bandwidth":
		if n.MeterError != "" {
			return 0, false, false
		}
		if r.Metric != "tx" {
			value += float64(n.RXRate)
		}
		if r.Metric != "rx" {
			value += float64(n.TXRate)
		}
		value = value * 8 / 1e6
	default:
		res := n.Resources
		if res == nil || res.SampledAt.After(now) || now.Sub(res.SampledAt) >= 3*time.Minute {
			return 0, false, false
		}
		var p *float64
		switch r.Metric {
		case "cpu":
			p = res.CPU
		case "memory":
			p = res.Memory
		case "disk":
			p = res.Disk
		}
		if p == nil || !(*p >= 0 && *p <= 100) {
			return 0, false, false
		}
		value = *p
	}
	return value, value >= r.Threshold, true
}

// For host usage, the controller clock and distinct samples must both cover
// the requested window. A delayed or cached reading alone cannot prove it.
// Offline status is measured by the controller, even without new heartbeats.
func (w *noticeWatch) elapsed(start *time.Time, now time.Time, seconds int) bool {
	if start.IsZero() || (!w.LastSample.IsZero() && w.SampleSince.IsZero()) {
		*start = now
		w.SampleSince = w.LastSample
	}
	window := time.Duration(seconds) * time.Second
	return now.Sub(*start) >= window && (w.LastSample.IsZero() || w.LastSample.Sub(w.SampleSince) >= window)
}

func (t *noticeTracker) observe(w noticeWatch, r noticeRule, n spec.NodeStatus, now time.Time) (noticeWatch, bool) {
	value, breach, valid := r.reading(n, now)
	if now.Before(t.CheckedAt) || now.Sub(t.CheckedAt) > 90*time.Second {
		// Time spent with the controller stopped does not count as evidence.
		w.NormalSince = time.Time{}
		w.LastSample, w.SampleSince = time.Time{}, time.Time{}
		if w.Event == nil {
			w.Since = time.Time{}
		}
	}
	if valid && (r.Metric == "cpu" || r.Metric == "memory" || r.Metric == "disk") {
		at := n.Resources.SampledAt
		switch {
		case at.Equal(w.LastSample):
			return w, false
		case at.Before(w.LastSample):
			valid = false
		default:
			w.LastSample = at
		}
	}
	if w.Event == nil {
		if !valid || !breach {
			return noticeWatch{}, false
		}
		w.RuleID = r.ID
		if w.elapsed(&w.Since, now, r.Duration) {
			t.Sequence++
			w.SampleSince = time.Time{}
			w.Event = &noticeIncident{ID: t.Sequence, RuleID: r.ID, Name: r.Name, Node: n.ID, Metric: r.Metric,
				Threshold: r.Threshold, Value: value, Since: w.Since, FiredAt: now, Silenced: r.silenced(now)}
		}
		return w, false
	}
	if !valid || breach {
		w.NormalSince, w.SampleSince = time.Time{}, time.Time{}
		return w, false
	}
	recovered := w.elapsed(&w.NormalSince, now, r.Recovery)
	return w, recovered
}

type noticeMute map[string]bool

// Keys used by noticeCondition. Bandwidth has no built-in equivalent.
var noticeLegacyPrefixes = map[string]string{
	"cpu": "CPU/", "memory": "内存/", "disk": "磁盘/", "offline": "offline/",
}

// Preserve an already delivered open cursor while muted. An incident which
// began and ended entirely during silence must not produce a lone recovery.
func (m noticeMute) visible(next, open map[string]string) map[string]string {
	if len(m) == 0 {
		return next
	}
	out := maps.Clone(next)
	for key := range m {
		if _, seen := open[key]; !seen {
			delete(out, key)
		}
	}
	return out
}

// A failed batch is a snapshot, not a queue of independent sends. Prune
// canceled changes from both sides of the diff and preserve its original
// daily report, even when the retry will happen on another day.
func pruneNoticeLedger(tx *sql.Tx, states map[string]noticeState, discard func(string, bool) bool) error {
	dirty := false
	for kind, st := range states {
		p := st.Pending
		changed := false
		for key := range st.Open {
			if discard(key, p == nil || p.Open[key] != "") {
				delete(st.Open, key)
				changed = true
			}
		}
		if p != nil {
			for key := range p.Open {
				if discard(key, st.Open[key] != "") {
					delete(p.Open, key)
					changed = true
				}
			}
			if changed {
				summary := ""
				if p.Day != st.Day {
					summary, _, _ = strings.Cut(p.Message, "\n")
				}
				st.Pending = noticeDiff(st.Open, p.Open, p.Day, summary)
				if st.Pending == nil {
					st.Error = ""
				}
			}
		}
		if changed {
			states[kind] = st
			dirty = true
		}
	}
	if dirty {
		return persist.Save(tx, "notification-state", noticeLedger{Channels: states})
	}
	return nil
}

func reconcileNoticeRule(tx *sql.Tx, r noticeRule, end string, now time.Time) error {
	if end == "" && !r.silenced(now) && r.NotifyRecovery {
		return nil
	}
	t, err := loadNoticeTracker(tx)
	if err != nil {
		return err
	}
	if end != "" {
		var closed []noticeIncident
		for key, w := range t.Watches {
			if w.RuleID != r.ID {
				continue
			}
			if w.Event != nil {
				closed = append(closed, w.Event.finish(now, end))
			}
			delete(t.Watches, key)
		}
		if err := t.save(tx, closed); err != nil {
			return err
		}
	}
	c, err := loadNotices(tx)
	if err != nil {
		return err
	}
	states, err := loadNoticeLedger(tx, c)
	if err != nil {
		return err
	}
	prefix := "rule/" + r.ID + "/"
	return pruneNoticeLedger(tx, states, func(key string, delivered bool) bool {
		if !strings.HasPrefix(key, prefix) {
			return false
		}
		return end != "" || t.Watches[key].Event == nil || (r.silenced(now) && !delivered)
	})
}

// Called under noticeDispatch before any delivery attempt. Rule history is
// committed once for all channels, independently of successes and retries.
func (s *Server) evaluateNoticeRules(st spec.State, now time.Time, next map[string]string, states map[string]noticeState) (noticeMute, error) {
	cfg, err := loadNoticeRules(s.db)
	if err != nil || !cfg.active() {
		return nil, err
	}
	t, err := loadNoticeTracker(s.db)
	if err != nil {
		return nil, err
	}
	muted, drop := noticeMute{}, map[string]bool{}
	enrolled := make(map[string]bool, len(st.Nodes))
	for _, n := range st.Nodes {
		enrolled[n.ID] = n.Enrolled
	}
	var closed []noticeIncident
	watches := map[string]noticeWatch{}
	for _, r := range cfg.Rules {
		if !r.Enabled {
			continue
		}
		legacy := noticeLegacyPrefixes[r.Metric]
		for _, n := range st.Nodes {
			if !n.Enrolled || !r.matches(n.ID) {
				continue
			}
			// Suppress only this host's corresponding built-in condition.
			if legacy != "" {
				oldKey := legacy + n.ID
				delete(next, oldKey)
				drop[oldKey] = true
			}
			key := "rule/" + r.ID + "/" + n.ID
			w, recovered := t.observe(t.Watches[key], r, n, now)
			delete(t.Watches, key)
			if recovered {
				closed = append(closed, w.Event.finish(now, "recovered"))
				if r.silenced(now) || !r.NotifyRecovery {
					drop[key] = true
				}
				continue
			}
			if w.Since.IsZero() {
				continue
			}
			watches[key] = w
			if w.Event != nil {
				next[key] = w.Event.message()
				if r.silenced(now) {
					muted[key] = true
				}
			}
		}
	}
	// A removed or unregistered node is not evidence of a healthy reading.
	for key, w := range t.Watches {
		if w.Event != nil {
			closed = append(closed, w.Event.finish(now, "removed"))
		}
		drop[key] = true
	}
	t.Watches = watches
	t.CheckedAt = now
	err = s.db.Update(func(tx *sql.Tx) error {
		if st.Revision != 0 {
			var revision int64
			if err := tx.QueryRow("SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&revision); err != nil {
				return err
			}
			if revision != st.Revision {
				return problem(409, "节点配置已变更，等待下次告警检查")
			}
		}
		if err := t.save(tx, closed); err != nil {
			return err
		}
		return pruneNoticeLedger(tx, states, func(key string, delivered bool) bool {
			// A failed recovery has already left the tracker. Remove it as
			// well if the node disappears before the channel retries.
			if rule, ok := strings.CutPrefix(key, "rule/"); ok {
				_, id, _ := strings.Cut(rule, "/")
				if !enrolled[id] {
					return true
				}
			}
			return drop[key] || (muted[key] && !delivered)
		})
	})
	return muted, err
}
