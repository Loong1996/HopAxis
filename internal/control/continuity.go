package control

import (
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const queuePrefix = "communication/usage-queue-v1/"

func (c communicationConfig) offline(id string) spec.OfflinePolicy {
	if p, ok := c.Offline[id]; ok {
		return p
	}
	return spec.OfflinePolicy{Mode: "continue"}
}

func guardOfflineRoutes(cfg communicationConfig, next spec.Plan) error {
	if len(cfg.Offline) == 0 {
		return nil
	}
	for _, l := range next.Listeners {
		if l.DirectNAT() && cfg.offline(l.NodeID).Restricted() {
			return problem(409, "节点 "+l.NodeID+" 已启用失联保护，请改用托管 NAT 或普通入口")
		}
	}
	return nil
}

func (s *Server) changeOffline(r *http.Request) (any, error) {
	var cmd struct {
		Revision int64              `json:"revision"`
		Nodes    []string           `json:"nodes"`
		Policy   spec.OfflinePolicy `json:"policy"`
	}
	if e := decode(r, &cmd); e != nil {
		return nil, e
	}
	if len(cmd.Nodes) < 1 || len(cmd.Nodes) > 256 {
		return nil, problem(422, "请选择 1 至 256 个节点")
	}
	if err := cmd.Policy.Validate(); err != nil {
		return nil, problem(422, err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureCommunication(); err != nil {
		return nil, err
	}
	cfg := s.traffic.config
	if cmd.Revision != cfg.Revision {
		return nil, problem(409, "通信策略已改变，请刷新后重试")
	}
	cfg.Offline = maps.Clone(cfg.Offline)
	if cfg.Offline == nil {
		cfg.Offline = map[string]spec.OfflinePolicy{}
	}
	cfg.Revision++
	err := s.db.Update(func(tx *sql.Tx) error {
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "请等待线路变更结束后再设置失联保护")
		}
		c, e := current(tx)
		if e != nil {
			return e
		}
		targets := map[string]bool{}
		for _, n := range c.Catalog.Nodes {
			targets[n.ID] = true
		}
		for _, id := range cmd.Nodes {
			if !targets[id] {
				return problem(422, "节点已移除或重复选择")
			}
			delete(targets, id)
			if cmd.Policy == (spec.OfflinePolicy{Mode: "continue"}) {
				// Retain a reset until an authenticated Node reports the default
				// again. An offline Node can still be enforcing the old policy.
				if _, ok := cfg.Offline[id]; ok {
					cfg.Offline[id] = cmd.Policy
				}
			} else {
				st, e := status(tx, id)
				if e != nil {
					return e
				}
				if !st.Enrolled || !slices.Contains(st.Drivers, spec.ContinuityFeature) {
					return problem(409, "节点 "+id+" 需要先接入支持失联策略的版本")
				}
				cfg.Offline[id] = cmd.Policy
			}
			persist.Notify(tx, "task", id)
		}
		if e = persist.Save(tx, communicationKey, cfg); e != nil {
			return e
		}
		if e = guardOfflineRoutes(cfg, c.Plan); e != nil {
			return e
		}
		return audit(tx, "admin", "offline_"+cmd.Policy.Mode, strings.Join(cmd.Nodes, ","))
	})
	if err != nil {
		return nil, err
	}
	s.traffic.config = cfg
	return cfg, nil
}

func (s *Server) reportContinuity(tx *sql.Tx, r spec.Report, reply *spec.Reply) error {
	if !slices.Contains(r.Status.Drivers, spec.ContinuityFeature) {
		if r.Queue != nil {
			return problem(400, "节点未声明待报用量能力")
		}
		return nil
	}
	id := r.Status.ID
	reply.Features = append(reply.Features, spec.ContinuityFeature)
	if p, ok := s.traffic.config.Offline[id]; ok {
		if p != (spec.OfflinePolicy{Mode: "continue"}) {
			reply.OfflinePolicy = &p
		} else if r.Queue != nil && r.Queue.Policy == p {
			c := s.traffic.config
			c.Offline = maps.Clone(c.Offline)
			delete(c.Offline, id)
			if e := persist.Save(tx, communicationKey, c); e != nil {
				return e
			}
		}
	}
	if q := r.Queue; q != nil {
		if !q.Valid() {
			return problem(400, "待报用量摘要无效")
		}
		if prev := s.traffic.queues[id]; prev != nil {
			old := *prev
			old.At = q.At
			if old == *q && q.At/300000 == prev.At/300000 && q.At >= prev.At {
				return nil
			}
		}
		return persist.Save(tx, queuePrefix+id, *q)
	}
	return nil
}

func (s *Server) commitQueue(r spec.Report) {
	if r.Queue == nil {
		return
	}
	if s.traffic.queues == nil {
		s.traffic.queues = map[string]*spec.UsageQueue{}
	}
	q := *r.Queue
	id := r.Status.ID
	if p, ok := s.traffic.config.Offline[id]; ok && p == (spec.OfflinePolicy{Mode: "continue"}) && q.Policy == p {
		cfg := &s.traffic.config
		cfg.Offline = maps.Clone(cfg.Offline)
		delete(cfg.Offline, id)
	}
	s.traffic.queues[id] = &q
}

func (s *Server) readQueue(db persist.DB, id string) (*spec.UsageQueue, error) {
	if v, ok := s.traffic.queues[id]; ok {
		return v, nil
	}
	var v *spec.UsageQueue
	if err := persist.Load(db, queuePrefix+id, &v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if s.traffic.queues == nil {
		s.traffic.queues = map[string]*spec.UsageQueue{}
	}
	s.traffic.queues[id] = v
	return v, nil
}
