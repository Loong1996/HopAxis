package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type batchTicket struct {
	Kernels                        kernelApproval
	ID, Operation, Digest, Session string
	Revision                       int64
	Run                            int
	Expires                        time.Time
	Items                          []batchRecord
}

type batchImpact struct {
	batchItem
	Routes  []spec.Route `json:"routes,omitempty"`
	Changes []string     `json:"changes,omitempty"`
}

type batchPreview struct {
	Requirements []spec.KernelRequirement `json:"kernel_requirements,omitempty"`
	Ticket       string                   `json:"ticket"`
	Expires      time.Time                `json:"expires_at"`
	Revision     int64                    `json:"revision"`
	Operation    string                   `json:"operation"`
	Items        []batchImpact            `json:"items"`
}

// A connected browser already has all receipts. Send just the changed
// blocks during polling, including when it has missed several ticks.
type batchUpdate struct {
	Offset int         `json:"offset"`
	Items  []batchItem `json:"items"`
}

type batchDelta struct {
	batchSummary
	Updates []batchUpdate `json:"updates"`
}

func (s *Server) batchRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /batch-tasks", func(*http.Request) (any, error) {
		list, err := loadBatchIndex(s.db)
		out := make([]batchSummary, len(list))
		for i, b := range list {
			out[i] = b.batchSummary
		}
		return out, err
	})
	s.adminRoute(mux, "GET /batch-tasks/{id}", func(r *http.Request) (any, error) {
		var result any
		var since int64
		if raw := r.URL.Query().Get("since"); raw != "" {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v < 0 {
				return nil, problem(400, "任务版本无效")
			}
			since = v
		}
		err := s.db.Update(func(tx *sql.Tx) error {
			list, err := loadBatchIndex(tx)
			if err != nil {
				return err
			}
			i := list.find(r.PathValue("id"))
			if i < 0 {
				return problem(404, "批量任务不存在或已超出保留范围")
			}
			b := list[i]
			if since > 0 && since <= b.Version {
				delta := batchDelta{batchSummary: b.batchSummary, Updates: []batchUpdate{}}
				for part, stats := range b.Parts {
					if stats.Version <= since {
						continue
					}
					rows, err := b.part(tx, part)
					if err != nil {
						return err
					}
					delta.Updates = append(delta.Updates, batchUpdate{Offset: part * batchBlock, Items: b.detail(rows).Items})
				}
				result = delta
				return nil
			}
			rows, err := list[i].records(tx)
			if err != nil {
				return err
			}
			result = list[i].detail(rows)
			return nil
		})
		return result, err
	})
	s.adminRoute(mux, "POST /batch-tasks/{id}/trial", s.confirmTrial)
	s.adminRoute(mux, "POST /batch-tasks/preview", s.previewBatch)
	s.adminRoute(mux, "POST /batch-tasks/{id}/retry", s.previewBatch)
	s.adminRoute(mux, "POST /batch-tasks/apply", s.applyBatch)
	s.adminRoute(mux, "POST /batch-tasks/{id}/cancel", s.cancelBatch)
}

func (s *Server) batchInputs(r *http.Request, t *batchTicket, cur snapshot, reserved map[string]bool) error {
	var in struct {
		Revision  *int64       `json:"revision"`
		Operation string       `json:"operation"`
		Items     []batchInput `json:"items"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Revision == nil || *in.Revision != cur.Revision {
		return problem(409, "配置已更新，请刷新后重新预览")
	}
	if len(in.Items) == 0 || len(in.Items) > batchLimit {
		return problem(422, fmt.Sprintf("每个后台任务须选择 1 至 %d 条线路", batchLimit))
	}
	t.ID, t.Operation = identity.Random(), in.Operation
	// Match the ordinary service ID format and keep automatically allocated
	// ports in input order (the planner sorts new leases by service ID).
	newIDs := make([]string, len(in.Items))
	if t.Operation == "add" || t.Operation == "copy" {
		for i := range newIDs {
			newIDs[i] = "s" + identity.Hash(identity.Random())[:18]
		}
		slices.Sort(newIDs)
	}
	seen := map[string]bool{}
	for i, item := range in.Items {
		if item.ID != "" && seen[item.ID] {
			return problem(422, "同一线路不能在任务中重复出现")
		}
		seen[item.ID] = true
		rec, err := newBatchRecord(cur, t.Operation, item, reserved, newIDs[i])
		if err != nil {
			return err
		}
		if t.Operation == "trial" && len(t.Items) > 0 && t.Items[0].Service.TemplateID != rec.Service.TemplateID {
			return problem(422, "请在同一模板内试跑")
		}
		t.Items = append(t.Items, rec)
	}
	return nil
}

func (s *Server) batchRetryInputs(r *http.Request, t *batchTicket) error {
	var in struct {
		Run   int      `json:"run"`
		Items []string `json:"items"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if len(in.Items) == 0 || len(in.Items) > batchLimit {
		return problem(422, "请勾选要重试的失败项")
	}
	return s.db.Update(func(tx *sql.Tx) error {
		list, err := loadBatchIndex(tx)
		if err != nil {
			return err
		}
		i := list.find(r.PathValue("id"))
		if i < 0 || list[i].Active || list[i].Run != in.Run {
			return problem(409, "批量任务仍在执行或记录已更新，请刷新")
		}
		b := list[i]
		if b.Trial != nil {
			return problem(409, "试跑失败项须重新选择并预览")
		}
		t.ID, t.Operation, t.Run = b.ID, b.Operation, b.Run
		rows, err := b.records(tx)
		if err != nil {
			return err
		}
		// Use original order, not the check order across filtered pages.
		wanted := make(map[string]bool, len(in.Items))
		for _, id := range in.Items {
			wanted[id] = true
		}
		for _, rec := range rows {
			if rec.State == "failed" && wanted[rec.Service.ID] {
				rec.batchItem = batchItem{Service: rec.Service, Source: rec.Source, Attempts: rec.Attempts}
				rec.Endpoints = ""
				rec.KernelProof = ""
				t.Items = append(t.Items, rec)
			}
		}
		if len(t.Items) != len(in.Items) {
			return problem(409, "只允许重试本任务中互不重复的失败项")
		}
		return nil
	})
}

func (s *Server) previewBatch(r *http.Request) (any, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, 8<<20)
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, problem(401, "请重新登录")
	}
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	reserved, err := batchReserved(s.db)
	if err != nil {
		return nil, err
	}
	t := batchTicket{Session: identity.Hash(cookie.Value), Revision: cur.Revision}
	if r.PathValue("id") != "" {
		err = s.batchRetryInputs(r, &t)
	} else {
		err = s.batchInputs(r, &t, cur, reserved)
	}
	if err != nil {
		return nil, err
	}
	out := batchPreview{Operation: t.Operation, Revision: t.Revision, Ticket: identity.Random()}
	out.Items = make([]batchImpact, len(t.Items))
	for i := 0; i < len(t.Items); {
		end := i + 1
		// Preserve request order when simulating allocations. Split on
		// metadata boundaries, no-ops and any validation failure.
		if t.Items[i].State == "" {
			for end < len(t.Items) && end-i < batchBlock && t.Items[end].State == "" && batchNeighbors(t.Items[end-1], t.Items[end], t.Operation) {
				end++
			}
			if err := s.previewBatchRange(r, &cur, t.Operation, "batch:"+t.ID, t.Items[i:end], out.Items[i:end], reserved); err != nil {
				return nil, err
			}
		} else {
			out.Items[i].batchItem = t.Items[i].batchItem
		}
		i = end
	}
	if t.Operation == "trial" {
		if !s.appEnabled("observe") {
			return nil, problem(409, "请先启用监控自测")
		}
		if len(t.Items) < 2 || t.Items[0].State != "queued" || !slices.ContainsFunc(t.Items[1:], func(r batchRecord) bool { return r.State == "queued" }) {
			return nil, problem(422, "至少两条（含试跑行）须通过预检且有实际变更")
		}
	}
	out.Requirements, err = s.reviewBatchKernels(cur.Catalog, &t)
	if err != nil {
		return nil, err
	}
	out.Expires = time.Now().UTC().Add(5 * time.Minute)
	t.Expires, t.Digest = out.Expires, identity.Hash(out.Ticket)
	if err := persist.Save(s.db, batchTicketKey, t); err != nil {
		return nil, err
	}
	return out, nil
}

// Build one plan per bounded block on the happy path. A conflict is
// bisected in original order, so a bad row cannot poison its neighbors.
// At dispatch only proven catalog-only rows may share a deployment.
func (s *Server) previewBatchRange(r *http.Request, cur *snapshot, op, actor string, rows []batchRecord, out []batchImpact, reserved map[string]bool) error {
	if err := r.Context().Err(); err != nil {
		return err
	}
	next, err := batchPlan(s.db, *cur, op, actor, rows, reserved)
	preflight := err == nil
	var nodes []string
	if err == nil {
		err = s.db.Update(func(tx *sql.Tx) error {
			var e error
			nodes, e = required(tx, cur.Plan, next.Plan)
			return e
		})
	}
	if err != nil {
		var failure *fail
		if !errors.As(err, &failure) {
			return err
		}
		if len(rows) > 1 {
			mid := len(rows) / 2
			if err = s.previewBatchRange(r, cur, op, actor, rows[:mid], out[:mid], reserved); err != nil {
				return err
			}
			return s.previewBatchRange(r, cur, op, actor, rows[mid:], out[mid:], reserved)
		}
		rows[0].Attempts++
		if err = rows[0].reject(err, preflight); err != nil {
			return err
		}
		out[0].batchItem = rows[0].batchItem
		return nil
	}
	for i := range rows {
		rec := &rows[i]
		rec.State = "queued"
		id := rec.Service.ID
		if !rec.catalogOnly(op) {
			rec.Endpoints = batchEndpoints(next.Plan, id)
			plan := next.Plan
			if op == "delete" || op == "pause" {
				plan = cur.Plan
			}
			out[i].Routes = batchRoutes(plan, id)
			if len(rows) == 1 {
				rec.Nodes = len(nodes)
				out[i].Changes = jobSummary(spec.Job{Changes: next.Plan.Changes}).Changes
			} else {
				for _, msg := range next.Plan.Changes {
					if strings.Contains(msg, "入口 "+id+" ·") || strings.HasPrefix(msg, "线路 "+id+" ·") {
						out[i].Changes = append(out[i].Changes, msg)
					}
				}
				for _, path := range out[i].Routes {
					if slices.Contains(nodes, path.Entry) {
						rec.Nodes++
					}
				}
			}
			if len(out[i].Routes) != 0 {
				rec.Port = out[i].Routes[0].Port
			}
		}
		out[i].batchItem = rec.batchItem
	}
	*cur = next
	return nil
}

// Only one active task owns the head of the list. A manual retry reuses its
// original slot and updates just the re-previewed failures, preserving siblings.
func (t batchTicket) admit(tx *sql.Tx, list batchIndex) (batchIndex, []batchRecord, error) {
	if list.active() {
		return nil, nil, problem(409, "已有后台批量任务，请等待完成或停止剩余项")
	}
	cur, err := current(tx)
	if err != nil {
		return nil, nil, err
	}
	if cur.Revision != t.Revision {
		return nil, nil, problem(409, "配置已更新，请重新预览")
	}
	if err := t.Kernels.check(tx); err != nil {
		return nil, nil, err
	}
	// A billing reservation may be created without advancing the catalog.
	reserved, err := batchReserved(tx)
	if err != nil {
		return nil, nil, err
	}
	for _, rec := range t.Items {
		if rec.State == "queued" && (batchManaged(reserved, rec.Service) || rec.Source != "" && batchManaged(reserved, spec.Service{ID: rec.Source})) {
			return nil, nil, problem(409, "线路已受管，请刷新后重新预览")
		}
	}
	b := batchEntry{batchSummary: batchSummary{ID: t.ID, Operation: t.Operation, CreatedAt: time.Now().UTC()}}
	rows := t.Items
	if t.Operation == "trial" {
		b.Trial = &batchTrial{Service: rows[0].Service.ID, Phase: "deploy", Approved: rows[0].Service.ID}
	}
	if t.Run != 0 {
		i := list.find(t.ID)
		if i < 0 || list[i].Run != t.Run {
			return nil, nil, problem(409, "任务已更新，请重新勾选失败项")
		}
		b = list[i]
		rows, err = b.records(tx)
		if err != nil {
			return nil, nil, err
		}
		failed := make(map[string]int)
		for i, r := range rows {
			if r.State == "failed" {
				failed[r.Service.ID] = i
			}
		}
		for _, rec := range t.Items {
			i, ok := failed[rec.Service.ID]
			if !ok {
				return nil, nil, problem(409, "失败项已更新，请重新预览")
			}
			rows[i] = rec
		}
		list = slices.Delete(list, i, i+1)
	} else {
		var used [batchHistory + 1]bool
		for _, old := range list {
			used[old.Slot] = true
		}
		b.Slot = slices.Index(used[:], false)
	}
	b.Run, b.Revision, b.Session, b.Digest = t.Run+1, t.Revision, t.Session, t.Digest
	return slices.Insert(list, 0, b), rows, nil
}

func (s *Server) applyBatch(r *http.Request) (any, error) {
	var in struct {
		Ticket string `json:"ticket"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, problem(401, "请重新登录")
	}
	session, digest := identity.Hash(cookie.Value), identity.Hash(in.Ticket)
	var result batchDetail
	err = s.db.Update(func(tx *sql.Tx) error {
		list, err := loadBatchIndex(tx)
		if err != nil {
			return err
		}
		for _, b := range list {
			if b.Session == session && identity.Matches(b.Digest, digest) {
				rows, err := b.records(tx)
				if err != nil {
					return err
				}
				result = b.detail(rows)
				return nil // Replay returns the same task, never another job.
			}
		}
		var t batchTicket
		err = persist.Load(tx, batchTicketKey, &t)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if in.Ticket == "" || t.Session != session || !identity.Matches(t.Digest, digest) || !time.Now().Before(t.Expires) || len(t.Items) == 0 {
			return problem(409, "批量预览已失效，请重新预览")
		}
		list, rows, err := t.admit(tx, list)
		if err != nil {
			return err
		}
		if err = list.save(tx, rows); err != nil {
			return err
		}
		if err = audit(tx, "admin", "batch_approve", fmt.Sprintf("%s %s run=%d items=%d", t.ID, t.Operation, t.Run+1, len(t.Items))); err != nil {
			return err
		}
		result = list[0].detail(rows)
		return persist.Save(tx, batchTicketKey, batchTicket{})
	})
	return result, err
}

func (s *Server) cancelBatch(r *http.Request) (any, error) {
	var in struct {
		Run int `json:"run"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	var result batchDetail
	err := s.db.Update(func(tx *sql.Tx) error {
		list, err := loadBatchIndex(tx)
		if err != nil {
			return err
		}
		i := list.find(r.PathValue("id"))
		if i < 0 || list[i].Run != in.Run {
			return problem(409, "任务已更新，请刷新后再停止")
		}
		rows, err := list[i].records(tx)
		if err != nil {
			return err
		}
		if i == 0 && list[0].Counts["queued"] > 0 {
			for j := range rows {
				if rows[j].State == "queued" {
					rows[j].State, rows[j].Reason = "cancelled", "管理员已停止剩余项，未下发"
				}
			}
			if err = list.save(tx, rows); err != nil {
				return err
			}
			if err = audit(tx, "admin", "batch_cancel", fmt.Sprintf("%s run=%d", list[0].ID, in.Run)); err != nil {
				return err
			}
		}
		result = list[i].detail(rows)
		return nil
	})
	return result, err
}
