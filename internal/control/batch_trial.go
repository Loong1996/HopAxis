package control

import (
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A confirmation releases exactly one reviewed ID. No receipt supplied by a
// browser is trusted. The operation and its test references survive restart.
type batchTrial struct {
	// A confirmed later row republishes all listeners on the same entries.
	// This exact generation can advance without changing the tested route.
	LastApplied int64        `json:"last_applied,omitempty"`
	Service     string       `json:"service"`
	Phase       string       `json:"phase"`
	Approved    string       `json:"approved,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	Until       time.Time    `json:"until"`
	Checks      []trialCheck `json:"checks,omitempty"`
}
type trialCheck struct {
	Entry      string `json:"entry"`
	Generation int64  `json:"generation"`
	Probe      string `json:"probe,omitempty"`
	Passed     bool   `json:"passed"`
}

func (s *Server) confirmTrial(r *http.Request) (any, error) {
	var in struct {
		Version int64  `json:"version"`
		Service string `json:"service"`
		Action  string `json:"action"`
	}
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out batchDetail
	err := s.db.Update(func(tx *sql.Tx) error {
		entries, e := loadBatchIndex(tx)
		if e != nil {
			return e
		}
		if !entries.active() || entries[0].ID != r.PathValue("id") || entries[0].Version != in.Version || entries[0].Trial == nil {
			return problem(409, "任务已更新，请重新核对")
		}
		rows, e := entries[0].records(tx)
		if e != nil {
			return e
		}
		tr := entries[0].Trial
		switch {
		case in.Action == "test" && tr.Phase == "blocked" && rows[0].State == "succeeded" && in.Service == tr.Service:
			tr.begin()
		case in.Action == "next" && tr.Phase == "confirm" && in.Service != "":
			j := slices.IndexFunc(rows, func(row batchRecord) bool { return row.State == "queued" })
			if j < 1 || rows[j].Service.ID != in.Service {
				return problem(409, "请确认下一条待执行的线路")
			}
			tr.Approved = in.Service
			tr.Phase = "deploy"
			tr.Reason = ""
		default:
			return problem(409, "尚未核验全部入口或正在执行")
		}
		if e = entries.finish(tx); e != nil {
			return e
		}
		out = entries[0].detail(rows)
		return audit(tx, "admin", "batch_trial_"+in.Action, out.ID+"/"+in.Service)
	})
	return out, err
}
func (tr *batchTrial) begin() {
	tr.Phase = "checking"
	tr.Approved = ""
	tr.Checks = nil
	tr.LastApplied = 0
	tr.Reason = ""
	tr.Until = time.Now().UTC().Add(5 * time.Minute)
}
func (tr *batchTrial) block(reason string) {
	tr.Phase = "blocked"
	tr.Reason = reason
	tr.Approved = ""
}

// Compare the applied generation and entry listener with the actual
// assignment, including every member expanded by the current template.
func (tr *batchTrial) entries(tx *sql.Tx, cur snapshot, first batchRecord) error {
	v, ok := meteredService(cur.Catalog, tr.Service)
	if !ok || !reflect.DeepEqual(v, first.Service) || first.Endpoints != batchEndpoints(cur.Plan, v.ID) {
		return problem(409, "试跑规则、目标、端口或路径已变化，请停止并重新预览")
	}
	paths := batchRoutes(cur.Plan, v.ID)
	tpl := selfTemplateByID(cur.Catalog, v.TemplateID)
	if len(paths) == 0 || len(tpl.Paths) != len(paths) || len(tr.Checks) > 0 && len(paths) != len(tr.Checks) {
		return problem(409, "入口成员已变化或未全部下发")
	}
	listeners := map[string]spec.Listener{}
	for _, l := range cur.Plan.Listeners {
		if l.ServiceID == v.ID && l.Role == "entry" {
			listeners[l.NodeID] = l
		}
	}
	checked := make([]trialCheck, len(paths))
	for i, path := range paths {
		l, exists := listeners[path.Entry]
		st, e := status(tx, path.Entry)
		if e != nil {
			return e
		}
		a, _, e := heartbeatAssignment(tx, path.Entry, -1)
		if e != nil {
			return e
		}
		if !exists || !slices.Contains(path.ListenerIDs, l.ID) || !st.Online || st.Diverged || st.Error != "" || !dnsApplied(l, a, st) || dnsPaused(v, st, time.Now()) {
			return problem(409, "入口 "+path.Entry+" 未取得当前运行回执、离线或已暂停")
		}
		delete(listeners, path.Entry)
		checked[i] = trialCheck{Entry: path.Entry, Generation: a.Generation}
		if len(tr.Checks) > 0 && (tr.Checks[i].Entry != path.Entry || tr.Checks[i].Generation != a.Generation && tr.LastApplied != a.Generation) {
			return problem(409, "入口运行版本已变化，须重新自测")
		}
	}
	if len(tr.Checks) == 0 {
		tr.Checks = checked
	}
	return nil
}

// Reuse the authorized direct TCP test and the controller-wide interval,
// retention and single-active-probe rules of observeStart. No target address
// or credential is accepted by this endpoint.
func (tr *batchTrial) verify(tx *sql.Tx, cur snapshot, now time.Time) error {
	if !now.Before(tr.Until) {
		return problem(409, "自测超时，请核对入口后重新自测")
	}
	running, e := expireProbe(tx, now)
	if e != nil {
		return e
	}
	for i := range tr.Checks {
		c := &tr.Checks[i]
		if c.Passed {
			continue
		}
		if c.Probe != "" {
			runs, e := list[probeRun](tx, "SELECT body FROM observe_tasks ORDER BY created DESC LIMIT 30")
			if e != nil {
				return e
			}
			j := slices.IndexFunc(runs, func(r probeRun) bool { return r.Summary.ID == c.Probe })
			if j < 0 {
				return problem(409, "自测回执已失效")
			}
			run := runs[j].Summary
			if run.Entry != c.Entry || run.Kind != "tcp" || run.ServiceID != tr.Service || run.Revision != cur.Revision {
				return problem(409, "自测批次与当前线路不匹配")
			}
			if !run.Finished {
				return nil
			}
			if len(run.Steps) != 1 || run.Steps[0].Node != c.Entry || run.Steps[0].Result.Status != "done" || run.Steps[0].Result.Received <= 0 || run.Steps[0].Result.Error != "" {
				return problem(409, "入口 "+c.Entry+" TCP 自测未通过，请核对后重试")
			}
			c.Passed = true
			continue
		}
		if len(running.Commands) > 0 {
			return nil
		}
		var n int
		if e = tx.QueryRow("SELECT count(*) FROM observe_tasks WHERE created>?", now.Unix()-10).Scan(&n); e != nil || n != 0 {
			return e
		}
		run, e := makeRun(tx, cur, probeInput{ServiceID: tr.Service, Entry: c.Entry, Kind: "tcp"}, now)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM observe_tasks WHERE created<? OR rowid IN (SELECT rowid FROM observe_tasks ORDER BY created DESC LIMIT -1 OFFSET 299)", now.AddDate(0, 0, -7).Unix()); e != nil {
			return e
		}
		if e = run.persist(tx); e != nil {
			return e
		}
		c.Probe = run.Summary.ID
		persist.Notify(tx, "task", c.Entry)
		return audit(tx, "admin", "batch_trial_tcp", tr.Service+"/"+c.Entry+"/"+c.Probe)
	}
	tr.Phase = "confirm"
	tr.Until = now.Add(10 * time.Minute)
	return nil
}

func (s *Server) trialStep(tx *sql.Tx, entries batchIndex) error {
	b := entries[0]
	tr := b.Trial
	if tr.Phase == "blocked" || tr.Phase == "confirm" {
		return nil
	}
	d, e := active(tx)
	if e != nil {
		return e
	}
	part := slices.IndexFunc(b.Parts, batchPart.pending)
	if part < 0 {
		return errors.New("找不到试跑待处理分块")
	}
	rows, e := b.part(tx, part)
	if e != nil {
		return e
	}
	first := rows[0]
	if part != 0 {
		head, err := b.part(tx, 0)
		if err != nil {
			return err
		}
		first = head[0]
	}
	save := func() error {
		if e := entries[0].savePart(tx, part, rows); e != nil {
			return e
		}
		return entries.finish(tx)
	}
	for i := range rows {
		row := &rows[i]
		if row.State != "applying" && row.State != "rolling_back" {
			continue
		}
		changed, e := row.reconcile(tx, b.actor())
		if e != nil || !changed {
			return e
		}
		if row.State == "succeeded" || row.State == "failed" || row.State == "cancelled" {
			tr.Phase = "confirm"
			if part == 0 && i == 0 {
				if row.State != "succeeded" {
					tr.block("试跑下发未成功，请停止剩余项并重新预览")
				} else {
					tr.begin()
				}
			} else if row.State == "succeeded" {
				tr.LastApplied = 2 * row.Revision
			} else {
				tr.Reason = "上一条未生效，已暂停。核对后可逐条继续或停止剩余项。"
			}
		}
		return save()
	}
	if d.Job.ID != "" {
		return nil
	}
	if !s.appEnabled("observe") {
		tr.block("监控自测未启用")
		return entries.finish(tx)
	}
	if first.State == "succeeded" {
		before := memberHash(tr)
		cur, e := current(tx)
		if e != nil {
			return e
		}
		now := time.Now().UTC()
		e = tr.entries(tx, cur, first)
		if e == nil && tr.Phase == "checking" {
			e = tr.verify(tx, cur, now)
		}
		if e != nil {
			var f *fail
			if !errors.As(e, &f) {
				return e
			}
			tr.block(f.msg)
		}
		if before != memberHash(tr) {
			return entries.finish(tx)
		}
		if tr.Phase != "deploy" {
			return nil
		}
		if !now.Before(tr.Until) || len(tr.Checks) == 0 || slices.ContainsFunc(tr.Checks, func(c trialCheck) bool { return !c.Passed }) {
			tr.block("自测已过期或不完整，请重新核验所有入口")
			return entries.finish(tx)
		}
	}
	i := slices.IndexFunc(rows, func(row batchRecord) bool { return row.State == "queued" })
	if i < 0 || rows[i].Service.ID != tr.Approved || (part > 0 || i > 0) && first.State != "succeeded" {
		return errors.New("试跑审批与待下发线路不匹配")
	}
	if e = dispatchBatch(tx, b, rows[i:i+1]); e != nil {
		return e
	}
	tr.Approved = ""
	if rows[i].State != "applying" && rows[i].State != "rolling_back" {
		if part == 0 && i == 0 {
			tr.block("试跑未能下发，请停止剩余项并重新预览")
		} else {
			tr.Phase = "confirm"
			tr.Reason = "上一条未下发，请核对结果后继续"
		}
	}
	return save()
}

// Older schedulers cannot enforce a confirmation gate between two rows.
func guardBatchRollback(db persist.DB) error {
	list, e := loadBatchIndex(db)
	if e != nil {
		return e
	}
	if list.active() && list[0].Trial != nil {
		return problem(409, "旧版不支持入口试跑，请等待任务结束或停止剩余项")
	}
	var ready []string
	if e = tgLoad(db, selfReady, &ready); e != nil {
		return e
	}
	if len(ready) > 0 {
		return problem(409, "请先完成或取消客户后台任务，旧版无法继续处理")
	}
	return nil
}
