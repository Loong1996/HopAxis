package control

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"golang.org/x/crypto/bcrypt"
)

// Absence means a pre-wizard deployment. Never infer a fresh installation
// from a low revision, empty catalog or the presence of an admin-password file.
const firstSetupKey = "panel/first-setup/v1"

func init() {
	register(module{Settings: "panel-access,panel-ca", Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("GET /setup", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/admin?setup=1", http.StatusSeeOther)
		})
		for pattern, fn := range map[string]func(*PanelSession, *http.Request) (any, error){
			"POST /setup/source":   (*PanelSession).source,
			"GET /setup/status":    (*PanelSession).status,
			"POST /setup/progress": (*PanelSession).progress,
			"POST /setup/finish":   (*PanelSession).finish,
			"GET /panel/status":    (*PanelSession).panelStatus,
			"POST /panel/preview":  (*PanelSession).review,
			"POST /panel/apply":    (*PanelSession).apply,
			"POST /panel/decision": (*PanelSession).decide,
		} {
			s.adminRoute(m, pattern, func(r *http.Request) (any, error) {
				if !s.primaryAdmin(r) || r.TLS == nil {
					return nil, problem(403, "请用主管理员登录 HTTPS 面板")
				}
				if s.options.HAEnabled() && (pattern == "POST /panel/preview" || pattern == "POST /panel/apply" || pattern == "POST /panel/decision") {
					return nil, problem(409, haMaintenance)
				}
				p := s.panelSession(r)
				if p == nil {
					return nil, problem(409, "当前运行方式未接入管理服务重开机制")
				}
				return fn(p, r)
			})
		}
	}})
}

func setupPending(db persist.DB) (bool, error) {
	var pending bool
	err := persist.Load(db, firstSetupKey, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return pending, err
}
func (p *PanelSession) status(r *http.Request) (any, error) {
	pending, e := setupPending(p.s.db)
	if e != nil {
		return nil, e
	}
	factor, e := readAdminFactor(p.s.db)
	if e != nil {
		return nil, e
	}
	draft, err := setupDraft(p.s.db)
	if err != nil {
		return nil, err
	}
	return map[string]any{"reuse": p.s.offerReuse(), "pending": pending, "trial": p.trial != nil, "otp": factor.Mode == "enabled", "defaults": p.s.startup, "draft": draft, "zones": setupZones}, nil
}
func (s *Server) panelReady(tx *sql.Tx, revision int64) error {
	if s.options.UpdateBridge != "" {
		if h, e := updatecenter.Read(s.options.UpdateBridge, updatecenter.Controller); e == nil && h.Fresh(time.Now()) && h.Phase != updatecenter.Idle {
			return problem(409, "请等待版本更新完成")
		}
	}
	return s.readyToUpdate(tx, revision)
}

func (p *PanelSession) finish(r *http.Request) (any, error) {
	var q struct {
		lifecycleApproval
		First     bool            `json:"first_setup"`
		Listeners *listenerChange `json:"listeners,omitempty"`
		New       string          `json:"new_password"`
		Revision  int64           `json:"revision"`
		Pending   bool            `json:"pending"`
		Driver    string          `json:"driver"`
		Profile   string          `json:"profile"`
		Apps      int64           `json:"apps_revision"`
		Selection *setupSelection `json:"selection,omitempty"`
		Sequence  int64           `json:"sequence,omitempty"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if q.New != "" || p.s.startup.Required || q.Selection == nil {
		if strings.TrimSpace(q.New) != q.New || len(q.New) < 12 || len(q.New) > 72 || q.New == q.Password {
			return nil, problem(422, "请设置与原口令不同的 12 至 72 字节新密码，首尾不留空白")
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.s
	s.apps.gate.Lock()
	defer s.apps.gate.Unlock()
	d := &s.database
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := p.available(); e != nil {
		return nil, e
	}
	if p.trial != nil || s.apps.value.Load().Revision != q.Apps {
		return nil, problem(409, "请先确认管理入口并重新核对应用选择")
	}
	target, _, err := s.db.Primary()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err != nil || target.Driver != q.Driver || target.Name != q.Profile || s.db.VerifyPrimary(ctx) != nil {
		return nil, problem(409, "运行主库或绑定已变化，请重新检测")
	}
	first := q.First && s.startup.Required && q.Pending && q.Selection != nil
	if (q.First || q.Listeners != nil) && !first {
		return nil, problem(403, "仅首次初始化可用")
	}
	if q.New != "" && s.sameAdminPassword(q.New) {
		return nil, problem(422, "新密码须与当前密码不同。")
	}
	finish := func(tx *sql.Tx) error {
		if e := s.panelReady(tx, q.Revision); e != nil {
			return e
		}
		pending, e := setupPending(tx)
		if e != nil {
			return e
		}
		if pending != q.Pending {
			return problem(409, "初始化状态已改变，请刷新")
		}
		var c credentials
		if e = persist.Load(tx, "auth", &c); e != nil {
			return e
		}
		if c.Root != s.auth.Root || !bytes.Equal(c.PasswordHash, s.auth.PasswordHash) {
			return problem(409, "控制器身份已变化，请重新登录")
		}
		if e = s.applyStartup(tx, q.Selection, q.Sequence); e != nil {
			return e
		}
		if q.New != "" {
			c.PasswordHash, e = bcrypt.GenerateFromPassword([]byte(q.New), 12)
			if e != nil {
				return e
			}
			if e = resetRecovery(tx, c, q.New); e != nil {
				return e
			}
			if e = persist.Save(tx, "auth", c); e != nil {
				return e
			}
			if e = audit(tx, "admin", "password", "admin"); e != nil {
				return e
			}
		}
		if e = persist.Save(tx, firstSetupKey, false); e != nil {
			return e
		}
		return audit(tx, "admin", "setup_complete", target.Driver)
	}
	committed := false
	if first {
		session := browserHash(r, cookieName)
		run := func(prepare func(*sql.Tx) error, after func()) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if r.TLS == nil || !time.Now().Before(s.sessions[session]) {
				return problem(401, "请重新登录")
			}
			e := s.db.Update(func(tx *sql.Tx) error {
				if prepare != nil {
					if e := prepare(tx); e != nil {
						return e
					}
				}
				return finish(tx)
			})
			if e == nil {
				committed = true
				if after != nil {
					after()
				}
			}
			return e
		}
		if q.Listeners != nil {
			_, err = s.applyListeners(*q.Listeners, p.host, run)
		} else {
			err = run(nil, nil)
		}
	} else {
		err = s.approveLifecycle(r, q.lifecycleApproval, finish)
	}
	if err != nil {
		if committed {
			p.restart()
			return map[string]bool{"relogin": true, "port_error": true}, nil
		}
		return nil, err
	}
	// Reopen from committed credentials. The old handler never observes
	// a changed hash while a concurrent bcrypt check is in flight.
	p.restart()
	return map[string]bool{"relogin": true}, nil
}
