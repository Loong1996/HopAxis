package control

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type memberTicket struct {
	Batch           memberBatch
	Digest, Session string
	Expires         time.Time
}

func (s *Server) memberRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /member-rollouts", func(r *http.Request) (any, error) {
		memberDispatch.Lock()
		defer memberDispatch.Unlock()
		return s.memberList()
	})
	s.adminRoute(mux, "POST /member-rollouts/preview", s.previewMembers)
	s.adminRoute(mux, "POST /member-rollouts/apply", s.applyMembers)
	for _, action := range []string{"cancel", "retry"} {
		s.adminRoute(mux, "POST /member-rollouts/{id}/"+action, func(r *http.Request) (any, error) {
			var empty *struct{}
			if err := decode(r, &empty); err != nil || empty == nil {
				return nil, problem(400, "该请求只接受空对象")
			}
			memberDispatch.Lock()
			defer memberDispatch.Unlock()
			return s.memberAction(r.PathValue("id"), action)
		})
	}
}

func (s *Server) memberList() ([]memberView, error) {
	q, err := loadMemberQueue(s.db)
	if err != nil {
		return nil, err
	}
	if _, err = q.reconcile(s.db); err != nil {
		return nil, err
	}
	return q.views(), nil
}

func (s *Server) previewMembers(r *http.Request) (any, error) {
	// The per-member overrides live in a bounded queue and are re-read by
	// the worker. Keep a stricter limit than the full catalog endpoint.
	r.Body = http.MaxBytesReader(nil, r.Body, 256<<10)
	var in struct {
		Revision *int64        `json:"revision"`
		Group    string        `json:"group"`
		Members  []memberInput `json:"members"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Revision == nil || in.Group == "" || len(in.Members) == 0 || len(in.Members) > memberLimit {
		return nil, problem(422, "需提供目录版本、一个入口组和 1 至 64 个候选节点")
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, problem(401, "请重新登录")
	}
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	if cur.Revision != *in.Revision {
		return nil, problem(409, "配置已更新，请刷新后重新预览")
	}
	binding, services, err := memberScope(cur.Catalog, in.Group)
	if err != nil {
		return nil, err
	}
	batch := memberBatch{Binding: binding}
	type impact struct {
		memberView
		Changes []string `json:"changes,omitempty"`
	}
	var scope spec.Plan
	var impacts []impact
	seen := map[string]bool{}
	for _, candidate := range in.Members {
		if err = r.Context().Err(); err != nil {
			return nil, err
		}
		if seen[candidate.Node] {
			return nil, problem(422, "候选节点不能重复")
		}
		seen[candidate.Node] = true
		c, refs, memberBinding, err := candidate.expand(cur.Catalog, in.Group)
		if err != nil {
			return nil, err
		}
		m := memberRecord{memberView: memberView{ID: identity.Random(), Group: in.Group, Revision: cur.Revision, State: "queued", memberInput: candidate}, Binding: memberBinding}
		p, routes, err := s.memberPlan(cur, c, m, refs, services)
		if p.ID != "" {
			s.releaseMemberPlan(p.ID)
			approval, checkErr := approvedKernels(s.db, kernelScope(cur, snapshot{Catalog: c, Plan: p.Plan}))
			if checkErr != nil {
				return nil, checkErr
			}
			m.Kernels = approval
			scope.Listeners = append(scope.Listeners, approval.scope().Listeners...)
		}
		m.Routes = routes
		if err != nil {
			reason, ok := memberReason(err)
			// A denied preview (including protected resources) cannot
			// authorize a future change if the protection is later lifted.
			var f *fail
			if !ok || p.ID == "" && errors.As(err, &f) && f.code == 409 {
				return nil, err
			}
			m.retry(reason, time.Now().UTC())
		}
		batch.Members = append(batch.Members, m)
		impacts = append(impacts, impact{m.memberView, jobSummary(spec.Job{Changes: p.Plan.Changes}).Changes})
	}
	requirements, err := s.kernelRequirements(s.db, scope)
	if err != nil {
		return nil, err
	}
	token := identity.Random()
	ticket := memberTicket{Batch: batch, Digest: identity.Hash(token), Session: identity.Hash(cookie.Value), Expires: time.Now().UTC().Add(5 * time.Minute)}
	if err = persist.Save(s.db, memberTicketKey, ticket); err != nil {
		return nil, err
	}
	return map[string]any{"ticket": token, "expires_at": ticket.Expires, "members": impacts, "kernel_requirements": requirements}, nil
}

func (s *Server) applyMembers(r *http.Request) (any, error) {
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
	memberDispatch.Lock()
	defer memberDispatch.Unlock()
	var first string
	err = s.db.Update(func(tx *sql.Tx) error {
		var t memberTicket
		err := persist.Load(tx, memberTicketKey, &t)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if in.Ticket == "" || !identity.Matches(t.Digest, identity.Hash(in.Ticket)) || t.Session != identity.Hash(cookie.Value) || !time.Now().Before(t.Expires) || len(t.Batch.Members) == 0 {
			return problem(409, "扩容确认已失效，请重新预览")
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		head := t.Batch.Members[0]
		if cur.Revision != head.Revision {
			return problem(409, "配置已更新，请重新预览")
		}
		q, err := loadMemberQueue(tx)
		if err != nil {
			return err
		}
		if _, err = q.reconcile(tx); err != nil {
			return err
		}
		for _, b := range q {
			if !b.done() && b.Members[0].Group == head.Group {
				return problem(409, "该入口组已有未完成的扩容，请先处理或取消")
			}
		}
		if len(q) >= 32 {
			i := slices.IndexFunc(q, memberBatch.done)
			if i < 0 {
				return problem(429, "未完成扩容过多，请稍后再试")
			}
			q = slices.Delete(q, i, i+1)
		}
		for _, m := range t.Batch.Members {
			if err := m.Kernels.check(tx); err != nil {
				return err
			}
			if first == "" && m.State == "queued" {
				first = m.ID
			}
			if err = audit(tx, "admin", "member_approve", m.Group+" "+m.Node+" "+m.ID); err != nil {
				return err
			}
		}
		if err = persist.Save(tx, memberQueueKey, append(q, t.Batch)); err != nil {
			return err
		}
		return persist.Save(tx, memberTicketKey, memberTicket{})
	})
	if err != nil {
		return nil, err
	}
	if first != "" {
		if err = s.memberStep(first); err != nil {
			return nil, err
		}
	}
	return s.memberList()
}

func (s *Server) memberAction(id, action string) (any, error) {
	q, err := loadMemberQueue(s.db)
	if err != nil {
		return nil, err
	}
	if _, err = q.reconcile(s.db); err != nil {
		return nil, err
	}
	for _, b := range q {
		for j := range b.Members {
			m := &b.Members[j]
			if m.ID != id {
				continue
			}
			switch {
			case action == "retry" && m.waiting():
				m.State, m.Next = "queued", nil
			case action == "cancel" && m.waiting():
				m.State, m.Next, m.Reason = "cancelled", nil, "管理员已取消"
			case action == "cancel" && m.running() && !m.Stop:
				if m.State == "applying" {
					if err = s.cancel("admin", m.Job); err != nil {
						return nil, err
					}
				}
				m.Stop = true
			default:
				return nil, problem(409, "成员状态已更新，请刷新后重试")
			}
			err = s.db.Update(func(tx *sql.Tx) error {
				if err := persist.Save(tx, memberQueueKey, q); err != nil {
					return err
				}
				return audit(tx, "admin", "member_"+action, m.Group+" "+m.Node+" "+id)
			})
			if err != nil {
				return nil, err
			}
			if action == "retry" {
				if err = s.memberStep(id); err != nil {
					return nil, err
				}
			}
			return s.memberList()
		}
	}
	return nil, problem(404, "扩容成员不存在")
}
