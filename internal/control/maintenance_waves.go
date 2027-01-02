package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

const waveKey = "maintenance/rollout-v1"

type wavePlan struct {
	ID       string            `json:"id"`
	Request  maintRequest      `json:"request"`
	Size     int               `json:"size"`
	Interval int               `json:"interval"`
	Keys     map[string]string `json:"keys"`
	Tasks    map[string]string `json:"tasks"`
	Sent     int               `json:"sent"`
	Status   string            `json:"status"`
	Detail   string            `json:"detail"`
	Next     time.Time         `json:"next"`
	Deadline time.Time         `json:"deadline"`
}

func (p wavePlan) active() bool { return p.Status == "running" || p.Status == "waiting" }
func currentWave(db persist.DB) (wavePlan, error) {
	var p wavePlan
	e := tgLoad(db, waveKey, &p)
	return p, e
}
func ensureNoWaves(db persist.DB) error {
	p, e := currentWave(db)
	if e != nil {
		return e
	}
	if p.active() {
		return problem(409, "请等待或停止滚动维护并核对已派发的任务")
	}
	return nil
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /maintenance/waves", func(r *http.Request) (any, error) {
			p, e := currentWave(s.db)
			p.Keys = nil
			return p, e
		})
		s.adminRoute(m, "POST /maintenance/waves", s.launchWave)
		s.adminRoute(m, "POST /maintenance/waves/stop", func(r *http.Request) (any, error) {
			var q struct {
				ID string `json:"id"`
				lifecycleApproval
			}
			if e := decode(r, &q); e != nil {
				return nil, e
			}
			return nil, s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
				p, e := currentWave(tx)
				if e != nil {
					return e
				}
				if !p.active() || p.ID != q.ID {
					return problem(409, "滚动任务已变化")
				}
				return p.finish(tx, "stopped", "已停止后续波次，已派发的任务继续等待回执")
			})
		})
	}, Run: func(ctx context.Context, s *Server) {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if p, e := currentWave(s.db); e == nil && p.active() {
					_ = s.advanceWave(now.UTC())
				}
			}
		}
	}})
}

func (s *Server) launchWave(r *http.Request) (any, error) {
	var q struct {
		lifecycleApproval
		Request  maintRequest `json:"request"`
		Size     int          `json:"size"`
		Interval int          `json:"interval"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if q.Size == 0 {
		q.Size = 5
	}
	if q.Interval == 0 {
		q.Interval = 15
	}
	req := q.Request
	n := len(req.Nodes)
	if n < 1 || n > 100 || len(req.Expected) != n || q.Size < 1 || q.Size > 100 || q.Interval < 1 || q.Interval > 600 || req.Proxy != "" ||
		(req.Action != "upgrade" && req.Action != "rollback" && req.Action != "downgrade") ||
		(req.Action == "rollback" && req.Version != "") || (req.Action != "rollback" && !updatecenter.ValidVersion(req.Version)) {
		return nil, problem(422, "请核对节点、目标版本、每波台数和间隔秒数")
	}
	p := wavePlan{ID: identity.Random(), Request: req, Size: q.Size, Interval: q.Interval, Keys: map[string]string{}, Deadline: time.Now().UTC().Add(24 * time.Hour)}
	e := s.approveOperation(r, req.Action != "upgrade", q.lifecycleApproval, func(tx *sql.Tx) error {
		if e := ensureNoWaves(tx); e != nil {
			return e
		}
		for _, id := range req.Nodes {
			if p.Keys[id] != "" || req.Expected[id].Current == "" {
				return problem(409, "节点重复或未核对当前版本")
			}
			k, e := managementNodeKey(tx, id)
			if errors.Is(e, sql.ErrNoRows) || k == "" {
				return problem(409, "节点身份未登记")
			}
			if e != nil {
				return e
			}
			p.Keys[id] = k
		}
		return p.dispatch(tx)
	})
	if e != nil {
		return nil, e
	}
	p.Keys = nil
	return p, nil
}

func (p *wavePlan) dispatch(tx *sql.Tx) error {
	req := p.Request
	end := min(p.Sent+p.Size, len(req.Nodes))
	p.Tasks = map[string]string{}
	for _, id := range req.Nodes[p.Sent:end] {
		p.Tasks[id] = ""
	}
	// First submission preflights every node. Later waves have their own
	// fresh preflight and identity binding within the writer transaction.
	if p.Sent != 0 {
		req.Nodes = req.Nodes[p.Sent:end]
		req.Expected = map[string]maintenanceSelection{}
		for _, id := range req.Nodes {
			req.Expected[id] = p.Request.Expected[id]
		}
	}
	if e := planMaintenance(tx, req, "admin", p.Tasks); e != nil {
		return e
	}
	p.Sent = end
	p.Status = "running"
	p.Next = time.Time{}
	if e := audit(tx, "admin", "maintenance_wave", p.ID); e != nil {
		return e
	}
	return persist.Save(tx, waveKey, p)
}
func (p *wavePlan) finish(tx *sql.Tx, state, detail string) error {
	p.Status, p.Detail = state, detail
	if e := audit(tx, "admin", "maintenance_wave_"+state, p.ID); e != nil {
		return e
	}
	return persist.Save(tx, waveKey, p)
}
func (s *Server) advanceWave(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var dispatchID string
	err := s.db.Update(func(tx *sql.Tx) error {
		p, e := currentWave(tx)
		if e != nil || !p.active() {
			return e
		}
		if !now.Before(p.Deadline) {
			return p.finish(tx, "failed", "已超过 24 小时授权期限")
		}
		for id, task := range p.Tasks {
			var state string
			var expires int64
			if e = tx.QueryRow("SELECT status,expires FROM maintenance WHERE id=? AND node=?", task, id).Scan(&state, &expires); e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			if state == "pending" && now.Unix() < expires {
				return nil
			}
			n, e := status(tx, id)
			if e != nil {
				return e
			}
			key, e := managementNodeKey(tx, id)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			target := p.Request.Version
			if p.Request.Action == "rollback" {
				target = p.Request.Expected[id].Previous
			}
			if state != "succeeded" || key != p.Keys[id] || !n.Online || n.Diverged || n.Error != "" || target != "" && target != n.Version {
				return p.finish(tx, "failed", id+" 回执失败、超时或健康检查未通过")
			}
		}
		if p.Sent == len(p.Request.Nodes) {
			return p.finish(tx, "succeeded", "全部波次已确认")
		}
		if p.Status == "running" {
			p.Status = "waiting"
			p.Next = now.Add(time.Second * time.Duration(p.Interval))
			return persist.Save(tx, waveKey, p)
		}
		if now.Before(p.Next) {
			return nil
		}
		for _, id := range p.Request.Nodes[p.Sent:min(p.Sent+p.Size, len(p.Request.Nodes))] {
			k, e := managementNodeKey(tx, id)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			if k == "" || k != p.Keys[id] {
				return p.finish(tx, "failed", id+" 身份变化，请重新审批")
			}
		}
		dispatchID = p.ID
		return p.dispatch(tx)
	})
	// Dispatch may have inserted a partial wave. Commit the failure marker
	// only after the entire wave transaction has rolled back.
	var denial *fail
	if dispatchID != "" && errors.As(err, &denial) {
		return s.db.Update(func(tx *sql.Tx) error {
			p, e := currentWave(tx)
			if e != nil || p.ID != dispatchID || !p.active() {
				return e
			}
			return p.finish(tx, "failed", denial.Error())
		})
	}
	return err
}
