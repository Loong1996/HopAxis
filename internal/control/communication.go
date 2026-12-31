package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const communicationKey = "communication/policy-v1"
const communicationMeter = "communication/meter-v1/"

type communicationConfig struct {
	Offline  map[string]spec.OfflinePolicy       `json:"offline,omitempty"`
	Revision int64                               `json:"revision"`
	Default  spec.CommunicationPolicy            `json:"default"`
	Nodes    map[string]spec.CommunicationPolicy `json:"nodes"`
}

func defaultCommunication(mode string) communicationConfig {
	p, _ := (spec.CommunicationPolicy{Mode: mode}).Resolve()
	return communicationConfig{Revision: 1, Default: p, Nodes: map[string]spec.CommunicationPolicy{}}
}
func (c communicationConfig) effective(id string) spec.CommunicationPolicy {
	if p, ok := c.Nodes[id]; ok {
		return p
	}
	return c.Default
}

type deliveryTrace struct {
	spec.DeliveryReceipt
	Ready    int64 `json:"ready_ms"`
	Ack      int64 `json:"ack_ms"`
	Revision int64 `json:"revision"`
}
type communicationBaseline struct {
	boot      string
	cert      string
	applied   int64
	base      spec.PulseBase
	kernel    *spec.KernelReport
	external  *spec.ExternalServiceReport
	rates     *spec.RateSample
	resources *spec.Resources
	traffic   *spec.ManagementSample
	last      time.Time
	live      map[string]spec.LiveSample
	traces    []deliveryTrace
	pending   *deliveryTrace
}
type communicationRuntime struct {
	events eventHub
	reload atomic.Bool
	// The remaining fields are protected by Server.mu, like exchange.
	queues  map[string]*spec.UsageQueue
	config  communicationConfig
	nodes   map[string]*communicationBaseline
	viewers map[string]map[string]time.Time
}

func (s *Server) ensureCommunication() error {
	t := &s.traffic
	if t.config.Revision != 0 && !t.reload.Swap(false) {
		return nil
	}
	var cfg communicationConfig
	err := persist.Load(s.db, communicationKey, &cfg)
	if errors.Is(err, sql.ErrNoRows) {
		cfg = defaultCommunication("legacy")
	} else if err != nil {
		return err
	}
	if cfg.Revision < 1 {
		return errors.New("节点通信策略版本损坏")
	}
	if cfg.Default, err = cfg.Default.Resolve(); err != nil {
		return err
	}
	for id, p := range cfg.Nodes {
		v, e := p.Resolve()
		if e != nil {
			return e
		}
		cfg.Nodes[id] = v
	}
	if cfg.Nodes == nil {
		cfg.Nodes = map[string]spec.CommunicationPolicy{}
	}
	for _, p := range cfg.Offline {
		if err := p.Validate(); err != nil {
			return err
		}
	}
	t.queues = nil
	t.config = cfg
	return nil
}

func (s *Server) initCommunication() error {
	if err := s.ensureCommunication(); err != nil {
		return err
	}
	s.db.OnCommit = s.managementCommitted
	// A controller restart must not turn a copied recent heartbeat into a
	// live session. Preserve its actual time and history, clear only liveness.
	return s.db.Update(func(tx *sql.Tx) error {
		rows, err := tx.Query("SELECT id,cert<>'',status FROM nodes")
		if err != nil {
			return err
		}
		defer rows.Close()
		stale := map[string]spec.NodeStatus{}
		for rows.Next() {
			var id string
			var enrolled bool
			var raw []byte
			if err := rows.Scan(&id, &enrolled, &raw); err != nil {
				return err
			}
			var st spec.NodeStatus
			if err := decodeNodeStatus(&st, enrolled, raw); err != nil {
				return err
			}
			if st.Online {
				st.Online = false
				stale[id] = st
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for id, st := range stale {
			body, err := json.Marshal(storedNodeStatus{NodeStatus: &st, Restarted: true, Channel: st.ViaWSS})
			if err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE nodes SET status=? WHERE id=?", body, id); err != nil {
				return err
			}
		}
		return nil
	})
}

type communicationChange struct {
	Revision int64                     `json:"revision"`
	Action   string                    `json:"action"`
	Nodes    []string                  `json:"nodes"`
	Policy   *spec.CommunicationPolicy `json:"policy"`
}

func (s *Server) changeCommunication(r *http.Request) (any, error) {
	var cmd communicationChange
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureCommunication(); err != nil {
		return nil, err
	}
	cfg := s.traffic.config
	if cfg.Revision != cmd.Revision {
		return nil, problem(409, "通信策略已改变，请刷新后重试")
	}
	if (cmd.Action == "default") != (len(cmd.Nodes) == 0) || len(cmd.Nodes) > maxManagementStreams ||
		(cmd.Action != "default" && cmd.Action != "override" && cmd.Action != "reset") ||
		(cmd.Action == "reset") != (cmd.Policy == nil) {
		return nil, problem(422, "请选择适用节点和通信策略")
	}
	var policy spec.CommunicationPolicy
	if cmd.Policy != nil {
		p, err := cmd.Policy.Resolve()
		if err != nil {
			return nil, problem(422, err.Error())
		}
		policy = p
	}
	cfg.Revision++
	cfg.Nodes = maps.Clone(cfg.Nodes)
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		targets := make(map[string]bool, len(cur.Catalog.Nodes))
		for _, n := range cur.Catalog.Nodes {
			targets[n.ID] = true
		}
		for _, id := range cmd.Nodes {
			if !targets[id] {
				return problem(422, "节点已删除或重复选择")
			}
			delete(targets, id)
			if cmd.Action == "reset" {
				delete(cfg.Nodes, id)
			} else {
				cfg.Nodes[id] = policy
			}
			persist.Notify(tx, "task", id)
		}
		if cmd.Action == "default" {
			cfg.Default = policy
			for id := range targets {
				if _, set := cfg.Nodes[id]; !set {
					persist.Notify(tx, "task", id)
				}
			}
		}
		if e = persist.Save(tx, communicationKey, cfg); e != nil {
			return e
		}
		return audit(tx, "admin", "communication_"+cmd.Action, policy.Mode+" "+strings.Join(cmd.Nodes, ","))
	})
	if err != nil {
		return nil, err
	}
	s.traffic.config = cfg
	return cfg, nil
}
func pruneCommunication(tx *sql.Tx, removed []string) error {
	if len(removed) == 0 {
		return nil
	}
	var cfg communicationConfig
	err := persist.Load(tx, communicationKey, &cfg)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	changed := false
	for _, id := range removed {
		persist.Notify(tx, "identity", id)
		if _, ok := cfg.Offline[id]; ok {
			delete(cfg.Offline, id)
			changed = true
		}
		if _, e := tx.Exec("DELETE FROM kv WHERE k=?", queuePrefix+id); e != nil {
			return e
		}
		if _, ok := cfg.Nodes[id]; ok {
			delete(cfg.Nodes, id)
			changed = true
		}
		if _, err = tx.Exec("DELETE FROM kv WHERE k=?", communicationMeter+id); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	cfg.Revision++
	return persist.Save(tx, communicationKey, cfg)
}
func (s *Server) communicationHint(id string, drivers []string, billing bool) *spec.Communication {
	if !slices.Contains(drivers, spec.CommunicationFeature) {
		return nil
	}
	p := s.traffic.config.effective(id)
	if p.Mode == "" || p.Mode == "legacy" {
		return nil
	}
	hint := &spec.Communication{Policy: p, Billing: billing, Priority: s.traffic.events.priorityActive(id, time.Now())}
	now := time.Now()
	for svc, exp := range s.traffic.viewers[id] {
		if !now.Before(exp) {
			delete(s.traffic.viewers[id], svc)
			continue
		}
		if svc == "" {
			hint.Live = true
		} else {
			hint.LiveServices = append(hint.LiveServices, svc)
		}
	}
	slices.Sort(hint.LiveServices)
	return hint
}

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v2/node/pulse", s.nodePulse)
		s.adminRoute(mux, "POST /management-traffic", s.changeCommunication)
		s.adminRoute(mux, "POST /management-traffic/offline", s.changeOffline)
	}})
}
