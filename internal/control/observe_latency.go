package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"math"
	"net/http"
	"slices"
	"time"
)

const latencySchema = `
CREATE TABLE IF NOT EXISTS observe_latency(id TEXT PRIMARY KEY,service TEXT NOT NULL,entry TEXT NOT NULL,kind TEXT NOT NULL,signature TEXT NOT NULL,created INTEGER NOT NULL,body BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS observe_series ON observe_latency(service,entry,kind,signature,created);
CREATE TABLE IF NOT EXISTS observe_schedule(service TEXT NOT NULL,entry TEXT NOT NULL,kind TEXT NOT NULL,signature TEXT NOT NULL,minutes INTEGER NOT NULL,next INTEGER NOT NULL,reason TEXT NOT NULL DEFAULT '',PRIMARY KEY(service,entry,kind));
`

func init() {
	register(module{App: "observe", Schema: latencySchema, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				_ = s.runScheduled(now.UTC())
			}
		}
	}})
}

type latencySummary struct {
	Node     string         `json:"node"`
	Target   string         `json:"target"`
	Attempts int            `json:"attempts"`
	Received int            `json:"received"`
	Failures int            `json:"consecutive_failures"`
	Avg      float64        `json:"average_ms"`
	Alarm    bool           `json:"alarm"`
	P95      *float64       `json:"p95_ms,omitempty"`
	Jitter   *float64       `json:"jitter_ms,omitempty"`
	State    string         `json:"state"`
	Events   []latencyEvent `json:"events,omitempty"`
}
type latencyEvent struct {
	At    time.Time `json:"at"`
	State string    `json:"state"`
}
type latencyHistory struct {
	Minutes  int              `json:"minutes"`
	Reason   string           `json:"reason,omitempty"`
	Series   []probeSummary   `json:"series"`
	Segments []latencySummary `json:"segments"`
}

// Identity follows the committed path, not unrelated revisions of the catalog.
func routeFingerprint(r spec.Route, index map[string]spec.Listener) string {
	var path []spec.Listener
	for _, id := range r.ListenerIDs {
		path = append(path, index[id])
	}
	b, _ := json.Marshal([]any{r, path})
	return identity.Hash(string(b))
}
func routeSignature(cur snapshot, p probeInput) string {
	for _, r := range cur.Plan.Routes {
		if r.ServiceID == p.ServiceID && r.Entry == p.Entry {
			ids := map[string]spec.Listener{}
			for _, l := range cur.Plan.Listeners {
				ids[l.ID] = l
			}
			return routeFingerprint(r, ids)
		}
	}
	return ""
}
func (run *probeRun) saveLatency(tx *sql.Tx) error {
	s := run.Summary
	if s.Kind != "tcp" && s.Kind != "ping" {
		return nil
	}
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	_, e = tx.Exec("INSERT OR IGNORE INTO observe_latency VALUES(?,?,?,?,?,?,?)", s.ID, s.ServiceID, s.Entry, s.Kind, run.Fingerprint, s.Created.Unix(), b)
	if e != nil {
		return e
	}
	_, e = tx.Exec("DELETE FROM observe_latency WHERE created<? OR rowid IN (SELECT rowid FROM observe_latency ORDER BY rowid DESC LIMIT -1 OFFSET 12000)", s.Created.AddDate(0, 0, -7).Unix())
	return e
}
func (s *Server) scheduleProbe(r *http.Request) (any, error) {
	var req struct {
		probeInput
		Minutes  int   `json:"minutes"`
		Revision int64 `json:"revision"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Kind != "tcp" && req.Kind != "ping" || !slices.Contains([]int{0, 5, 15, 30, 60}, req.Minutes) {
		return nil, problem(400, "周期仅允许 5、15、30、60 分钟，0 停用")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil, s.db.Update(func(tx *sql.Tx) error {
		if req.Minutes == 0 {
			if _, e := tx.Exec("DELETE FROM observe_schedule WHERE service=? AND entry=? AND kind=?", req.ServiceID, req.Entry, req.Kind); e != nil {
				return e
			}
		} else {
			cur, e := current(tx)
			if e != nil {
				return e
			}
			if cur.Revision != req.Revision {
				return problem(409, "配置已更改，请刷新后重新确认")
			}
			run, e := makeRun(tx, cur, req.probeInput, time.Now().UTC())
			if e != nil {
				return e
			}
			var n int
			if e = tx.QueryRow("SELECT count(*) FROM observe_schedule WHERE NOT(service=? AND entry=? AND kind=?)", req.ServiceID, req.Entry, req.Kind).Scan(&n); e != nil {
				return e
			}
			if n >= 20 {
				return problem(409, "周期探测最多同时启用 20 项")
			}
			if _, e = tx.Exec("INSERT INTO observe_schedule VALUES(?,?,?,?,?,?,'') ON CONFLICT(service,entry,kind) DO UPDATE SET signature=excluded.signature,minutes=excluded.minutes,next=excluded.next,reason=''", req.ServiceID, req.Entry, req.Kind, run.Fingerprint, req.Minutes, time.Now().Unix()); e != nil {
				return e
			}
		}
		return audit(tx, "admin", "observe_schedule", fmt.Sprintf("%s/%s %s %d", req.ServiceID, req.Entry, req.Kind, req.Minutes))
	})
}

func (s *Server) runScheduled(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		var in probeInput
		var signature string
		var minutes int
		err := tx.QueryRow("SELECT service,entry,kind,signature,minutes FROM observe_schedule WHERE next<=? ORDER BY next,rowid LIMIT 1", now.Unix()).Scan(&in.ServiceID, &in.Entry, &in.Kind, &signature, &minutes)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if routeSignature(cur, in) != signature {
			if _, err = tx.Exec("DELETE FROM observe_schedule WHERE service=? AND entry=? AND kind=?", in.ServiceID, in.Entry, in.Kind); err != nil {
				return err
			}
			return audit(tx, "system", "observe_schedule_removed", in.ServiceID+"/"+in.Entry)
		}
		d, e := active(tx)
		if e != nil || d.Job.ID != "" {
			return e
		}
		prev, e := expireProbe(tx, now)
		if e != nil || len(prev.Commands) > 0 {
			return e
		}
		var n int
		if err = tx.QueryRow("SELECT count(*) FROM observe_tasks WHERE created>?", now.Unix()-10).Scan(&n); err != nil || n > 0 {
			return err
		}
		reason := ""
		run, e := makeRun(tx, cur, in, now)
		if e != nil {
			var f *fail
			if !errors.As(e, &f) {
				return e
			}
			reason = f.msg
		} else {
			if _, err = tx.Exec("DELETE FROM observe_tasks WHERE created<? OR rowid IN (SELECT rowid FROM observe_tasks ORDER BY rowid DESC LIMIT -1 OFFSET 299)", now.AddDate(0, 0, -7).Unix()); err != nil {
				return err
			}
			for _, step := range run.Summary.Steps {
				persist.Notify(tx, "task", step.Node)
			}
			if err = run.persist(tx); err != nil {
				return err
			}
		}
		_, err = tx.Exec("UPDATE observe_schedule SET next=?,reason=? WHERE service=? AND entry=? AND kind=?", now.Add(time.Duration(minutes)*time.Minute).Unix(), reason, in.ServiceID, in.Entry, in.Kind)
		return err
	})
}

func (s *Server) observeLatency(r *http.Request) (any, error) {
	q := r.URL.Query()
	in := probeInput{ServiceID: q.Get("service_id"), Entry: q.Get("entry"), Kind: q.Get("kind")}
	if in.Kind != "tcp" && in.Kind != "ping" {
		return nil, problem(400, "仅支持 Ping 或 TCPing 记录")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, e := current(s.db)
	if e != nil {
		return nil, e
	}
	return s.latencyData(cur, in, 288)
}
func (s *Server) latencyData(cur snapshot, in probeInput, limit int) (latencyHistory, error) {
	var h latencyHistory
	sig := routeSignature(cur, in)
	if sig == "" {
		return h, problem(404, "未找到该线路当前路径")
	}
	e := s.db.QueryRow("SELECT minutes,reason FROM observe_schedule WHERE service=? AND entry=? AND kind=? AND signature=?", in.ServiceID, in.Entry, in.Kind, sig).Scan(&h.Minutes, &h.Reason)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return h, e
	}
	rows, e := s.db.Query("SELECT body FROM observe_latency WHERE service=? AND entry=? AND kind=? AND signature=? AND created>=? ORDER BY created DESC LIMIT ?", in.ServiceID, in.Entry, in.Kind, sig, time.Now().AddDate(0, 0, -7).Unix(), limit)
	if e != nil {
		return h, e
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		var sample probeSummary
		if e = rows.Scan(&data); e != nil {
			return h, e
		}
		if e = json.Unmarshal(data, &sample); e != nil {
			return h, e
		}
		h.Series = append(h.Series, sample)
	}
	if e = rows.Err(); e != nil {
		return h, e
	}
	slices.Reverse(h.Series)
	h.summarize(time.Now())
	return h, nil
}
func (h *latencyHistory) summarize(now time.Time) {
	h.Segments = nil
	if len(h.Series) == 0 {
		return
	}
	grace := time.Duration(max(5, h.Minutes)*2+1) * time.Minute
	for i, step := range h.Series[0].Steps {
		s := latencySummary{Node: step.Node, Target: step.Target}
		var previous time.Time
		var averages []float64
		var delta float64
		pairs := 0
		for _, row := range h.Series {
			// Missing results and clock gaps break both trends. Never infer
			// recovery or a latency delta across an observation gap.
			var x spec.ProbeResult
			if i < len(row.Steps) && row.Steps[i].Node == s.Node && row.Steps[i].Target == s.Target {
				x = row.Steps[i].Result
			}
			continuous := !previous.IsZero() && row.Created.After(previous) && row.Created.Sub(previous) <= grace
			if !continuous {
				s.Failures = 0
			}
			s.Attempts += x.Attempts
			s.Received += x.Received
			s.Avg += float64(x.Received) * x.Average
			switch {
			case x.Received > 0:
				if continuous && (s.State == "ok" || s.State == "partial") {
					delta += math.Abs(x.Average - averages[len(averages)-1])
					pairs++
				}
				averages = append(averages, x.Average)
				if s.Failures >= 3 {
					s.Events = append(s.Events, latencyEvent{row.Created, "recovered"})
				}
				s.Failures = 0
				s.State = "ok"
				if x.Received < x.Attempts {
					s.State = "partial"
				}
			case x.Attempts == 3:
				s.State = "failed"
				s.Failures++
				if s.Failures == 3 {
					s.Events = append(s.Events, latencyEvent{row.Created, "alarm"})
				}
			default:
				s.Failures = 0
				s.State = "unknown"
			}
			previous = row.Created
		}
		if now.Sub(previous) > grace {
			s.State = "stale"
			s.Failures = 0
		}
		s.Alarm = s.Failures >= 3
		if s.Received > 0 {
			s.Avg /= float64(s.Received)
			slices.Sort(averages)
			s.P95 = &averages[(95*len(averages)-1)/100]
		}
		if pairs > 0 {
			s.Jitter = new(delta / float64(pairs))
		}
		h.Segments = append(h.Segments, s)
	}
}

// Only explicitly scheduled paths can generate unattended alerts.
func (s *Server) observeAlerts() (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	cur, e := current(s.db)
	if e != nil {
		return nil, e
	}
	rows, e := s.db.Query("SELECT service,entry,kind FROM observe_schedule LIMIT 20")
	if e != nil {
		return nil, e
	}
	var tasks []probeInput
	for rows.Next() {
		var p probeInput
		if e = rows.Scan(&p.ServiceID, &p.Entry, &p.Kind); e != nil {
			rows.Close()
			return nil, e
		}
		tasks = append(tasks, p)
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		return nil, e
	}
	rows.Close()
	for _, t := range tasks {
		if routeSignature(cur, t) == "" {
			continue
		}
		h, err := s.latencyData(cur, t, 3)
		if err != nil {
			return nil, err
		}
		if h.Minutes == 0 {
			continue
		}
		for _, st := range h.Segments {
			if st.Alarm {
				id := fmt.Sprintf("probe/%s/%s/%s/%s", t.ServiceID, t.Entry, t.Kind, st.Node)
				out[id] = fmt.Sprintf("线路 %s 经 %s 到 %s 的 %s 连续三轮探测均失败", t.ServiceID, st.Node, st.Target, t.Kind)
			}
		}
	}
	return out, nil
}
