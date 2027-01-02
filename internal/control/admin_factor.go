package control

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/pquerna/otp/totp"
	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/crypto/bcrypt"
)

const adminFactorKey = "admin-factor/v1"

// Only the confirmed credential is backed up. Setup secrets and tickets live
// in memory and are valid only for the requesting administrator session.
type adminFactor struct {
	Mode     string
	Secret   string
	LastStep int64
	Recovery []string
}

func readAdminFactor(db persist.DB) (adminFactor, error) {
	var f adminFactor
	err := persist.Load(db, adminFactorKey, &f)
	if errors.Is(err, sql.ErrNoRows) {
		return adminFactor{Mode: "disabled"}, nil
	}
	if err != nil {
		return f, err
	}
	disabled := f.Mode == "disabled" && f.Secret == "" && len(f.Recovery) == 0 && f.LastStep == 0
	enabled := f.Mode == "enabled" && f.Secret != "" && f.LastStep > 0
	if !enabled && !disabled {
		return f, errors.New("管理员两步验证状态异常，已拒绝登录")
	}
	return f, nil
}

func (f *adminFactor) issueCodes() []string {
	codes := make([]string, 8)
	f.Recovery = make([]string, len(codes))
	for i := range codes {
		codes[i] = identity.Random()
		f.Recovery[i] = identity.Hash(codes[i])
	}
	return codes
}

func (f *adminFactor) consume(tx *sql.Tx, code string) error {
	code = strings.TrimSpace(code)
	if step := matchedStep(f.Secret, code, time.Now()); step > f.LastStep {
		f.LastStep = step
		return nil
	}
	if len(code) >= 24 && len(code) <= 80 {
		hash := identity.Hash(code)
		match := -1
		for i, v := range f.Recovery {
			if identity.Matches(hash, v) {
				match = i
			}
		}
		if match >= 0 {
			f.Recovery = append(f.Recovery[:match], f.Recovery[match+1:]...)
			return audit(tx, "admin", "admin_recovery_used", "admin")
		}
	}
	return problem(403, "请等待 6 位动态码刷新，或输入未使用的恢复码")
}

// Called with s.mu held, after checking the password and session capacity.
// Never publish a session before the factor consumption and audit commit.
func (s *Server) confirmAdminLogin(ip, code string, password ...string) error {
	return s.db.Update(func(tx *sql.Tx) error {
		f, err := readAdminFactor(tx)
		if err != nil {
			return err
		}
		if f.Mode == "enabled" {
			if strings.TrimSpace(code) == "" {
				return problem(http.StatusPreconditionRequired, "请输入验证器动态码或一次性恢复码")
			}
			if err = f.consume(tx, code); err != nil {
				return err
			}
			if err = persist.Save(tx, adminFactorKey, f); err != nil {
				return err
			}
		}
		if len(password) == 1 {
			if e := s.ensureRecovery(tx, password[0]); e != nil {
				return e
			}
		}
		return audit(tx, "admin", "login", ip)
	})
}

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		var setup flowStore
		s.adminRoute(mux, "GET /admin/factor", func(r *http.Request) (any, error) {
			f, err := readAdminFactor(s.db)
			if err != nil {
				return nil, err
			}
			return map[string]any{"enabled": f.Mode == "enabled", "remaining": len(f.Recovery)}, nil
		})
		for _, action := range []string{"setup", "enable", "disable", "rotate"} {
			s.adminRoute(mux, "POST /admin/factor/"+action, func(r *http.Request) (any, error) {
				return s.manageAdminFactor(&setup, r, action)
			})
		}
	}})
}

func (s *Server) manageAdminFactor(setup *flowStore, r *http.Request, action string) (any, error) {
	var req struct {
		First    bool   `json:"first_setup"`
		Password string `json:"password"`
		OTP      string `json:"otp"`
		Ticket   string `json:"ticket"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	session := browserHash(r, cookieName)
	if !s.factorAttempt("admin:" + session) {
		return nil, problem(429, "验证次数过多，请稍后重试")
	}
	first := req.First && action == "setup" && s.startup.Required && s.panelSession(r) != nil && r.TLS != nil
	if req.First && !first {
		return nil, problem(403, "仅首次初始化可用")
	}
	reuse := !first && action != "enable" && sessionMode(r, req.Password, req.OTP)
	if !reuse && !first && action != "enable" && (len(req.Password) > 72 || bcrypt.CompareHashAndPassword(s.auth.PasswordHash, []byte(req.Password)) != nil) {
		return nil, problem(403, "管理密码错误")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// A successful change in another session can revoke this request while
	// bcrypt runs. Recheck under the same lock used by login and logout.
	if !time.Now().Before(s.sessions[session]) {
		return nil, problem(401, "管理员会话已过期，请重新登录")
	}
	if reuse {
		if err := s.checkVerification(session, true); err != nil {
			return nil, err
		}
	}
	if action == "setup" {
		f, err := readAdminFactor(s.db)
		if err != nil {
			return nil, err
		}
		if f.Mode == "enabled" {
			return nil, problem(409, "管理员两步验证已开启")
		}
		key, err := totp.Generate(totp.GenerateOpts{Issuer: "HopAxis", AccountName: "admin"})
		if err != nil {
			return nil, err
		}
		ticket := identity.Random()
		if !setup.put(session, externalFlow{Nonce: key.Secret(), Verifier: identity.Hash(ticket), Expires: time.Now().Add(5 * time.Minute)}) {
			return nil, problem(429, "操作过于频繁，请稍后重试")
		}
		if first {
			pending, e := setupPending(s.db)
			if e != nil || !pending {
				return nil, problem(409, "初始化状态已改变，请刷新")
			}
			qr, e := qrcode.New(key.URL(), qrcode.Medium)
			if e != nil {
				return nil, e
			}
			return map[string]any{"secret": key.Secret(), "ticket": ticket, "matrix": qr.Bitmap()}, nil
		}
		return map[string]string{"secret": key.Secret(), "ticket": ticket}, nil
	}

	var codes []string
	err := s.db.Update(func(tx *sql.Tx) error {
		f, err := readAdminFactor(tx)
		if err != nil {
			return err
		}
		switch action {
		case "enable":
			if f.Mode == "enabled" {
				return problem(409, "管理员两步验证已开启")
			}
			pending, ok := setup.take(session, false)
			if !ok || !identity.Matches(pending.Verifier, identity.Hash(req.Ticket)) {
				return problem(403, "设置请求已失效，请重新设置验证器")
			}
			step := matchedStep(pending.Nonce, strings.TrimSpace(req.OTP), time.Now())
			if step < 0 {
				return problem(403, "动态码无效，请检查时间或等待下一次刷新")
			}
			f = adminFactor{Mode: "enabled", Secret: pending.Nonce, LastStep: step}
			codes = f.issueCodes()
		case "rotate", "disable":
			if f.Mode != "enabled" {
				return problem(409, "管理员两步验证尚未开启")
			}
			if !reuse {
				if err = f.consume(tx, req.OTP); err != nil {
					return err
				}
			}
			if action == "disable" {
				f = adminFactor{Mode: "disabled"}
			} else {
				codes = f.issueCodes()
			}
		default:
			return problem(400, "无效的设置操作")
		}
		if err = persist.Save(tx, adminFactorKey, f); err != nil {
			return err
		}
		return audit(tx, "admin", "admin_factor_"+action, "admin")
	})
	if err != nil {
		return nil, err
	}
	setup.take(session, true)
	clear(s.verified)
	for id := range s.sessions {
		if id != session {
			delete(s.sessions, id)
		}
	}
	if action != "setup" {
		s.stopRecovery("factor_changed")
	}
	if codes != nil {
		return map[string]any{"recovery": codes}, nil
	}
	return nil, nil
}
