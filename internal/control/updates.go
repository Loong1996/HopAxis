package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"golang.org/x/crypto/bcrypt"
)

const updatePreferencesKey = "controller/updates/v1"
const updateCheckInterval = 12 * time.Hour

type updateSettings struct {
	Source    string               `json:"source_id,omitempty"`
	Auto      bool                 `json:"automatic"`
	Revision  int64                `json:"revision"`
	Checked   time.Time            `json:"checked_at"`
	LastError string               `json:"error,omitempty"`
	Release   updatecenter.Release `json:"release"`
}

type updateIntent struct {
	SyncHost   bool                  `json:"sync_host,omitempty"`
	Ports      updatecenter.PortPlan `json:"-"`
	Ticket     string                `json:"ticket"`
	Action     string                `json:"action"`
	Target     string                `json:"version"`
	Current    string                `json:"current"`
	Expires    time.Time             `json:"expires"`
	Revision   int64                 `json:"revision"`
	MFA        bool                  `json:"mfa"`
	Generation string                `json:"-"`
	Session    string                `json:"-"`
}
type updateRuntime struct {
	indicator atomic.Pointer[string]
	notice    atomic.Pointer[string]
	mobile    atomic.Pointer[updatecenter.Release]
	checking  sync.Mutex
	lastCheck time.Time
	// Guarded by Server.mu.
	tickets  map[string]updateIntent
	approved updateIntent
	// Guarded by handoff.gate, like retirement.
	draining bool
}

func init() {
	register(module{Routes: (*Server).updateRoutes, Run: func(ctx context.Context, s *Server) {
		timer := time.NewTimer(8 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if cfg, err := s.visibleUpdateSettings(); err == nil && cfg.Auto && s.indexMode() != "manual" && time.Since(cfg.Checked) >= updateCheckInterval {
					_, _ = s.checkUpdates(ctx, true)
				}
				timer.Reset(time.Minute)
			}
		}
	}})
}

// Only a new online installation can choose this default. Never turn a
// previously disabled check back on during an upgrade, restart or restore.
func (s *Server) initUpdateSettings(tx persist.DB) error {
	if os.Getenv("HOPAXIS_AUTO_CHECK") != "1" || s.indexMode() == "manual" || !updatecenter.ValidVersion(s.options.Version) {
		return nil
	}
	return persist.Save(tx, updatePreferencesKey, updateSettings{Revision: 1, Auto: true, Source: s.indexID()})
}

func loadUpdateSettings(db persist.DB) (updateSettings, error) {
	var c updateSettings
	e := persist.Load(db, updatePreferencesKey, &c)
	if errors.Is(e, sql.ErrNoRows) {
		return updateSettings{Revision: 1}, nil
	}
	return c, e
}

func (s *Server) indexMode() string {
	idx := s.releaseIndex()
	switch {
	case s.options.UpdateDir != "":
		return "offline"
	case idx.URL != "":
		return "index"
	case idx.MirrorOnly == "1":
		return "manual"
	default:
		return "github"
	}
}

func (s *Server) indexID() string {
	idx := s.releaseIndex()
	return identity.Hash(s.indexMode() + "\n" + s.options.UpdateDir + "\n" + idx.URL + "\n" + idx.MirrorOnly)
}

// Configuration can change on restart. Retain the operator's opt-in and
// settings revision, but never reuse metadata from a different index.
func (s *Server) visibleUpdateSettings() (updateSettings, error) {
	cfg, err := loadUpdateSettings(s.db)
	if err == nil && (cfg.Source != s.indexID() || s.indexMode() == "manual") {
		cfg = updateSettings{Revision: cfg.Revision, Auto: cfg.Auto}
	}
	return cfg, err
}

// Only a successful check against this index can produce a green dot.
// A dedicated heading/marker avoids classifying ordinary prose as urgent.
func (s *Server) releaseState(cfg updateSettings) string {
	if cfg.LastError != "" || cfg.Checked.IsZero() || !updatecenter.ValidVersion(cfg.Release.Version) || !updatecenter.ValidVersion(s.options.Version) || s.indexMode() == "manual" {
		return "unknown"
	}
	if cfg.Release.Version == s.options.Version {
		return "current"
	}
	if !updatecenter.Newer(cfg.Release.Version, s.options.Version) {
		return "unknown"
	}
	for _, line := range strings.Split(cfg.Release.Notes, "\n") {
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "## 重要功能更新", "## important update", "<!-- hopaxis:important -->":
			return "important"
		}
	}
	return "available"
}
func (s *Server) updateBadge(cfg updateSettings) {
	state := s.releaseState(cfg)
	s.updates.indicator.Store(&state)
	var notice string
	if updatecenter.Newer(cfg.Release.Version, s.options.Version) {
		notice = cfg.Release.Version
	}
	s.updates.notice.Store(&notice)
	var mobile updatecenter.Release
	if s.indexMode() == "github" && cfg.LastError == "" && updatecenter.ValidVersion(cfg.Release.Version) {
		mobile = cfg.Release
	}
	s.updates.mobile.Store(&mobile)
}

func (s *Server) updateInfo() (any, error) {
	cfg, err := s.visibleUpdateSettings()
	if err != nil {
		return nil, err
	}
	st, err := updatecenter.Read(s.options.UpdateBridge, updatecenter.Controller)
	on := err == nil && st.Fresh(time.Now())
	if err != nil {
		st = updatecenter.Status{Role: updatecenter.Controller}
	}
	ports, _ := updatecenter.ReadPorts(s.options.UpdateBridge, st)
	st.Challenge, st.Generation = "", ""
	if st.Task != nil {
		st.Task.Generation = ""
	}
	mode := s.indexMode()
	cfg.Source = ""
	s.mu.Lock()
	approval := s.updates.approved
	s.mu.Unlock()
	submitted := ""
	if on && st.Task == nil && approval.Ticket != "" && time.Now().Before(approval.Expires) {
		if _, done := st.Find(approval.Ticket); !done {
			submitted = approval.Ticket
		}
	}
	return map[string]any{"release_state": s.releaseState(cfg), "sync_host": ports.SyncHost, "supervisor": ports.Supervisor, "settings": cfg, "host": st, "connected": on, "submitted": submitted,
		"current": s.options.Version, "available": updatecenter.Newer(cfg.Release.Version, s.options.Version),
		"external_db": s.db.External(), "index": mode, "supported": updatecenter.ValidVersion(s.options.Version)}, nil
}

func (s *Server) checkUpdates(ctx context.Context, automatic bool) (any, error) {
	if s.indexMode() == "manual" {
		return nil, problem(422, "禁止回源时，请配置 HTTPS 版本索引或离线目录")
	}
	if !s.updates.checking.TryLock() {
		return nil, problem(409, "正在检查新版本，请稍后再试")
	}
	defer s.updates.checking.Unlock()
	cfg, err := s.visibleUpdateSettings()
	if err != nil {
		return nil, err
	}
	if automatic && (!cfg.Auto || time.Since(cfg.Checked) < updateCheckInterval) {
		return nil, nil
	}
	if time.Since(s.updates.lastCheck) < 5*time.Second {
		return nil, problem(429, "版本检查过于频繁，请稍后重试")
	}
	s.updates.lastCheck = time.Now()
	release, queryErr := s.releaseIndex().Check(ctx, s.options.UpdateDir)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		latest, e := loadUpdateSettings(tx)
		if e != nil {
			return e
		}
		if automatic && !latest.Auto {
			return nil
		}
		if latest.Source != s.indexID() {
			latest.Release = updatecenter.Release{}
			latest.Source = s.indexID()
		}
		latest.Checked = time.Now().UTC()
		latest.LastError = ""
		if queryErr != nil {
			latest.LastError = queryErr.Error()
		} else {
			latest.Release = release
		}
		cfg = latest
		if err := persist.Save(tx, updatePreferencesKey, latest); err != nil {
			return err
		}
		if automatic {
			return nil
		}
		return audit(tx, "admin", "update_check", release.Version)
	})
	if err != nil {
		return nil, err
	}
	s.updateBadge(cfg)
	return s.updateInfo()
}

func (s *Server) updateRoutes(mux *http.ServeMux) {
	// Public clients only get sanitized release metadata. No remote request
	// or DB read is triggered by checking a phone for updates.
	mux.HandleFunc("GET /api/v2/public/mobile", func(w http.ResponseWriter, r *http.Request) {
		info := map[string]string{}
		// Old Android clients reject unknown fields and only understand signed builds.
		w.Header().Add("Vary", "X-HopAxis-Platform")
		android := r.Header.Get("X-HopAxis-Platform") == "android"
		if m := s.updates.mobile.Load(); m != nil && (m.Android || m.IOS || android && m.AndroidUnsigned) {
			if android && m.AndroidUnsigned {
				info["android_unsigned"] = m.Version
			}
			info["version"] = m.Version
			info["url"] = "https://github.com/Loong1996/HopAxis/releases/tag/" + m.Version
			if m.Android {
				info["android"] = m.Version
			}
			if m.IOS {
				info["ios"] = m.Version
			}
		}
		write(w, info, nil)
	})
	s.adminRoute(mux, "GET /updates", func(r *http.Request) (any, error) { return s.updateInfo() })
	s.adminRoute(mux, "POST /updates/check", func(r *http.Request) (any, error) {
		var empty struct{}
		if err := decode(r, &empty); err != nil {
			return nil, err
		}
		return s.checkUpdates(r.Context(), false)
	})
	s.adminRoute(mux, "POST /updates/settings", func(r *http.Request) (any, error) {
		var req struct {
			Automatic *bool `json:"automatic"`
			Revision  int64 `json:"revision"`
		}
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		if req.Automatic == nil {
			return nil, problem(422, "请确认是否启用自动版本检查")
		}
		if *req.Automatic && s.indexMode() == "manual" {
			return nil, problem(422, "禁止回源时，请配置 HTTPS 版本索引或离线目录")
		}
		s.mu.Lock()
		if !time.Now().Before(s.sessions[browserHash(r, cookieName)]) {
			s.mu.Unlock()
			return nil, problem(401, "管理员会话已过期")
		}
		err := s.db.Update(func(tx *sql.Tx) error {
			cfg, e := loadUpdateSettings(tx)
			if e != nil {
				return e
			}
			if cfg.Revision != req.Revision {
				return problem(409, "版本检查设置已更改，请刷新后再试")
			}
			cfg.Auto = *req.Automatic
			cfg.Revision++
			if e = persist.Save(tx, updatePreferencesKey, cfg); e != nil {
				return e
			}
			return audit(tx, "admin", "update_auto", fmt.Sprint(cfg.Auto))
		})
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return s.updateInfo()
	})
	s.adminRoute(mux, "POST /updates/preview", s.updatePreview)
	s.adminRoute(mux, "POST /updates/apply", s.applyUpdate)
}

// The same checks are repeated before the backup after the download finishes.
func (s *Server) readyToUpdate(db persist.DB, revision int64) error {
	if e := ensureNoWaves(db); e != nil {
		return e
	}
	d, err := active(db)
	if err != nil {
		return err
	}
	if d.Job.ID != "" {
		return problem(409, "有未完成的线路作业，请等待下发或回退完成")
	}
	cur, err := current(db)
	if err != nil {
		return err
	}
	if cur.Revision != revision {
		return problem(409, "线路配置已更改，请重新核对")
	}
	var pending int
	if err = db.QueryRow("SELECT count(*) FROM maintenance WHERE status='pending' AND expires>?", time.Now().Unix()).Scan(&pending); err != nil {
		return err
	}
	ssh, err := pendingSSH(db)
	if err != nil {
		return err
	}
	if pending > 0 || len(ssh) > 0 {
		return problem(409, "节点维护尚未完成，请稍后再试")
	}
	if s.db.External() && externalSnapshot == nil {
		return problem(409, "外部主库缺少可用的升级备份服务")
	}
	return nil
}

func (s *Server) updateHost() (updatecenter.Status, error) {
	h, err := updatecenter.Read(s.options.UpdateBridge, updatecenter.Controller)
	if err != nil || !h.Fresh(time.Now()) {
		return h, problem(409, updatecenter.ErrUnavailable.Error())
	}
	if h.Phase != updatecenter.Idle {
		return h, problem(409, updatecenter.ErrBusy.Error())
	}
	if h.Version != s.options.Version || !updatecenter.ValidVersion(h.Version) {
		return h, problem(409, updatecenter.ErrStale.Error())
	}
	return h, nil
}
func (s *Server) updatePreview(r *http.Request) (any, error) {
	var req struct {
		Action   string `json:"action"`
		Version  string `json:"version"`
		Revision *int64 `json:"revision"`
		Current  string `json:"current"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h, err := s.updateHost()
	if err != nil {
		return nil, err
	}
	if req.Revision == nil || req.Current != h.Version {
		return nil, problem(409, "当前版本已更改，请刷新后重试")
	}
	switch req.Action {
	case "upgrade":
		if !updatecenter.Newer(req.Version, h.Version) {
			return nil, problem(422, "请选择高于当前版本的 v2.x.y 正式版")
		}
	case "downgrade":
		if !updatecenter.Newer(h.Version, req.Version) || !updatecenter.HistoryTarget(req.Version) {
			return nil, problem(422, "请选择 v2.2.0 起低于当前版本的正式版")
		}
	case "rollback":
		if !updatecenter.ValidVersion(h.Previous) || req.Version != h.Previous || h.Previous == h.Version {
			return nil, problem(409, "上一版本不可用，请刷新")
		}
	default:
		return nil, problem(422, "无效的更新操作")
	}
	if req.Action == "rollback" || req.Action == "downgrade" {
		if e := s.guardControllerTarget(s.db, req.Version); e != nil {
			return nil, e
		}
	}
	if err = s.readyToUpdate(s.db, *req.Revision); err != nil {
		return nil, err
	}
	factor, err := readAdminFactor(s.db)
	if err != nil {
		return nil, err
	}
	session := browserHash(r, cookieName)
	now := time.Now()
	if !now.Before(s.sessions[session]) {
		return nil, problem(401, "管理员会话已过期")
	}
	ticket := updateIntent{Ticket: identity.Random(), Action: req.Action, Target: req.Version, Current: h.Version, Expires: now.Add(2 * time.Minute).UTC(), Revision: *req.Revision,
		Session: session, Generation: h.Generation, MFA: factor.Mode == "enabled"}
	if req.Action == "upgrade" {
		ports, _ := updatecenter.ReadPorts(s.options.UpdateBridge, h)
		ticket.SyncHost = ports.SyncHost
	}
	if s.updates.tickets == nil {
		s.updates.tickets = make(map[string]updateIntent)
	}
	for k, v := range s.updates.tickets {
		if !now.Before(v.Expires) {
			delete(s.updates.tickets, k)
		}
	}
	s.updates.tickets[session] = ticket
	return ticket, nil
}
func (s *Server) submitUpdate(preview updateIntent) error {
	if preview.SyncHost {
		return updatecenter.SubmitHostUpgrade(s.options.UpdateBridge, preview.Current, preview.Target, preview.Ticket, preview.Generation)
	}
	return updatecenter.Submit(s.options.UpdateBridge, updatecenter.Controller, preview.Current, preview.Action, preview.Target, preview.Ticket, preview.Generation)
}

func (s *Server) applyUpdate(r *http.Request) (any, error) {
	var req struct {
		SyncHost *bool  `json:"sync_host"`
		Ticket   string `json:"ticket"`
		Password string `json:"password"`
		OTP      string `json:"otp"`
		Confirm  bool   `json:"confirm"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if !req.Confirm || req.Ticket == "" {
		return nil, problem(422, "需要确认本次切换与短暂中断")
	}
	session := browserHash(r, cookieName)
	if !s.factorAttempt("admin-update:" + session) {
		return nil, problem(429, "验证次数过多，请稍后重试")
	}
	if len(req.Password) > 72 || bcrypt.CompareHashAndPassword(s.auth.PasswordHash, []byte(req.Password)) != nil {
		return nil, problem(403, "管理密码错误")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if !now.Before(s.sessions[session]) {
		return nil, problem(401, "管理员会话已过期")
	}
	preview, ok := s.updates.tickets[session]
	if !ok || !identity.Matches(preview.Ticket, req.Ticket) || !now.Before(preview.Expires) {
		return nil, problem(409, "授权已失效，请重新预览")
	}
	h, e := s.updateHost()
	if e != nil {
		return nil, e
	}
	if req.SyncHost != nil {
		preview.SyncHost = *req.SyncHost
	}
	if preview.SyncHost {
		p, e := updatecenter.ReadPorts(s.options.UpdateBridge, h)
		if preview.Action != "upgrade" || e != nil || !p.SyncHost {
			return nil, problem(409, "请先补装独立宿主命令和监管服务")
		}
	}
	if preview.Generation != h.Generation || preview.Current != h.Version {
		return nil, problem(409, updatecenter.ErrStale.Error())
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		if preview.Action == "rollback" || preview.Action == "downgrade" {
			if e := s.guardControllerTarget(tx, preview.Target); e != nil {
				return e
			}
		}
		if err := s.readyToUpdate(tx, preview.Revision); err != nil {
			return err
		}
		factor, err := readAdminFactor(tx)
		if err != nil {
			return err
		}
		if factor.Mode == "enabled" {
			if err = factor.consume(tx, req.OTP); err != nil {
				return err
			}
			if err = persist.Save(tx, adminFactorKey, factor); err != nil {
				return err
			}
		}
		if preview.SyncHost {
			if e := audit(tx, "admin", "host_sync", preview.Ticket); e != nil {
				return e
			}
		}
		return audit(tx, "admin", "controller_"+preview.Action, preview.Current+" → "+preview.Target+" / "+preview.Ticket)
	}); err != nil {
		return nil, err
	}
	delete(s.updates.tickets, session)
	if err := s.submitUpdate(preview); err != nil {
		_ = audit(s.db, "admin", "controller_update_not_queued", preview.Ticket)
		return nil, problem(409, err.Error())
	}
	s.updates.approved = preview
	return map[string]any{"id": preview.Ticket, "status": "queued", "target": preview.Target}, nil
}

var externalSnapshot func(*Server, context.Context, string) (string, error)

// WatchUpdates runs outside the module workers so quiescing them cannot wait
// for the very goroutine taking the snapshot. The CLI joins it before Close.
func (s *Server) WatchUpdates(ctx context.Context, healthy func() bool) {
	if s.options.UpdateBridge == "" {
		return
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			dir := s.options.UpdateBridge
			h, err := updatecenter.Read(dir, updatecenter.Controller)
			if s.updates.draining && (err != nil || !h.Fresh(time.Now()) || h.Phase == updatecenter.Idle || h.Phase == updatecenter.Blocked || h.Phase == updatecenter.Recover) {
				s.handoff.gate.Lock()
				if s.updates.draining && !s.handoff.stopped {
					s.startWorkers()
					s.updates.draining = false
				}
				s.handoff.gate.Unlock()
			}
			if err == nil && h.Phase == updatecenter.Idle {
				if e := s.reconcileListeners(h); e != nil {
					log.Printf("保存管理监听失败: %v", e)
				}
			}
			if err != nil || !h.CanProve(dir, s.options.Version) {
				continue
			}
			var backup string
			if h.Phase == updatecenter.Prepare {
				backup, err = s.prepareRestart(ctx, h)
				if fresh, e := updatecenter.Read(dir, updatecenter.Controller); e == nil && fresh.Challenge == h.Challenge {
					h = fresh
				}
			} else if !healthy() {
				continue
			} else if h.Task.Action == updatecenter.PublishPorts {
				ready, e := s.listenerProof(h)
				if !ready {
					continue
				}
				err = e
			}
			if err != nil {
				log.Printf("控制器切换前检查失败: %v", err)
			}
			if e := updatecenter.Acknowledge(dir, h, s.options.Version, backup, err); e != nil {
				log.Printf("更新服务回执失败: %v", e)
			}
		}
	}
}
func (s *Server) prepareRestart(parent context.Context, h updatecenter.Status) (backup string, err error) {
	s.handoff.gate.Lock()
	defer s.handoff.gate.Unlock()
	if s.handoff.stopped || s.updates.draining {
		return "", errors.New("正在交接或切换")
	}
	s.mu.Lock()
	ticket := s.updates.approved
	s.mu.Unlock()
	if h.Task == nil || ticket.Ticket != h.Task.ID || ticket.Action != h.Task.Action || ticket.Target != h.Task.Target || ticket.Generation != h.Task.Generation || ticket.Ports != h.Task.PortPlan || ticket.SyncHost != h.Task.SyncHost {
		return "", errors.New("未取得本机管理员的切换确认")
	}
	// Check the supervisor challenge before quiescing or creating any
	// backup. A stale poll must not consume the transaction's backup name.
	approved := func() bool {
		latest, e := updatecenter.Read(s.options.UpdateBridge, updatecenter.Controller)
		return e == nil && latest.Phase == updatecenter.Prepare && latest.Task != nil && *latest.Task == *h.Task && latest.Challenge == h.Challenge && latest.Fresh(time.Now())
	}
	if !approved() {
		return "", errors.New("更新请求已失效，未停止服务")
	}
	s.updates.draining = true
	s.drainFencedWorkers()
	defer func() {
		if err != nil && parent.Err() == nil {
			s.startWorkers()
			s.updates.draining = false
		}
	}()
	// The host may have timed out or withdrawn its request while workers
	// stopped. Recheck before creating any backup, as well as after it.
	if !approved() {
		return "", errors.New("等待后台任务结束时更新授权发生变化，已取消切换")
	}
	if ticket.Action == "rollback" || ticket.Action == "downgrade" {
		if e := s.guardControllerTarget(s.db, ticket.Target); e != nil {
			return "", e
		}
	}
	if err = s.readyToUpdate(s.db, ticket.Revision); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, 70*time.Second)
	defer cancel()
	if s.db.External() {
		backup, err = externalSnapshot(s, ctx, ticket.Ticket)
	} else {
		backup, err = updatecenter.SQLiteBackup(ctx, s.db.DB, s.options.DataDir, updatecenter.Controller, ticket.Ticket)
	}
	if err != nil {
		return "", err
	}
	if !approved() {
		return "", errors.New("更新授权已过期")
	}
	if err = audit(s.db, "admin", "controller_update_backup", backup); err != nil {
		return "", err
	}
	return backup, nil
}
