package control

import (
	"database/sql"
	"errors"
	"mime"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const (
	accessPolicyKey     = "commerce/access/v1"
	portalBrowserCookie = "__Host-hopaxis-proof"
)

type accountPolicy struct {
	Revision           int64    `json:"revision"`
	Domains            []string `json:"domains"`
	Subdomains         bool     `json:"subdomains"`
	RequireEmail       bool     `json:"require_email"`
	GoogleRegistration bool     `json:"google_registration"`
	VerificationTTL    int      `json:"verification_ttl"`
	Cooldown           int      `json:"cooldown"`
	Attempts           int      `json:"attempts"`
	Captcha            string   `json:"captcha"`
	RegisterChallenge  bool     `json:"register_challenge"`
	LoginThreshold     int      `json:"login_threshold"`
	RecoverEmail       bool     `json:"recover_email"`
	RecoverTelegram    bool     `json:"recover_telegram"`
	SingleSession      bool     `json:"single_session"`
	Support            bool     `json:"support"`
	SupportActions     []string `json:"support_actions"`
}

func accessPolicy(db persist.DB) (accountPolicy, error) {
	p := accountPolicy{Revision: 1, VerificationTTL: 600, Cooldown: 60, Attempts: 5, Captcha: "none"}
	err := persist.Load(db, accessPolicyKey, &p)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return p, err
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func accessDomain(value string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(value))
	if len(d) <= 253 && strings.Contains(d, ".") && net.ParseIP(d) == nil {
		for _, label := range strings.Split(d, ".") {
			if !domainLabel.MatchString(label) {
				return "", problem(422, "域名白名单格式无效")
			}
		}
		return d, nil
	}
	return "", problem(422, "请输入完整邮箱域名，不含 @、通配符或路径")
}

func (p *accountPolicy) validate() error {
	if len(p.Domains) > 128 || p.VerificationTTL < 60 || p.VerificationTTL > 1800 || p.Cooldown < 15 || p.Cooldown > 600 || p.Cooldown >= p.VerificationTTL || p.Attempts < 1 || p.Attempts > 10 || p.LoginThreshold < 0 || p.LoginThreshold > 8 {
		return problem(422, "有效期 60–1800 秒，重发间隔 15–600 秒且短于有效期，验证次数 1–10，登录失败阈值 0–8")
	}
	seen := map[string]bool{}
	for i, v := range p.Domains {
		d, err := accessDomain(v)
		if err != nil {
			return err
		}
		if seen[d] {
			return problem(422, "邮箱域名重复")
		}
		seen[d], p.Domains[i] = true, d
	}
	switch p.Captcha {
	case "none":
		if p.RegisterChallenge || p.LoginThreshold > 0 {
			return problem(422, "请选择图片验证码或 Cap")
		}
	case "cap", "image":
	default:
		return problem(422, "人机验证方式无效")
	}
	if !p.Support && len(p.SupportActions) > 0 {
		return problem(422, "请先开启管理员临时支持")
	}
	seen = map[string]bool{}
	for _, op := range p.SupportActions {
		if seen[op] || !slices.Contains([]string{"create", "update", "start", "stop", "restart", "copy", "delete"}, op) {
			return problem(422, "代操作只允许单条自助规则的明确动作")
		}
		seen[op] = true
	}
	return nil
}

func (p accountPolicy) allows(email string) bool {
	if len(p.Domains) == 0 {
		return true
	}
	pos := strings.LastIndexByte(email, '@')
	if pos <= 0 {
		return false
	}
	d, err := accessDomain(email[pos+1:])
	if err != nil {
		return false
	}
	for _, allowed := range p.Domains {
		if allowed == d || p.Subdomains && strings.HasSuffix(d, "."+allowed) {
			return true
		}
	}
	return false
}

func verifiedEmailKey(user string) string { return "commerce/verified/" + user }
func verifiedEmail(db persist.DB, user, email string) (bool, error) {
	var digest string
	if err := persist.Load(db, verifiedEmailKey(user), &digest); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return identity.Matches(digest, identity.Hash(email)), nil
}

// The credential generation also changes on freeze followed by reactivation.
// Verifiers tied to the old password, factor or address then fail closed.
func bumpSecurity(tx *sql.Tx, account string) error {
	return persist.Save(tx, "commerce/security/"+account, identity.Random())
}
func portalSecurity(db persist.DB, user string) (email, security string, err error) {
	var hash []byte
	if err = db.QueryRow("SELECT email,password FROM commerce_accounts WHERE id=? AND enabled=1", user).Scan(&email, &hash); err != nil {
		return
	}
	var generation string
	if err = persist.Load(db, "commerce/security/"+user, &generation); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}
	return email, identity.Hash(user + "\000" + email + "\000" + string(hash) + "\000" + generation), nil
}

func portalBrowser(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(portalBrowserCookie); err == nil && commerceKey.MatchString(c.Value) {
		return identity.Hash(c.Value)
	}
	value := identity.Random() + identity.Random()
	http.SetCookie(w, &http.Cookie{Name: portalBrowserCookie, Value: value, Path: "/", HttpOnly: true, Secure: true, MaxAge: 3600, SameSite: http.SameSiteStrictMode})
	return identity.Hash(value)
}
func portalIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "unknown"
	}
	return identity.Hash(host)
}

// Short-lived proofs are never backed up, persisted to the console log or
// accepted across restarts. Mutations under this lock never wait on SQL or IO.
func (a *portalAuthRuntime) prune(now time.Time) {
	if a.proofs == nil {
		a.proofs = make(map[string]portalProof)
	}
	if a.attempts == nil {
		a.attempts = make(map[string]attempt)
	}
	for k, v := range a.proofs {
		if v.Expires <= now.Unix() {
			delete(a.proofs, k)
		}
	}
	for k, v := range a.attempts {
		if !v.Until.After(now) {
			delete(a.attempts, k)
		}
	}
}
func (a *portalAuthRuntime) issue(key string, p portalProof) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prune(time.Now())
	if len(a.proofs) >= 4096 {
		return problem(429, "验证请求过多，请稍后再试")
	}
	a.proofs[key] = p
	return nil
}
func (a *portalAuthRuntime) lookup(key string, take bool) (portalProof, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.proofs[key]
	if take {
		delete(a.proofs, key)
	}
	return f, ok && f.Expires > time.Now().Unix()
}
func (a *portalAuthRuntime) allow(key string, limit int, window time.Duration) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	a.prune(now)
	v, ok := a.attempts[key]
	if !ok && len(a.attempts) >= 16384 || v.Count >= limit {
		return false
	}
	if !ok {
		v.Until = now.Add(window)
	}
	v.Count++
	a.attempts[key] = v
	return true
}
func (a *portalAuthRuntime) loginRisk(r *http.Request, p accountPolicy) bool {
	if p.LoginThreshold == 0 {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.attempts["fail/"+portalIP(r)]
	return v.Count >= p.LoginThreshold && v.Until.After(time.Now())
}
func (a *portalAuthRuntime) loginResult(r *http.Request, err error) {
	k := "fail/" + portalIP(r)
	if err != nil {
		a.allow(k, 64, 10*time.Minute)
		return
	}
	a.mu.Lock()
	delete(a.attempts, k)
	a.mu.Unlock()
}
func portalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Header.Get("Authorization") != "" {
		return problem(403, "请使用用户中心会话")
	}
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		return problem(415, "需发送 application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	return decode(r, dst)
}

func (s *Server) accessPolicyUpdate(in accountPolicy, signout bool) (accountPolicy, error) {
	if err := in.validate(); err != nil {
		return in, err
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		old, err := accessPolicy(tx)
		if err != nil {
			return err
		}
		if old.Revision != in.Revision {
			return problem(409, "账户安全策略已变更，请刷新")
		}
		if in.SingleSession && !old.SingleSession {
			if !signout {
				return problem(409, "启用单设备登录需确认注销全部现有客户会话")
			}
			if _, err = tx.Exec("DELETE FROM commerce_sessions"); err != nil {
				return err
			}
		}
		in.Revision++
		if err = persist.Save(tx, accessPolicyKey, in); err != nil {
			return err
		}
		return audit(tx, "admin", "portal_policy", accessPolicyKey)
	})
	return in, err
}

func (s *Server) commerceAccessRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /commerce/access", func(r *http.Request) (any, error) {
		p, err := accessPolicy(s.db)
		return map[string]any{"policy": p, "smtp": s.authMailAvailable(), "telegram": s.authTelegramAvailable(), "cap": s.authCapAvailable()}, err
	})
	s.adminRoute(mux, "POST /commerce/access", func(r *http.Request) (any, error) {
		var in struct {
			Policy  *accountPolicy `json:"policy"`
			Signout bool           `json:"signout"`
		}
		if err := decode(r, &in); err != nil || in.Policy == nil {
			return nil, problem(400, "请提交账户安全策略")
		}
		if in.Policy.Captcha == "cap" && !s.authCapAvailable() {
			return nil, problem(422, "本机尚未配置独立 Cap 站点与密钥")
		}
		if (in.Policy.RequireEmail || in.Policy.RecoverEmail) && !s.authMailAvailable() {
			return nil, problem(422, "请先配置并启用 SMTP 通道")
		}
		if in.Policy.RecoverTelegram && !s.authTelegramAvailable() {
			return nil, problem(422, "请先授权 Telegram 私聊通道")
		}
		return s.accessPolicyUpdate(*in.Policy, in.Signout)
	})
	s.adminRoute(mux, "POST /commerce/access/mail-test", func(r *http.Request) (any, error) {
		var in struct {
			Email string `json:"email"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		email, err := commerceEmail(in.Email)
		if err != nil {
			return nil, err
		}
		if !s.portalAuth.allow("test/"+sshSession(r), 3, time.Minute) {
			return nil, problem(429, "测试过于频繁")
		}
		if s.sendPortalCode(r.Context(), "email", email, "HopAxis 账户安全邮件通道测试。本邮件没有登录或授权效力。") != nil {
			return nil, problem(502, "测试邮件投递失败，请核对 SMTP 配置")
		}
		return nil, audit(s.db, "admin", "portal_mail_test", "smtp")
	})
}

func (s *Server) portalOptions(r *http.Request) (any, error) {
	c, e := commerceConfig(s.db)
	if e != nil {
		return nil, e
	}
	p, e := accessPolicy(s.db)
	if e != nil {
		return nil, e
	}
	return map[string]any{"registration": c.Registration, "verify_email": p.RequireEmail,
		"bot_signin": s.hasBotSignin(), "google_registration": c.Registration && p.GoogleRegistration, "captcha": p.Captcha,
		"register_challenge": p.RegisterChallenge, "login_challenge": s.portalAuth.loginRisk(r, p),
		"recover_email": p.RecoverEmail, "recover_telegram": p.RecoverTelegram, "cooldown": p.Cooldown}, nil
}

// OIDC signup is separate from login and never auto-links an existing local
// customer by address. Both identities are claimed in the same transaction.
func (s *Server) finishGoogleSignup(w http.ResponseWriter, f externalFlow, in loginRequest) error {
	email, err := commerceEmail(f.Email)
	if err != nil || !f.Signup || f.Provider != "google" || f.Subject == "" {
		return problem(403, "请使用已验证且受 Google 管理的邮箱")
	}
	password, err := commercePass(in.Password)
	if err != nil {
		return err
	}
	var account string
	err = s.db.Update(func(tx *sql.Tx) error {
		c, e := commerceConfig(tx)
		if e != nil {
			return e
		}
		policy, e := accessPolicy(tx)
		if e != nil {
			return e
		}
		if !c.Registration || !policy.GoogleRegistration || policy.Revision != f.Policy || !policy.allows(email) {
			return problem(403, "注册已关闭、域名未获允许或验证策略已变更")
		}
		if account, e = commerceCreate(tx, email, password, in.Invite); e != nil {
			return e
		}
		row, e := tx.Exec("INSERT INTO external_links(provider,subject,account) VALUES(?,?,?) ON CONFLICT DO NOTHING", f.Provider, f.Subject, account)
		if e != nil {
			return e
		}
		if n, _ := row.RowsAffected(); n != 1 {
			return problem(409, "该身份无法用于注册，请使用原登录方式")
		}
		if e = persist.Save(tx, verifiedEmailKey(account), identity.Hash(email)); e != nil {
			return e
		}
		return audit(tx, "registration", "google_account_create", account)
	})
	if err != nil {
		return err
	}
	return s.commerceIssue(w, account, password, "", &f)
}
