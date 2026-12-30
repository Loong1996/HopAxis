package control

import (
	"database/sql"
	"errors"
	"mime"
	"net"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/crypto/bcrypt"
)

const commerceCookie = "__Host-hopaxis-user"

func commercePrincipal(db persist.DB, r *http.Request) (string, error) {
	denied := problem(401, "请先登录用户中心")
	if r.Header.Get("Authorization") != "" {
		return "", denied
	}
	if f := supportMode(r); f != nil {
		return supportPrincipal(db, *f)
	}
	if r.Header.Get(supportHeader) != "" {
		return "", denied
	}
	c, e := r.Cookie(commerceCookie)
	if e != nil || len(c.Value) < 32 {
		return "", denied
	}
	var account string
	e = db.QueryRow(`SELECT a.id FROM commerce_sessions s JOIN commerce_accounts a ON a.id=s.account
 WHERE s.digest=? AND s.expires>? AND a.enabled=1`, identity.Hash(c.Value), time.Now().Unix()).Scan(&account)
	if errors.Is(e, sql.ErrNoRows) {
		return "", denied
	}
	return account, e
}
func (s *Server) commerceSession(w http.ResponseWriter, userID string) error {
	return s.commerceIssue(w, userID, nil, "", nil)
}

// All portal login methods must verify the second factor in the same
// transaction as the account and the session insert. Administrator login
// never calls this path.
func (s *Server) commerceIssue(w http.ResponseWriter, user string, hash []byte, code string, link *externalFlow) error {
	return s.issuePortal(w, user, hash, code, link, nil)
}
func (s *Server) issuePortal(w http.ResponseWriter, user string, hash []byte, code string, link *externalFlow, check func(*sql.Tx) error) error {
	value := identity.Random() + identity.Random()
	now := time.Now().Unix()
	e := s.db.Update(func(tx *sql.Tx) error {
		var actual []byte
		if e := tx.QueryRow("SELECT password FROM commerce_accounts WHERE id=? AND enabled=1", user).Scan(&actual); e != nil || hash != nil && !identity.Matches(string(hash), string(actual)) {
			return problem(401, "账户不可用")
		}
		if link != nil {
			var linked string
			if err := tx.QueryRow("SELECT account FROM external_links WHERE provider=? AND subject=?", link.Provider, link.Subject).Scan(&linked); err != nil || linked != user {
				return problem(403, "第三方账号尚未绑定或绑定已失效")
			}
		}
		if check != nil {
			if err := check(tx); err != nil {
				return err
			}
		}
		policy, err := accessPolicy(tx)
		if err != nil {
			return err
		}
		if err := requireFactor(tx, user, code); err != nil {
			return err
		}
		if _, e := tx.Exec("DELETE FROM commerce_sessions WHERE expires<=?", now); e != nil {
			return e
		}
		if policy.SingleSession {
			if _, e := tx.Exec("DELETE FROM commerce_sessions WHERE account=?", user); e != nil {
				return e
			}
		} else if _, e := tx.Exec("DELETE FROM commerce_sessions WHERE account=? AND rowid NOT IN (SELECT rowid FROM commerce_sessions WHERE account=? ORDER BY rowid DESC LIMIT 7)", user, user); e != nil {
			return e
		}
		if _, e := tx.Exec("INSERT INTO commerce_sessions VALUES(?,?,?)", identity.Hash(value), user, now+43200); e != nil {
			return e
		}
		return audit(tx, "portal:"+user, "portal_login", user)
	})
	if e != nil {
		return e
	}
	http.SetCookie(w, &http.Cookie{Name: commerceCookie, Value: value, Path: "/", MaxAge: 43200, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	return nil
}

type commerceLogin struct {
	portalChallenge
	emailChallenge
	registrationProof *portalProof
	policyRevision    int64
	Code              string `json:"code"`
	Email             string `json:"email"`
	Password          string `json:"password"`
	Invite            string `json:"invite"`
}

func (s *Server) commerceLogin(w http.ResponseWriter, r *http.Request, register bool) (any, error) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	s.mu.Lock()
	now := time.Now()
	key := "portal/" + host
	a := s.attempts[key]
	if now.After(a.Until) {
		a = attempt{Until: now.Add(time.Minute)}
	}
	if a.Count >= 10 {
		s.mu.Unlock()
		return nil, problem(429, "操作过于频繁，请稍后再试")
	}
	for k, x := range s.attempts {
		if now.After(x.Until) {
			delete(s.attempts, k)
		}
	}
	a.Count++
	s.attempts[key] = a
	s.mu.Unlock()
	var req commerceLogin
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	email, e := commerceEmail(req.Email)
	if e != nil {
		return nil, e
	}
	policy, e := accessPolicy(s.db)
	if e != nil {
		return nil, e
	}
	if register {
		if !policy.allows(email) {
			return nil, problem(422, "该邮箱域名不在允许范围")
		}
		req.policyRevision = policy.Revision
		if policy.RequireEmail {
			proof, err := s.consumePortalCode(r, "register", email, req.emailChallenge, policy)
			if err != nil {
				return nil, err
			}
			req.registrationProof = &proof
		} else if err := s.verifyChallenge(r, policy, "register", req.portalChallenge); err != nil {
			return nil, err
		}
		return s.commerceNewAccount(req, false)
	}
	if err := s.verifyChallenge(r, policy, "login", req.portalChallenge); err != nil {
		return nil, err
	}
	var id string
	var hash []byte
	var enabled bool
	e = s.db.QueryRow("SELECT id,password,enabled FROM commerce_accounts WHERE email=?", email).Scan(&id, &hash, &enabled)
	if e != nil {
		hash = s.auth.PasswordHash
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(req.Password)) != nil || e != nil || !enabled {
		err := problem(401, "账号或密码错误")
		s.portalAuth.loginResult(r, err)
		return nil, err
	}
	if req.Code != "" && !s.factorAttempt(id) {
		return nil, problem(429, "请求频繁，请稍后重试")
	}
	err := s.issuePortal(w, id, hash, req.Code, nil, func(tx *sql.Tx) error {
		current, e := accessPolicy(tx)
		if e != nil {
			return e
		}
		if current.Revision != policy.Revision {
			return problem(409, "登录策略已变更，请刷新")
		}
		return nil
	})
	s.portalAuth.loginResult(r, err)
	return nil, err
}
func (s *Server) commerceNewAccount(req commerceLogin, admin bool) (any, error) {
	email, e := commerceEmail(req.Email)
	if e != nil {
		return nil, e
	}
	if !admin {
		conf, e := commerceConfig(s.db)
		if e != nil {
			return nil, e
		}
		if !conf.Registration {
			return nil, problem(403, "尚未开放个人注册")
		}
	}
	password, e := commercePass(req.Password)
	if e != nil {
		return nil, e
	}
	var id string
	e = s.db.Update(func(tx *sql.Tx) error {
		actor := "admin"
		if !admin {
			conf, e := commerceConfig(tx)
			if e != nil {
				return e
			}
			if !conf.Registration {
				return problem(403, "尚未开放个人注册")
			}
			p, err := accessPolicy(tx)
			if err != nil {
				return err
			}
			if !p.allows(email) || p.RequireEmail && (req.registrationProof == nil || req.registrationProof.Email != email || req.registrationProof.Version != p.Revision) || req.policyRevision != 0 && p.Revision != req.policyRevision || p.RegisterChallenge && req.policyRevision == 0 {
				return problem(403, "注册验证或授权已变更，请重新提交")
			}
			actor = "registration"
		}
		var e error
		id, e = commerceCreate(tx, email, password, req.Invite)
		if e != nil {
			return e
		}
		if !admin && req.registrationProof != nil {
			if err := persist.Save(tx, verifiedEmailKey(id), identity.Hash(email)); err != nil {
				return err
			}
		}
		return audit(tx, actor, "account_create", id)
	})
	return map[string]string{"id": id}, e
}

func (s *Server) commerceRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "POST /commerce/accounts", func(r *http.Request) (any, error) {
		var req commerceLogin
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		return s.commerceNewAccount(req, true)
	})
	for _, path := range []string{"login", "register", "logout", "state", "options", "action", "ticket"} {
		method := "POST"
		if path == "state" || path == "options" || path == "ticket" {
			method = "GET"
		}
		mux.HandleFunc(method+" /api/v2/portal/"+path, func(w http.ResponseWriter, r *http.Request) {
			if method == "POST" {
				r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
				typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if typ != "application/json" {
					write(w, nil, problem(415, "需发送 application/json"))
					return
				}
			}
			switch path {
			case "login", "register":
				res, e := s.commerceLogin(w, r, path == "register")
				write(w, res, e)
			case "logout":
				if c, e := r.Cookie(commerceCookie); e == nil {
					if _, e = s.db.Exec("DELETE FROM commerce_sessions WHERE digest=?", identity.Hash(c.Value)); e != nil {
						write(w, nil, e)
						return
					}
				}
				http.SetCookie(w, &http.Cookie{Name: commerceCookie, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
				write(w, nil, nil)
			case "options":
				options, e := s.portalOptions(r)
				write(w, options, e)
			default:
				id, e := commercePrincipal(s.db, r)
				if e != nil {
					write(w, nil, e)
					return
				}
				result, err := s.commerceAPI(r, id)
				write(w, result, err)
			}
		})
	}
	for _, path := range []string{"GET /commerce/state", "POST /commerce/action", "GET /commerce/ticket"} {
		s.adminRoute(mux, path, func(r *http.Request) (any, error) { return s.commerceAPI(r, "admin") })
	}
}
