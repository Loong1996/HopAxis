package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type emailChallenge struct {
	VerificationID   string `json:"verification_id,omitempty"`
	VerificationCode string `json:"verification_code,omitempty"`
}

type securityCodeRequest struct {
	portalChallenge
	Purpose  string `json:"purpose"`
	Email    string `json:"email"`
	Channel  string `json:"channel"`
	Account  string `json:"account"`
	Password string `json:"password"`
}

func (s *Server) authMailAvailable() bool {
	if s.portalAuth.send != nil {
		return true
	}
	if !s.appEnabled("notifications") {
		return false
	}
	c, err := loadNotices(s.db)
	smtp := c.find("smtp")
	return err == nil && smtp.Enabled && smtp.Destination.Validate() == nil
}
func (s *Server) authTelegramAvailable() bool {
	return s.appEnabled("bots") && (s.botToken("telegram") != "" || s.portalAuth.send != nil)
}
func (s *Server) sendPortalCode(ctx context.Context, kind, to, msg string) error {
	return s.sendPortalMessage(ctx, kind, to, "", msg)
}
func (s *Server) sendPortalMessage(ctx context.Context, kind, to, subject, msg string) error {
	if s.portalAuth.send != nil {
		if subject != "" {
			msg = subject + "\n\n" + msg
		}
		return s.portalAuth.send(ctx, kind, to, msg)
	}
	if kind == "telegram" && s.authTelegramAvailable() {
		return s.deliverPrivateBot(ctx, kind, to, msg)
	}
	if kind == "email" && s.appEnabled("notifications") {
		c, e := loadNotices(s.db)
		dest := c.find("smtp")
		if e == nil && dest.Enabled {
			dest.Destination.Recipient = to
			return dest.Destination.Deliver(ctx, subject, msg)
		}
	}
	return errors.New("未配置安全验证通道")
}
func securityCodeKey(purpose, email string) string {
	return "code/" + purpose + "/" + identity.Hash(email)
}

// Mail/DM delivery never runs in the SQL transaction and never discloses
// account existence via a request-dependent SMTP or network round trip.
func (s *Server) deliverPortalCode(key, id, to, msg string, f portalProof) error {
	a := &s.portalAuth
	a.mu.Lock()
	a.prune(time.Now())
	if a.sending >= 16 || len(a.proofs) >= 4096 {
		a.mu.Unlock()
		return problem(429, "安全验证请求较多，请稍后重试")
	}
	a.proofs[key] = f
	a.sending++
	a.mu.Unlock()
	s.workers.Go(func() {
		ctx := s.remote.context
		if ctx == nil {
			ctx = context.Background()
		}
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		var err error
		if to != "" && s.appEnabled("commerce") {
			err = s.sendPortalCode(ctx, f.Channel, to, msg)
		}
		a.mu.Lock()
		a.sending--
		if current, ok := a.proofs[key]; ok && current.Binding == id {
			current.Ready = to != "" && err == nil && ctx.Err() == nil
			a.proofs[key] = current
		}
		a.mu.Unlock()
		if err != nil {
			_ = audit(s.db, "system", "portal_delivery_failed", f.Purpose+"/"+f.Channel)
		}
	})
	return nil
}

func (s *Server) startPortalCode(w http.ResponseWriter, r *http.Request) (any, error) {
	var input securityCodeRequest
	if err := portalJSON(w, r, &input); err != nil {
		return nil, err
	}
	p, err := accessPolicy(s.db)
	if err != nil {
		return nil, err
	}
	email, err := commerceEmail(input.Email)
	if err != nil {
		return nil, err
	}
	f := portalProof{Purpose: input.Purpose, Email: email, Channel: input.Channel, Attempts: p.Attempts, Version: p.Revision}
	if f.Channel == "" {
		f.Channel = "email"
	}
	recipient := email
	label := ""
	switch input.Purpose {
	case "register":
		c, e := commerceConfig(s.db)
		if e != nil {
			return nil, e
		}
		if !c.Registration || !p.RequireEmail || f.Channel != "email" {
			return nil, problem(403, "未开放邮箱注册验证")
		}
		if !p.allows(email) {
			return nil, problem(422, "该邮箱域名不在允许范围")
		}
		if err = s.verifyChallenge(r, p, "register", input.portalChallenge); err != nil {
			return nil, err
		}
		label = "注册账户"
	case "recover":
		if !(f.Channel == "email" && p.RecoverEmail || f.Channel == "telegram" && p.RecoverTelegram) {
			return nil, problem(403, "当前找回方式未启用")
		}
		label = "重置登录密码"
	case "verify":
		if f.Channel != "email" || (!p.RecoverEmail && !p.RequireEmail) {
			return nil, problem(403, "未开启邮箱验证")
		}
		user, _, e := s.reauthenticate(r, input.Password)
		if e != nil {
			return nil, e
		}
		if user != input.Account {
			return nil, problem(401, "登录状态已变更")
		}
		current, security, e := portalSecurity(s.db, user)
		if e != nil {
			return nil, e
		}
		if current != email && !p.allows(email) {
			return nil, problem(422, "新地址的邮箱域名不在允许范围")
		}
		f.Account, f.Security = user, security
		label = "验证并绑定邮箱"
	default:
		return nil, problem(422, "不支持的邮箱验证用途")
	}
	if (f.Channel == "email" && !s.authMailAvailable()) || (f.Channel == "telegram" && !s.authTelegramAvailable()) {
		return nil, problem(503, "验证通道不可用，请联系管理员")
	}
	key := securityCodeKey(f.Purpose, email)
	if !s.portalAuth.allow("request/"+portalIP(r), 12, time.Minute) || !s.portalAuth.allow("resend/"+key, 1, time.Duration(p.Cooldown)*time.Second) || !s.portalAuth.allow("mail/"+identity.Hash(email), 12, time.Hour) {
		return nil, problem(429, "发送过于频繁，请等待冷却时间结束")
	}
	if err = s.db.Update(func(tx *sql.Tx) error {
		var account string
		var password []byte
		var active bool
		e := tx.QueryRow("SELECT id,password,enabled FROM commerce_accounts WHERE email=?", email).Scan(&account, &password, &active)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if f.Purpose == "register" && account != "" || f.Purpose == "verify" && account != "" && account != f.Account {
			recipient = ""
		}
		if f.Purpose == "recover" {
			recipient = ""
			if !active {
				return nil
			}
			_, security, e := portalSecurity(tx, account)
			if e != nil {
				return e
			}
			f.Account, f.Security = account, security
			if f.Channel == "email" {
				ok, e := verifiedEmail(tx, account, email)
				if e != nil {
					return e
				}
				if ok {
					recipient = email
				}
			} else {
				var generation string
				recipient, generation, e = s.botDestination(tx, account, "telegram")
				if e != nil {
					return e
				}
				if generation == "" {
					recipient = ""
				}
				f.Security = identity.Hash(f.Security + "/" + generation)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	f.Issued = time.Now().Unix()
	f.Expires = f.Issued + int64(p.VerificationTTL)
	f.Browser = portalBrowser(w, r)
	f.Binding = identity.Random()
	code, err := randDigits(8)
	if err != nil {
		return nil, err
	}
	f.Digest = identity.Hash(f.Binding + "/" + code)
	message := fmt.Sprintf("HopAxis %s验证码 %s。有效期 %d 秒。请勿转发，非本人操作请忽略。", label, code, p.VerificationTTL)
	if err = s.deliverPortalCode(key, f.Binding, recipient, message, f); err != nil {
		return nil, err
	}
	return map[string]any{"verification_id": f.Binding, "expires": f.Expires, "cooldown": p.Cooldown,
		"message": "若地址和账户符合条件，验证码将通过所选通道发送。请稍候并检查垃圾邮件。"}, nil
}

func (s *Server) consumePortalCode(r *http.Request, purpose, email string, c emailChallenge, p accountPolicy) (portalProof, error) {
	rejected := problem(403, "验证码无效、过期或尚未送达，请重新核对")
	a := &s.portalAuth
	key := securityCodeKey(purpose, email)
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.proofs[key]
	if !ok || f.Attempts <= 0 || f.Expires <= time.Now().Unix() || f.Version != p.Revision ||
		!identity.Matches(f.Binding, c.VerificationID) || !identity.Matches(f.Browser, browserHash(r, portalBrowserCookie)) {
		return portalProof{}, rejected
	}
	if !f.Ready || !identity.Matches(f.Digest, identity.Hash(f.Binding+"/"+c.VerificationCode)) {
		f.Attempts--
		a.proofs[key] = f
		return portalProof{}, rejected
	}
	delete(a.proofs, key)
	return f, nil
}

func (s *Server) completePortalCode(w http.ResponseWriter, r *http.Request, verify bool) error {
	var in struct {
		emailChallenge
		Account  string `json:"account"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := portalJSON(w, r, &in); err != nil {
		return err
	}
	if !s.portalAuth.allow("finish/"+portalIP(r), 16, time.Minute) {
		return problem(429, "验证过于频繁")
	}
	email, err := commerceEmail(in.Email)
	if err != nil {
		return err
	}
	purpose := "recover"
	p, err := accessPolicy(s.db)
	if err != nil {
		return err
	}
	if verify {
		purpose = "verify"
		user, _, e := s.reauthenticate(r, in.Password)
		if e != nil {
			return e
		}
		if user != in.Account {
			return problem(401, "登录状态已变更")
		}
	}
	f, err := s.consumePortalCode(r, purpose, email, in.emailChallenge, p)
	if err != nil {
		return err
	}
	var password []byte
	if !verify {
		password, err = commercePass(in.Password)
		if err != nil {
			return err
		}
	}
	rejected := problem(403, "安全信息或授权已变更，请重新验证")
	return s.db.Update(func(tx *sql.Tx) error {
		current, security, e := portalSecurity(tx, f.Account)
		if e != nil {
			return rejected
		}
		policy, e := accessPolicy(tx)
		if e != nil {
			return e
		}
		if f.Version != policy.Revision {
			return rejected
		}
		if verify {
			owner, e := commercePrincipal(tx, r)
			if e != nil || owner != f.Account || in.Account != owner || security != f.Security {
				return rejected
			}
			if e = requireFactor(tx, owner, in.Code); e != nil {
				return e
			}
			if current != email {
				if !policy.allows(email) {
					return rejected
				}
				var count int
				if e = tx.QueryRow("SELECT count(*) FROM commerce_accounts WHERE email=?", email).Scan(&count); e != nil {
					return e
				}
				if count != 0 {
					return rejected
				}
				if _, e = tx.Exec("UPDATE commerce_accounts SET email=? WHERE id=?", email, owner); e != nil {
					return e
				}
			}
			if e = persist.Save(tx, verifiedEmailKey(owner), identity.Hash(email)); e != nil {
				return e
			}
		} else {
			if email != current {
				return rejected
			}
			switch f.Channel {
			case "telegram":
				recipient, generation, e := s.botDestination(tx, f.Account, "telegram")
				if !policy.RecoverTelegram || !s.authTelegramAvailable() || e != nil || generation == "" || recipient == "" {
					return rejected
				}
				security = identity.Hash(security + "/" + generation)
			case "email":
				ok, e := verifiedEmail(tx, f.Account, email)
				if !policy.RecoverEmail || e != nil || !ok {
					return rejected
				}
			default:
				return rejected
			}
			if !identity.Matches(security, f.Security) {
				return rejected
			}
			if _, e = tx.Exec("UPDATE commerce_accounts SET password=? WHERE id=?", password, f.Account); e != nil {
				return e
			}
		}
		if _, e = tx.Exec("DELETE FROM commerce_sessions WHERE account=?", f.Account); e != nil {
			return e
		}
		if e = bumpSecurity(tx, f.Account); e != nil {
			return e
		}
		return audit(tx, "portal:"+f.Account, "portal_"+purpose, f.Channel)
	})
}
