package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

type dockerListeners struct {
	updatecenter.PortPlan
	Managed    bool   `json:"managed"`
	Busy       bool   `json:"busy,omitempty"`
	Result     string `json:"result,omitempty"`
	Message    string `json:"message,omitempty"`
	Panel      uint16 `json:"panel,omitempty"`
	Supervisor string `json:"supervisor,omitempty"`
}
type listenerStage struct {
	ID    string
	Ports updatecenter.PortPlan
	listenerConfig
}

func (s *Server) dockerListeners() *dockerListeners {
	dir := s.options.UpdateBridge
	st, e := updatecenter.Read(dir, updatecenter.Controller)
	if e != nil || st.Mode != updatecenter.Docker {
		if _, err := os.Stat("/.dockerenv"); err == nil && (dir == "" || dir == "/run/hopaxis-update") {
			return &dockerListeners{}
		}
		return nil
	}
	p, err := updatecenter.ReadPorts(dir, st)
	v := &dockerListeners{PortPlan: p.PortPlan, Managed: err == nil, Busy: st.Phase != updatecenter.Idle, Panel: p.Panel, Supervisor: p.Supervisor}
	if len(st.History) > 0 && st.History[0].Action == updatecenter.PublishPorts {
		v.Result = st.History[0].Status
		v.Message = st.History[0].Detail
	}
	return v
}

// Only a published IPv4 wildcard listener is accessible through this
// same-number bridge. Loopback-only and CLI-bound listeners remain local.
func publishedPort(b nodeBinding) uint16 {
	addr, err := netip.ParseAddrPort(b.Address)
	if !b.Enabled || err != nil || addr.Addr() != netip.IPv4Unspecified() {
		return 0
	}
	return addr.Port()
}
func (s *Server) planListeners(tx *sql.Tx, cfg listenerConfig, requested *updatecenter.PortPlan, rebuild bool) (updateIntent, error) {
	var t updateIntent
	v := s.dockerListeners()
	if v == nil || !v.Managed {
		if requested != nil || rebuild {
			return t, problem(409, "宿主监管服务不支持端口发布，请先升级或接入")
		}
		return t, nil
	}
	if v.Busy {
		return t, problem(409, "宿主机任务进行中，请稍后刷新")
	}
	p := v.PortPlan
	if requested != nil {
		p = *requested
	}
	if !p.Valid(v.Panel) || (p.TCP != 0 && (s.options.NodeTCP != "" || publishedPort(cfg.TCP) != p.TCP)) ||
		(p.HTTP != 0 && (s.options.NodeHTTP != "" || publishedPort(cfg.HTTP) != p.HTTP)) {
		return t, problem(422, "请使用 0.0.0.0 和不同的非特权端口，避开面板保留端口")
	}
	if p == v.PortPlan {
		return t, nil
	}
	if !rebuild {
		return t, problem(409, "请确认端口映射和面板短暂中断")
	}
	st, err := s.updateHost()
	if err != nil {
		return t, err
	}
	live, err := updatecenter.ReadPorts(s.options.UpdateBridge, st)
	if err != nil || live.PortPlan != v.PortPlan {
		return t, problem(409, "宿主机端口已变化，请刷新")
	}
	cur, err := current(tx)
	if err != nil {
		return t, err
	}
	if err = s.readyToUpdate(tx, cur.Revision); err != nil {
		return t, err
	}
	return updateIntent{Ticket: identity.Random(), Action: updatecenter.PublishPorts, Target: st.Version, Current: st.Version, Generation: st.Generation,
		Revision: cur.Revision, Expires: time.Now().Add(time.Minute), Ports: p}, nil
}
func (s *Server) stageFile() string { return s.listenerFile() + ".pending" }

// The old file remains the rollback copy until the host records success.
// A failed or interrupted switch always boots the original configuration.
func (s *Server) loadListenerStage(cfg *listenerConfig) error {
	st, e := updatecenter.Read(s.options.UpdateBridge, updatecenter.Controller)
	if e != nil || st.Mode != updatecenter.Docker {
		return nil
	}
	g := &s.links.listeners
	if st.Phase == updatecenter.Recover && st.Task != nil && st.Task.Action == updatecenter.PublishPorts {
		g.pending = st.Task.ID
		g.recovering = true
		return nil
	}
	raw, err := os.ReadFile(s.stageFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || len(raw) > 1<<17 {
		if st.Task == nil || st.Task.Action != updatecenter.PublishPorts {
			return nil
		}
		return errors.New("无法读取待应用的管理监听")
	}
	var stage listenerStage
	if json.Unmarshal(raw, &stage) != nil || stage.ID == "" || stage.TCP.normalize() != nil || stage.HTTP.normalize() != nil {
		if st.Task == nil || st.Task.Action != updatecenter.PublishPorts {
			return nil
		}
		return errors.New("待应用的管理监听配置无效")
	}
	g.pending = stage.ID
	if st.Phase == updatecenter.Switch && st.Task != nil && st.Task.ID == stage.ID && st.Task.Action == updatecenter.PublishPorts && st.Task.PortPlan == stage.Ports {
		*cfg = stage.listenerConfig
		g.candidate = true
	} else if rec, ok := st.Find(stage.ID); ok && rec.Status == "succeeded" && rec.Action == updatecenter.PublishPorts {
		*cfg = stage.listenerConfig
		g.candidate = true
	}
	return nil
}

func (s *Server) reconcileListeners(st updatecenter.Status) error {
	g := &s.links.listeners
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending == "" || st.Phase != updatecenter.Idle || !st.Fresh(time.Now()) {
		return nil
	}
	rec, ok := st.Find(g.pending)
	if !ok {
		if g.deadline.After(time.Now()) {
			return nil
		}
		if _, err := os.Stat(s.stageFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if ok && rec.Action == updatecenter.PublishPorts && rec.Status == "succeeded" {
		if !g.candidate {
			return errors.New("监听变更需要重新启动面板")
		}
		if err := os.Rename(s.stageFile(), s.listenerFile()); err != nil {
			return err
		}
	}
	if err := os.Remove(s.stageFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	g.pending = ""
	g.candidate = false
	g.recovering = false
	return nil
}
func (s *Server) listenerProof(st updatecenter.Status) (bool, error) {
	g := &s.links.listeners
	g.mu.Lock()
	defer g.mu.Unlock()
	if st.Phase == updatecenter.Recover {
		return g.recovering && st.Task.ID == g.pending, nil
	}
	if !g.candidate || st.Task.ID != g.pending {
		return false, nil
	}
	for i, b := range s.bindings(g.cfg) {
		if b.Enabled && g.active[i] == nil {
			return true, errors.New("新管理端口未能监听")
		}
	}
	return true, nil
}

func (s *Server) resumeSetupPorts(intent updateIntent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, e := os.ReadFile(s.stageFile())
	var stage listenerStage
	if e != nil || json.Unmarshal(raw, &stage) != nil || stage.ID != intent.Ticket || stage.Ports != intent.Ports || intent.Action != updatecenter.PublishPorts || intent.Current != s.options.Version || !time.Now().Before(intent.Expires) || s.startup.Required ||
		updatecenter.SubmitPorts(s.options.UpdateBridge, s.options.Version, intent.Ticket, intent.Generation, intent.Ports) != nil {
		_ = audit(s.db, "admin", "setup_ports_cancelled", intent.Ticket)
		return
	}
	s.updates.approved = intent
	s.links.listeners.deadline = intent.Expires
}
