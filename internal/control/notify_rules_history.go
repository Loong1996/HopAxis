package control

import (
	"cmp"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func (ev noticeIncident) finish(now time.Time, reason string) noticeIncident {
	ev.EndedAt = &now
	ev.Reason = reason
	return ev
}

func (t noticeTracker) save(tx *sql.Tx, closed []noticeIncident) error {
	if len(closed) > 0 {
		var history []noticeIncident
		if err := loadNoticeValue(tx, noticeHistoryKey, &history); err != nil {
			return err
		}
		// Simultaneous closures can originate from a map (rule deletion).
		slices.SortFunc(closed, func(a, b noticeIncident) int { return cmp.Compare(a.ID, b.ID) })
		history = append(history, closed...)
		if len(history) > noticeHistoryLimit {
			history = history[len(history)-noticeHistoryLimit:]
		}
		if err := persist.Save(tx, noticeHistoryKey, history); err != nil {
			return err
		}
	}
	return persist.Save(tx, noticeTrackerKey, t)
}

type noticeHistoryPage struct {
	Items []noticeIncident `json:"items"`
	Page  int              `json:"page"`
	Size  int              `json:"size"`
	Total int              `json:"total"`
	Open  int              `json:"open"`
}

func (s *Server) noticeHistory(r *http.Request) (any, error) {
	q := r.URL.Query()
	out := noticeHistoryPage{Items: []noticeIncident{}, Page: 1, Size: 20}
	if q.Has("page") {
		out.Page, _ = strconv.Atoi(q.Get("page"))
	}
	if q.Has("size") {
		out.Size, _ = strconv.Atoi(q.Get("size"))
	}
	filter, id := q.Get("status"), q.Get("rule_id")
	if out.Page < 1 || out.Page > 1000000 || out.Size < 1 || out.Size > 100 || (filter != "" && filter != "open" && filter != "closed") {
		return nil, problem(422, "页码、每页条数或告警状态无效")
	}
	var entries []noticeIncident
	err := s.db.Update(func(tx *sql.Tx) error {
		if filter != "open" {
			if err := loadNoticeValue(tx, noticeHistoryKey, &entries); err != nil {
				return err
			}
		}
		t, err := loadNoticeTracker(tx)
		if err != nil {
			return err
		}
		for _, w := range t.Watches {
			if w.Event == nil || (id != "" && w.RuleID != id) {
				continue
			}
			out.Open++
			if filter != "closed" {
				entries = append(entries, *w.Event)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if id != "" {
		entries = slices.DeleteFunc(entries, func(ev noticeIncident) bool { return ev.RuleID != id })
	}
	slices.SortFunc(entries, func(a, b noticeIncident) int { return cmp.Compare(b.ID, a.ID) })
	out.Total = len(entries)
	out.Page = min(out.Page, max(1, (out.Total+out.Size-1)/out.Size))
	start := (out.Page - 1) * out.Size
	out.Items = append(out.Items, entries[start:min(start+out.Size, len(entries))]...)
	return out, nil
}

func (s *Server) deleteNoticeIncident(id uint64) error {
	if !noticeDispatch.TryLock() {
		return problem(409, "通知正在发送，请稍后再试")
	}
	defer noticeDispatch.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		var history []noticeIncident
		if err := loadNoticeValue(tx, noticeHistoryKey, &history); err != nil {
			return err
		}
		i := slices.IndexFunc(history, func(ev noticeIncident) bool { return ev.ID == id })
		if i < 0 {
			return problem(404, "找不到记录或告警尚未结束")
		}
		if err := persist.Save(tx, noticeHistoryKey, slices.Delete(history, i, i+1)); err != nil {
			return err
		}
		return audit(tx, "admin", "notifications.history.delete", strconv.FormatUint(id, 10))
	})
}
