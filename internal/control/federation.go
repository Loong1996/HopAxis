package control

import (
	"database/sql"
	"errors"
	"log"
	"mime"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/federation"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
)

const federationSchema = `
CREATE TABLE IF NOT EXISTS external_links(
 provider TEXT NOT NULL,subject TEXT NOT NULL,account TEXT NOT NULL REFERENCES commerce_accounts(id) ON DELETE CASCADE,
 PRIMARY KEY(provider,subject),UNIQUE(account,provider));
CREATE TABLE IF NOT EXISTS portal_totp(
 account TEXT PRIMARY KEY REFERENCES commerce_accounts(id) ON DELETE CASCADE,
 secret TEXT NOT NULL, recovery TEXT NOT NULL, last_step INTEGER NOT NULL);
`

const flowCookie = "__Host-hopaxis-oidc"
const flowWindow = 300

type externalFlow struct {
	Signup                                                        bool
	Email                                                         string
	Policy                                                        int64
	Provider, Nonce, Verifier, Browser, Session, Account, Subject string
	Expires                                                       time.Time
}
type flowStore struct {
	mu    sync.Mutex
	flows map[string]externalFlow
}

func (s *flowStore) put(key string, f externalFlow) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flows == nil {
		s.flows = map[string]externalFlow{}
	}
	for k, x := range s.flows {
		if time.Now().After(x.Expires) {
			delete(s.flows, k)
		}
	}
	if len(s.flows) >= 4096 {
		return false
	}
	s.flows[identity.Hash(key)] = f
	return true
}
func (s *flowStore) take(key string, consume bool) (externalFlow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := identity.Hash(key)
	f, ok := s.flows[hash]
	if consume {
		delete(s.flows, hash)
	}
	return f, ok && time.Now().Before(f.Expires)
}

type loginServices struct {
	providers map[string]*federation.Provider
	pending   flowStore
	setup     flowStore
}

func init() {
	register(module{Settings: "federation", App: "commerce", Schema: federationSchema, Routes: func(s *Server, mux *http.ServeMux) {
		services := new(loginServices)
		providers, e := federation.Load(os.Getenv("HOPAXIS_FEDERATION_FILE"))
		if web, ok := s.setting("federation").parsed.(map[string]*federation.Provider); ok {
			providers, e = web, nil
		}
		if e != nil {
			log.Printf("第三方登录未启用，%v", e)
		}
		services.providers = providers
		services.routes(s, mux)
	}})
}
func browserHash(r *http.Request, name string) string {
	if c, e := r.Cookie(name); e == nil {
		return identity.Hash(c.Value)
	}
	return ""
}
func flowKey(r *http.Request) string {
	if c, e := r.Cookie(flowCookie); e == nil {
		return c.Value
	}
	return ""
}
func setFlow(w http.ResponseWriter, key string) {
	age := flowWindow
	if key == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: key, Path: "/", HttpOnly: true, Secure: true, MaxAge: age, SameSite: http.SameSiteLaxMode})
}

type loginRequest struct {
	portalChallenge
	Signup   bool   `json:"signup"`
	Invite   string `json:"invite"`
	Provider string `json:"provider"`
	Password string `json:"password"`
	Code     string `json:"code"`
	Link     bool   `json:"link"`
}

func (l *loginServices) routes(s *Server, mux *http.ServeMux) {
	prefix := federation.Path
	mux.HandleFunc("GET "+prefix+"status", func(w http.ResponseWriter, r *http.Request) {
		data, e := l.status(s, r)
		write(w, data, e)
	})
	mux.HandleFunc("GET "+prefix+"callback/{provider}", func(w http.ResponseWriter, r *http.Request) {
		// Never leave codes, user identifiers or provider error strings in the
		// portal URL. Only the same browser can finish the short-lived handoff.
		target := "/portal#auth-failed"
		if l.callback(w, r) {
			target = "/portal#auth-confirm"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	})
	for _, action := range []string{"start", "finish", "unlink", "setup", "enable", "disable"} {
		mux.HandleFunc("POST "+prefix+action, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				write(w, nil, problem(403, "请使用用户中心登录"))
				return
			}
			kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if kind != "application/json" {
				write(w, nil, problem(415, "需要 JSON"))
				return
			}
			// Cap challenge answers can be up to 8192 bytes, plus the JSON envelope.
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
			var req loginRequest
			if e := decode(r, &req); e != nil {
				write(w, nil, e)
				return
			}
			var data any
			var e error
			switch action {
			case "start":
				data, e = l.start(s, w, r, req)
			case "finish":
				e = l.finish(s, w, r, req)
			default:
				data, e = l.manage(s, r, req, action)
			}
			write(w, data, e)
		})
	}
}
func (l *loginServices) status(s *Server, r *http.Request) (any, error) {
	providers := []string{}
	for id, p := range l.providers {
		if p.Origin == "https://"+r.Host {
			providers = append(providers, id)
		}
	}
	slices.Sort(providers)
	bound := []string{}
	user, _ := commercePrincipal(s.db, r)
	var totp bool
	if user != "" {
		for _, kind := range []string{"telegram", "google"} {
			var exists bool
			if e := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM external_links WHERE provider=? AND account=?)", kind, user).Scan(&exists); e != nil {
				return nil, e
			}
			if exists {
				bound = append(bound, kind)
			}
		}
		if e := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM portal_totp WHERE account=?)", user).Scan(&totp); e != nil {
			return nil, e
		}
	}
	data := map[string]any{"providers": providers, "bound": bound, "totp": totp}
	if pending, ok := l.pending.take(flowKey(r), false); ok && pending.Subject != "" && pending.Account == user {
		data["pending"] = pending.Provider
		data["link"] = user != ""
		data["signup"] = pending.Signup
		if pending.Signup {
			data["email"] = pending.Email
		}
	}
	return data, nil
}
func (l *loginServices) start(s *Server, w http.ResponseWriter, r *http.Request, in loginRequest) (any, error) {
	p := l.providers[in.Provider]
	if p == nil || p.Origin != "https://"+r.Host {
		return nil, problem(404, "当前站点未启用该登录方式")
	}
	f := externalFlow{Provider: p.ID, Nonce: identity.Random(), Verifier: oauth2.GenerateVerifier(), Expires: time.Now().Add(flowWindow * time.Second)}
	if in.Signup && in.Link {
		return nil, problem(400, "注册和账号绑定不能同时提交")
	}
	if in.Link {
		id, e := commercePrincipal(s.db, r)
		if e != nil {
			return nil, e
		}
		f.Account = id
		f.Session = browserHash(r, commerceCookie)
	} else if _, e := commercePrincipal(s.db, r); e == nil {
		return nil, problem(409, "请先退出当前登录")
	}
	if !in.Link {
		policy, err := accessPolicy(s.db)
		if err != nil {
			return nil, err
		}
		f.Policy = policy.Revision
		purpose := "login"
		if in.Signup {
			c, err := commerceConfig(s.db)
			if err != nil {
				return nil, err
			}
			if !c.Registration || !policy.GoogleRegistration || p.ID != "google" {
				return nil, problem(403, "尚未开放 Google 注册")
			}
			f.Signup = true
			purpose = "register"
		}
		if err = s.verifyChallenge(r, policy, purpose, in.portalChallenge); err != nil {
			return nil, err
		}
	}
	key, state := identity.Random(), identity.Random()
	f.Browser = identity.Hash(key)
	if !l.pending.put(state, f) {
		return nil, problem(429, "请稍后重试")
	}
	setFlow(w, key)
	if f.Signup {
		return map[string]string{"url": p.RegistrationAuthorization(state, f.Nonce, f.Verifier)}, nil
	}
	return map[string]string{"url": p.Authorization(state, f.Nonce, f.Verifier)}, nil
}
func (l *loginServices) callback(w http.ResponseWriter, r *http.Request) bool {
	p := l.providers[r.PathValue("provider")]
	if p == nil || p.Origin != "https://"+r.Host {
		return false
	}
	q := r.URL.Query()
	if len(q["state"]) != 1 || q.Get("state") == "" || q.Has("error") || len(q["code"]) != 1 {
		return false
	}
	f, ok := l.pending.take(q.Get("state"), true)
	if !ok || f.Subject != "" || f.Provider != p.ID || !identity.Matches(f.Browser, browserHash(r, flowCookie)) {
		return false
	}
	subject, email, e := p.Proof(r.Context(), q.Get("code"), f.Nonce, f.Verifier, f.Signup)
	if e != nil || time.Now().After(f.Expires) {
		return false
	}
	f.Subject, f.Email = subject, email
	f.Nonce = ""
	f.Verifier = ""
	f.Expires = time.Now().Add(2 * time.Minute)
	key := identity.Random()
	if !l.pending.put(key, f) {
		return false
	}
	setFlow(w, key)
	return true
}
func (l *loginServices) finish(s *Server, w http.ResponseWriter, r *http.Request, in loginRequest) error {
	f, ok := l.pending.take(flowKey(r), true)
	setFlow(w, "")
	p := l.providers[f.Provider]
	if !ok || f.Subject == "" || p == nil || p.Origin != "https://"+r.Host || in.Link != (f.Account != "") || in.Signup != f.Signup {
		return problem(403, federation.Invalid)
	}
	if f.Account != "" {
		return l.link(s, r, in, f)
	}
	if _, err := commercePrincipal(s.db, r); err == nil {
		return problem(409, "请先退出当前登录")
	}
	if f.Signup {
		return s.finishGoogleSignup(w, f, in)
	}
	var user string
	if e := s.db.QueryRow("SELECT account FROM external_links WHERE provider=? AND subject=?", f.Provider, f.Subject).Scan(&user); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return problem(403, "第三方身份尚未绑定。请先用密码登录，在账户安全中绑定。")
		}
		return e
	}
	if !s.factorAttempt(user) {
		return problem(429, "尝试次数过多，请稍后重试")
	}
	authErr := s.issuePortal(w, user, nil, in.Code, &f, func(tx *sql.Tx) error {
		p, err := accessPolicy(tx)
		if err != nil {
			return err
		}
		if f.Policy != 0 && p.Revision != f.Policy {
			return problem(403, "登录策略已变更，请重新授权")
		}
		return nil
	})
	s.portalAuth.loginResult(r, authErr)
	return authErr
}
func (l *loginServices) link(s *Server, r *http.Request, in loginRequest, f externalFlow) error {
	if !identity.Matches(f.Session, browserHash(r, commerceCookie)) {
		return problem(403, "请在同一登录会话完成绑定")
	}
	user, hash, e := s.reauthenticate(r, in.Password)
	if e != nil {
		return e
	}
	if user != f.Account {
		return problem(403, "登录信息已变更")
	}
	return s.db.Update(func(tx *sql.Tx) error {
		if e := checkAccount(tx, r, user, hash); e != nil {
			return e
		}
		if e := requireFactor(tx, user, in.Code); e != nil {
			return e
		}
		row, e := tx.Exec("INSERT INTO external_links(provider,subject,account) VALUES(?,?,?) ON CONFLICT DO NOTHING", f.Provider, f.Subject, user)
		if e != nil {
			return e
		}
		if n, _ := row.RowsAffected(); n == 0 {
			return problem(409, "该账号已经绑定，请核对后重试")
		}
		if e = bumpSecurity(tx, user); e != nil {
			return e
		}
		return audit(tx, "portal:"+user, "external_bind", f.Provider)
	})
}

func (s *Server) reauthenticate(r *http.Request, password string) (string, []byte, error) {
	id, e := commercePrincipal(s.db, r)
	if e != nil {
		return "", nil, e
	}
	if !s.factorAttempt(id) {
		return "", nil, problem(429, "操作过于频繁，请稍后重试")
	}
	var hash []byte
	if e = s.db.QueryRow("SELECT password FROM commerce_accounts WHERE id=? AND enabled=1", id).Scan(&hash); e != nil || bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil {
		return "", nil, problem(403, "当前密码无效")
	}
	return id, hash, nil
}
func checkAccount(tx *sql.Tx, r *http.Request, user string, hash []byte) error {
	id, e := commercePrincipal(tx, r)
	if e != nil {
		return e
	}
	var actual []byte
	if user != id || tx.QueryRow("SELECT password FROM commerce_accounts WHERE id=? AND enabled=1", id).Scan(&actual) != nil || !identity.Matches(string(hash), string(actual)) {
		return problem(403, "账户已更改，请重新登录")
	}
	return nil
}
func (s *Server) factorAttempt(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	key := "portal-otp/" + id
	a := s.attempts[key]
	if now.After(a.Until) {
		a = attempt{Until: now.Add(time.Minute)}
	}
	if a.Count >= 6 {
		return false
	}
	a.Count++
	s.attempts[key] = a
	return true
}
