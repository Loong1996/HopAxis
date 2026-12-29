package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	assistantPlansKey     = "assistant/plans/v1"
	assistantActor        = "assistant:admin"
	assistantHistoryLimit = 20
	assistantDraftTTL     = 24 * time.Hour
)

type assistantDrafts []assistantDraft

func loadAssistantDrafts(db persist.DB) (assistantDrafts, error) {
	var list assistantDrafts
	err := persist.Load(db, assistantPlansKey, &list)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return list, err
}

func (list assistantDrafts) find(id string) *assistantDraft {
	for i := range list {
		if list[i].Summary.ID == id {
			return &list[i]
		}
	}
	return nil
}

func (list assistantDrafts) prepend(d assistantDraft) assistantDrafts {
	list = slices.Insert(list, 0, d)
	return list[:min(len(list), assistantHistoryLimit)]
}

func (d assistantDraft) valid(now time.Time) bool {
	return d.Summary.Status == "draft" && d.Summary.JobID == "" && !now.Before(d.Summary.Created) && now.Before(d.Summary.Created.Add(assistantDraftTTL))
}

func (d assistantDraft) authorized(session, ticket string, now time.Time) bool {
	return d.valid(now) && now.Before(d.Expires) && session != "" && d.Session == session && ticket != "" && identity.Matches(d.Digest, identity.Hash(ticket))
}

func (s *Server) assistantPlanRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /assistant/plans", s.assistantHistory)
	s.adminRoute(mux, "POST /assistant/plans/preview", s.assistantPreview)
	s.adminRoute(mux, "POST /assistant/plans/{id}/resume", func(r *http.Request) (any, error) {
		if err := decode(r, &struct{}{}); err != nil {
			return nil, err
		}
		return s.assistantRecheck(r, "resume", "")
	})
	s.adminRoute(mux, "POST /assistant/plans/{id}/apply", func(r *http.Request) (any, error) {
		var input struct {
			Ticket  string `json:"ticket"`
			Confirm bool   `json:"confirm"`
		}
		r.Body = http.MaxBytesReader(nil, r.Body, 1024)
		if err := decode(r, &input); err != nil {
			return nil, err
		}
		if !input.Confirm || input.Ticket == "" {
			return nil, problem(422, "请核对预览后明确确认")
		}
		return s.assistantRecheck(r, "apply", input.Ticket)
	})
	s.adminRoute(mux, "POST /assistant/plans/{id}/discard", s.assistantDiscard)
}

func (s *Server) assistantHistory(r *http.Request) (any, error) {
	list, err := loadAssistantDrafts(s.db)
	if err != nil {
		return nil, err
	}
	out := make([]assistantSummary, 0, len(list))
	var revision int64
	if len(list) > 0 {
		if err = s.db.QueryRowContext(r.Context(), "SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&revision); err != nil {
			return nil, err
		}
	}
	for _, d := range list {
		item := d.Summary
		switch {
		case item.JobID != "":
			job, err := read[spec.Job](s.db, "SELECT body FROM jobs WHERE id=?", item.JobID)
			if errors.Is(err, sql.ErrNoRows) {
				item.Status = "submitted"
			} else if err != nil {
				return nil, err
			} else {
				item.Status = job.Status
			}
		case item.Status == "draft" && (!d.valid(time.Now()) || revision != item.Revision):
			item.Status = "stale"
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *Server) assistantPreview(r *http.Request) (any, error) {
	var in struct {
		Question string `json:"question"`
		Revision *int64 `json:"revision"`
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 4096)
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	cmd, err := assistant.ParseChange(in.Question)
	if err != nil {
		return nil, problem(422, err.Error())
	}
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	if in.Revision == nil || *in.Revision != cur.Revision {
		return nil, problem(409, "请刷新目录并核对版本")
	}
	d, err := assistantResolve(cur, cmd)
	if err != nil {
		return nil, err
	}
	return s.assistantPlan(r.Context(), "preview", browserHash(r, cookieName), "", d, cur)
}

func (s *Server) assistantRecheck(r *http.Request, mode, ticket string) (any, error) {
	list, err := loadAssistantDrafts(s.db)
	if err != nil {
		return nil, err
	}
	d := list.find(r.PathValue("id"))
	now := time.Now()
	if d == nil || !d.valid(now) || mode == "apply" && !d.authorized(browserHash(r, cookieName), ticket, now) {
		return nil, problem(409, "计划已失效或已处理，请核对最近计划")
	}
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	return s.assistantPlan(r.Context(), mode, browserHash(r, cookieName), ticket, *d, cur)
}

func (s *Server) assistantDiscard(r *http.Request) (any, error) {
	if err := decode(r, &struct{}{}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil, s.db.Update(func(tx *sql.Tx) error {
		if !time.Now().Before(s.sessions[browserHash(r, cookieName)]) {
			return problem(401, "请重新登录")
		}
		list, err := loadAssistantDrafts(tx)
		if err != nil {
			return err
		}
		d := list.find(r.PathValue("id"))
		if d == nil || d.Summary.Status != "draft" || d.Summary.JobID != "" {
			return problem(409, "只能放弃待确认的计划")
		}
		*d = assistantDraft{Summary: d.Summary}
		d.Summary.Status = "discarded"
		if err = audit(tx, "admin", "assistant_discard", d.Summary.ID); err != nil {
			return err
		}
		return persist.Save(tx, assistantPlansKey, list)
	})
}

// All paths use the normal controller preview with a private actor.
// The general /plans API must never be able to redeem an assistant proposal.
// Rebuild on confirmation, then bind approval, audit and deployment in one
// writer transaction just like a scoped staff operation.
func (s *Server) assistantPlan(ctx context.Context, mode, session, ticket string, d assistantDraft, base snapshot) (any, error) {
	creating := mode == "preview" || mode == "bot_draft"
	c, err := d.candidate(base)
	if err != nil {
		return nil, err
	}
	p, err := s.preview(assistantActor, base.Revision, c, nil)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer delete(s.plans, p.ID)
	saved, ok := s.plans[p.ID]
	if !ok || saved.actor != assistantActor || !time.Now().Before(saved.expires) {
		return nil, problem(409, "预览已过期，请重新预览")
	}
	next := saved.next
	id := d.Summary.ServiceID
	if !reflect.DeepEqual(c, next.Catalog) || !reflect.DeepEqual(staffOtherPlan(base.Plan, id), staffOtherPlan(next.Plan, id)) {
		return nil, problem(409, "会影响其他线路、资源或共享中转，请改用完整目录预览")
	}
	var result any
	err = s.db.Update(func(tx *sql.Tx) error {
		list, err := loadAssistantDrafts(tx)
		if err != nil {
			return err
		}
		currentDraft := list.find(d.Summary.ID)
		stale := problem(409, "计划已变化、已处理或过期，请核对最近计划")
		if !creating && (currentDraft == nil || !reflect.DeepEqual(*currentDraft, d)) {
			return stale
		}
		activeJob, err := active(tx)
		if err != nil {
			return err
		}
		if activeJob.Job.ID != "" {
			return problem(409, "已有变更正在下发或回退，请稍后重新预览")
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		// Revisions are immutable. Billing holds are rehydrated separately.
		if cur.Revision != base.Revision || !reflect.DeepEqual(cur.Plan.EntryHolds, next.Plan.EntryHolds) {
			return stale
		}
		available, err := staffServices(tx, next.Catalog)
		if err != nil {
			return err
		}
		index, ok := available[id]
		if !ok {
			return problem(409, "仅支持无归属的普通线路，受管线路请在所属业务页面处理")
		}
		if err = authorizeRemoval(tx, assistantActor, cur.Catalog, next.Catalog); err != nil {
			return err
		}
		nodes, err := required(tx, cur.Plan, next.Plan)
		if err != nil {
			return err
		}
		v := next.Catalog.Services[index]
		review := memberHash([]any{d.Summary, v, meteredBinding(next.Catalog, v), next.Plan, nodes})
		now := time.Now().UTC()
		if !now.Before(saved.expires) || !d.valid(now) || !creating && d.Review != review {
			return stale
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		// A bot has no browser session. Store only the checked proposal and
		// return before issuing any credential or constructing an impact view.
		if mode == "bot_draft" {
			d.Review = review
			return saveAssistantBotDraft(tx, list, d, now)
		}
		if !now.Before(s.sessions[session]) {
			return problem(401, "请重新登录")
		}
		detail := fmt.Sprintf("plan=%s action=%s service=%s revision=%d", d.Summary.ID, d.Edit.Action, id, cur.Revision)
		if mode == "apply" {
			if !d.authorized(session, ticket, now) || d.AppRevision != s.apps.value.Load().Revision {
				return stale
			}
			job, err := startDeployment(tx, assistantActor, p.ID, cur, next, nodes)
			if err != nil {
				return err
			}
			d.Summary.JobID, d.Summary.Status = job.ID, "submitted"
			*currentDraft = assistantDraft{Summary: d.Summary}
			detail += " job=" + job.ID
			result = map[string]any{"job": jobSummary(job)}
		} else {
			ticket = identity.Random()
			d.Review, d.Session, d.Digest = review, session, identity.Hash(ticket)
			d.AppRevision = s.apps.value.Load().Revision
			d.Expires = now.Add(5 * time.Minute)
			if end := d.Summary.Created.Add(assistantDraftTTL); d.Expires.After(end) {
				d.Expires = end
			}
			if mode == "preview" {
				list = list.prepend(d)
			} else {
				*currentDraft = d
			}
			result = d.impact(ticket, cur, next, nodes)
		}
		if err = audit(tx, "admin", "assistant_"+mode, detail); err != nil {
			return err
		}
		return persist.Save(tx, assistantPlansKey, list)
	})
	return result, err
}
