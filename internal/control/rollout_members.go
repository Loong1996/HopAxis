package control

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	memberQueueKey  = "member-rollouts/v1"
	memberTicketKey = "member-rollouts/preview/v1"
	memberLimit     = 64
)

// Serialize only queue writers. Do not hold Server.mu across preview/apply,
// or keep any lock while waiting for a Node. The ordinary job transaction is
// still the sole arbiter of the active deployment and catalog revision.
var memberDispatch sync.Mutex

func init() {
	register(module{Routes: (*Server).memberRoutes, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !memberDispatch.TryLock() {
					continue
				}
				if err := s.memberStep(""); err != nil {
					log.Printf("member rollout: %v", err)
				}
				memberDispatch.Unlock()
			}
		}
	}})
}

type memberView struct {
	memberInput
	ID       string     `json:"id"`
	Group    string     `json:"group"`
	Revision int64      `json:"revision"`
	State    string     `json:"state"`
	Reason   string     `json:"reason,omitempty"`
	Job      string     `json:"job,omitempty"`
	Attempts int        `json:"attempts"`
	Next     *time.Time `json:"retry_at,omitempty"`
	Stop     bool       `json:"stop,omitempty"`
}

type memberRecord struct {
	memberView
	Kernels                      kernelApproval
	Binding, Routes, NextBinding string
}

type memberBatch struct {
	Binding string
	Members []memberRecord
}

type memberQueue []memberBatch

func loadMemberQueue(db persist.DB) (memberQueue, error) {
	var q memberQueue
	err := persist.Load(db, memberQueueKey, &q)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return q, err
}

func (q memberQueue) views() []memberView {
	views := []memberView{}
	for i := len(q) - 1; i >= 0; i-- {
		for _, m := range q[i].Members {
			views = append(views, m.memberView)
		}
	}
	return views
}

func (m memberRecord) running() bool {
	return m.State == "applying" || m.State == "rolling_back"
}

func (m memberRecord) waiting() bool {
	return m.State == "queued" || m.State == "retry"
}

func (b memberBatch) done() bool {
	return !slices.ContainsFunc(b.Members, func(m memberRecord) bool { return m.waiting() || m.running() })
}

func (m *memberRecord) retry(reason string, from time.Time) {
	after := from.Add(min(15*time.Minute, (30*time.Second)<<min(5, max(0, m.Attempts-1))))
	m.State, m.Reason, m.Next = "retry", reason, &after
}

// The preview ID is durable before apply. After a crash, a matching jobs row
// means the transaction ran. No row means that no assignment was committed.
func (q memberQueue) reconcile(db persist.DB) (bool, error) {
	dirty := false
	for i := range q {
		b := &q[i]
		for j := range b.Members {
			m := &b.Members[j]
			if !m.running() {
				continue
			}
			job, err := read[spec.Job](db, "SELECT body FROM jobs WHERE id=?", m.Job)
			if errors.Is(err, sql.ErrNoRows) {
				m.State, m.Job, m.NextBinding = "queued", "", ""
				dirty = true
				continue
			}
			if err != nil {
				return false, err
			}
			if job.Actor != m.actor() || job.ID != m.Job || m.NextBinding == "" {
				return false, errors.New("扩容记录与作业不匹配")
			}
			switch job.Status {
			case "pending":
				continue
			case "rolling_back":
				if m.State == "rolling_back" {
					continue
				}
				m.State, m.Reason = "rolling_back", job.Error
				m.Stop = m.Stop || job.Error == "管理员取消变更"
			case "succeeded":
				b.Binding, m.NextBinding = m.NextBinding, ""
				m.State, m.Reason = "succeeded", ""
			case "failed":
				m.NextBinding = ""
				if m.Stop || job.Error == "管理员取消变更" {
					m.State, m.Reason = "cancelled", "作业已回退，停止重试"
				} else {
					m.retry(job.Error, job.UpdatedAt)
				}
			default:
				return false, errors.New("未知的扩容作业状态")
			}
			dirty = true
		}
	}
	return dirty, nil
}

// Prefer the oldest due member. A manual retry targets exactly one record.
func (q memberQueue) due(id string, now time.Time) (*memberBatch, *memberRecord) {
	var batch *memberBatch
	var chosen *memberRecord
	for i := range q {
		for j := range q[i].Members {
			m := &q[i].Members[j]
			if m.running() {
				return nil, nil
			}
			if !m.waiting() || id != "" && m.ID != id || m.Next != nil && now.Before(*m.Next) {
				continue
			}
			if chosen == nil || chosen.Next != nil && (m.Next == nil || m.Next.Before(*chosen.Next)) {
				batch, chosen = &q[i], m
			}
		}
	}
	return batch, chosen
}

func (s *Server) memberBusy() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.plans {
		if !strings.HasPrefix(p.actor, "member-rollout:") && time.Now().Before(p.expires) {
			return true, nil
		}
	}
	d, err := active(s.db)
	return d.Job.ID != "", err
}

// Caller holds memberDispatch. Admit at most one candidate per pass. A failed
// preflight cannot consume a jobs revision or lock out an unrelated change.
func (s *Server) memberStep(id string) error {
	q, err := loadMemberQueue(s.db)
	if err != nil || len(q) == 0 {
		return err
	}
	dirty, err := q.reconcile(s.db)
	if err != nil {
		return err
	}
	if dirty {
		if err = persist.Save(s.db, memberQueueKey, q); err != nil {
			return err
		}
	}
	b, m := q.due(id, time.Now())
	if m == nil {
		return nil
	}
	if busy, err := s.memberBusy(); busy || err != nil {
		return err
	}
	cur, err := current(s.db)
	if err != nil {
		return err
	}
	save := func() error { return persist.Save(s.db, memberQueueKey, q) }
	pause := func(m *memberRecord, reason string) {
		m.State, m.Reason, m.Next = "review", reason+"，请重新预览", nil
	}
	binding, services, e := memberScope(cur.Catalog, m.Group)
	if e != nil || b.Binding != binding {
		// The whole batch shares this approval. Release it together so
		// an administrator can immediately review a replacement batch.
		for i := range b.Members {
			if b.Members[i].waiting() {
				pause(&b.Members[i], "入口组、模板、关联线路或节点配置已变更")
			}
		}
		return save()
	}
	c, refs, binding, err := m.expand(cur.Catalog, m.Group)
	if err != nil || binding != m.Binding {
		pause(m, "新增路径、节点地址或映射已变更")
		return save()
	}
	if err := m.Kernels.check(s.db); err != nil {
		var issue *fail
		if !errors.As(err, &issue) {
			return err
		}
		pause(m, "节点身份、内核版本或授权已变化")
		return save()
	}
	p, routes, err := s.memberPlan(cur, c, *m, refs, services)
	if p.ID != "" {
		defer s.releaseMemberPlan(p.ID)
	}
	m.Attempts++
	failed := func(err error) error {
		reason, ok := memberReason(err)
		if !ok {
			return err
		}
		m.retry(reason, time.Now().UTC())
		return save()
	}
	if err != nil {
		return failed(err)
	}
	if m.Routes != "" && m.Routes != routes {
		pause(m, "新增路径的实际端点已变更")
		return save()
	}
	if busy, err := s.memberBusy(); busy || err != nil {
		return err
	}
	m.NextBinding, _, err = memberScope(c, m.Group)
	if err != nil {
		return err
	}
	m.State, m.Job, m.Reason, m.Next, m.Routes = "applying", p.ID, "", nil, routes
	if err = save(); err != nil {
		return err
	}
	if _, err = s.apply(m.actor(), p.ID); err != nil {
		m.Job, m.NextBinding = "", ""
		return failed(err)
	}
	return nil
}
