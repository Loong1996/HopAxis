package control

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Browser-visible events are constructed from enums and numbers at the source.
// No URL, headers, arguments, remote identifiers or error text enter this ring.
type panelEvent struct {
	Seq      uint64 `json:"seq"`
	At       int64  `json:"at"`
	Level    string `json:"level"`
	Area     string `json:"area"`
	Code     int    `json:"status,omitempty"`
	MS       int64  `json:"ms,omitempty"`
	Heap     uint64 `json:"heap,omitempty"`
	Routines int    `json:"routines,omitempty"`
}
type panelJournal struct {
	mu          sync.Mutex
	seq         uint64
	lastFailure map[string]int64
	records     [2048]panelEvent
}
type panelFilter struct {
	Level string `json:"level"`
	Area  string `json:"area"`
	Code  int    `json:"status"`
	Since int64  `json:"since"`
	Until int64  `json:"until"`
}
type panelView struct {
	Through uint64       `json:"through"`
	Rows    []panelEvent `json:"rows"`
}

func (j *panelJournal) append(x panelEvent) {
	j.seq++
	x.Seq = j.seq
	j.records[(j.seq-1)%uint64(len(j.records))] = x
}
func init() {
	register(module{Run: func(ctx context.Context, s *Server) {
		timer := time.NewTicker(time.Minute)
		defer timer.Stop()
		for {
			rt := spec.SupportSnapshot("")
			s.journal.mu.Lock()
			s.journal.append(panelEvent{At: time.Now().Unix(), Area: "runtime", Level: "info", Heap: rt.Heap, Routines: rt.Routines})
			s.journal.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		}
	}})
}

// A broken store can cause many simultaneous scheduler failures. Keep a
// signal for each subsystem without evicting the entire diagnostic history.
func (j *panelJournal) failure(source string) {
	now := time.Now().Unix()
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.lastFailure == nil {
		j.lastFailure = map[string]int64{}
	}
	if now-j.lastFailure[source] < 60 {
		return
	}
	j.lastFailure[source] = now
	j.append(panelEvent{At: now, Area: source, Level: "error"})
}

func (j *panelJournal) record(area string, code int, elapsed time.Duration) {
	now := time.Now().Unix()
	j.mu.Lock()
	defer j.mu.Unlock()
	level := "info"
	switch {
	case code >= 500:
		level = "error"
	case code >= 400 || elapsed >= 3*time.Second:
		level = "warn"
	case area == "agent" || area == "refresh":
		return // frequent success traffic
	}
	j.append(panelEvent{At: now, Area: area, Code: code, Level: level, MS: elapsed.Milliseconds()})
}
func (j *panelJournal) read(f panelFilter, limit int) panelView {
	j.mu.Lock()
	defer j.mu.Unlock()
	v := panelView{Through: j.seq, Rows: []panelEvent{}}
	for i := j.seq; i > 0 && j.seq-i < uint64(len(j.records)) && len(v.Rows) < limit; i-- {
		row := j.records[(i-1)%uint64(len(j.records))]
		if row.Seq == 0 || f.Level != "" && row.Level != f.Level || f.Area != "" && row.Area != f.Area || f.Code != 0 && f.Code != row.Code || row.At < f.Since || f.Until > 0 && row.At > f.Until {
			continue
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}

type journalWriter struct {
	http.ResponseWriter
	code int
}

func (w *journalWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *journalWriter) WriteHeader(code int) {
	if w.code == 0 && code >= 200 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *journalWriter) Write(body []byte) (int, error) {
	if w.code == 0 {
		w.code = 200
	}
	return w.ResponseWriter.Write(body)
}

func (s *Server) withPanelJournal(next http.Handler, j *panelJournal) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, api := strings.CutPrefix(r.URL.Path, "/api/v2/")
		if !api {
			next.ServeHTTP(w, r)
			return
		}
		if path == "panel-logs" {
			next.ServeHTTP(w, r)
			return
		}
		section, _, _ := strings.Cut(path, "/")
		area := "panel"
		switch section {
		case "node":
			area = "agent"
		case "login", "logout":
			area = "auth"
		case "state", "management-traffic":
			area = "refresh"
		case "observe", "health-probes", "statusboard", "support-packs", "public-metrics":
			area = "monitor"
		case "plans", "history", "jobs", "nodes":
			area = "config"
		}
		started := time.Now()
		out := &journalWriter{ResponseWriter: w}
		next.ServeHTTP(out, r)
		if out.code == 0 {
			out.code = 200
		}
		j.record(area, out.code, time.Since(started))
	})
}
func (s *Server) panelLogs(r *http.Request) (any, error) {
	var req struct {
		panelFilter
		Action  string `json:"action"`
		Through uint64 `json:"through"`
		Confirm bool   `json:"confirm"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	j := &s.journal
	if r.URL.RawQuery != "" || !slices.Contains([]string{"", "info", "warn", "error"}, req.Level) ||
		!slices.Contains([]string{"", "runtime", "panel", "agent", "refresh", "auth", "monitor", "config", "calendar", "health", "publication"}, req.Area) ||
		req.Code != 0 && (req.Code < 100 || req.Code > 599) || req.Since < 0 || req.Until < 0 || req.Until > 0 && req.Until < req.Since {
		return nil, problem(422, "请核对日志筛选条件")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.sessions[browserHash(r, cookieName)]) {
		return nil, problem(401, "管理员登录已过期")
	}
	switch req.Action {
	case "list", "download":
		data := j.read(req.panelFilter, len(j.records))
		if req.Action == "download" {
			if e := audit(s.db, "admin", "panel_logs_export", fmt.Sprint(len(data.Rows))); e != nil {
				return nil, e
			}
		}
		return data, nil
	case "clear":
		if req.panelFilter != (panelFilter{}) || !req.Confirm || req.Through == 0 {
			return nil, problem(422, "请确认清理所选序号及之前的全部运行日志")
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		if req.Through > j.seq {
			return nil, problem(409, "日志已更新，请刷新")
		}
		if e := audit(s.db, "admin", "panel_logs_clear", fmt.Sprint(req.Through)); e != nil {
			return nil, e
		}
		for i, x := range j.records {
			if x.Seq <= req.Through {
				j.records[i] = panelEvent{}
			}
		}
		return map[string]bool{"ok": true}, nil
	}
	return nil, problem(400, "未知日志操作")
}
