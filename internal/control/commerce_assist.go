package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const supportHeader = "X-HopAxis-Support"
const supportCookie = "__Host-hopaxis-assist-"

func (s *Server) supportRequest(r *http.Request) (any, error) {
	var in struct {
		Account  string   `json:"account"`
		Actions  []string `json:"actions"`
		Reason   string   `json:"reason"`
		Revision int64    `json:"revision"`
	}
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	if !commerceText(in.Reason, 160) || !commerceKey.MatchString(in.Account) || len(in.Actions) > 7 {
		return nil, problem(422, "请提交目标账号与本次诊断原因")
	}
	origin := sshSession(r)
	if origin == "" || !s.portalAuth.allow("support/"+origin, 20, time.Minute) {
		return nil, problem(429, "临时支持请求过于频繁")
	}
	entry := identity.Random() + identity.Random()
	now := time.Now().Unix()
	proof := portalProof{Purpose: "support-entry", Account: in.Account, Version: in.Revision, Browser: origin, Issued: now, Expires: now + 60, Actions: in.Actions}
	err := s.db.Update(func(tx *sql.Tx) error {
		policy, e := accessPolicy(tx)
		if e != nil {
			return e
		}
		if !policy.Support || policy.Revision != in.Revision {
			return problem(403, "临时支持未启用或授权已更新")
		}
		for i, action := range in.Actions {
			if !slices.Contains(policy.SupportActions, action) || slices.Contains(in.Actions[:i], action) {
				return problem(403, "当前策略不允许该代操作")
			}
		}
		_, proof.Security, e = portalSecurity(tx, in.Account)
		if e != nil {
			return problem(404, "未找到可支持的账号")
		}
		return audit(tx, "admin", "support_request", in.Account+"/"+in.Reason)
	})
	if err != nil {
		return nil, err
	}
	if err = s.portalAuth.issue("support-entry/"+identity.Hash(entry), proof); err != nil {
		return nil, err
	}
	return map[string]any{"entry": entry, "expires": proof.Expires}, nil
}

func supportPrincipal(db persist.DB, f portalProof) (string, error) {
	denied := problem(401, "临时支持授权已失效，请返回管理台")
	p, e := accessPolicy(db)
	if e != nil {
		return "", e
	}
	if !p.Support || p.Revision != f.Version || f.Expires <= time.Now().Unix() {
		return "", denied
	}
	_, sec, e := portalSecurity(db, f.Account)
	if e != nil || !identity.Matches(sec, f.Security) {
		return "", denied
	}
	return f.Account, nil
}
func (s *Server) supportAdmin(r *http.Request) string {
	if r.Header.Get("Authorization") != "" {
		return ""
	}
	p, ok := s.authenticate(r)
	if !ok || p.scope != "admin" || p.staff != nil {
		return ""
	}
	return sshSession(r)
}

func (s *Server) enterSupport(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Entry string `json:"entry"`
	}
	if err := portalJSON(w, r, &in); err != nil {
		return nil, err
	}
	actor := s.supportAdmin(r)
	if actor == "" {
		return nil, problem(403, "请使用发起支持的管理员会话")
	}
	f, ok := s.portalAuth.lookup("support-entry/"+identity.Hash(in.Entry), true)
	if !ok || !identity.Matches(actor, f.Browser) {
		return nil, problem(403, "临时支持链接无效或已过期")
	}
	if _, e := supportPrincipal(s.db, f); e != nil {
		return nil, e
	}
	tab, secret := identity.Random(), identity.Random()+identity.Random()
	f.Purpose, f.Binding, f.Expires = "support", tab, time.Now().Unix()+300
	if e := audit(s.db, "admin", "support_enter", f.Account); e != nil {
		return nil, e
	}
	if e := s.portalAuth.issue("support/"+identity.Hash(secret), f); e != nil {
		return nil, e
	}
	http.SetCookie(w, &http.Cookie{Name: supportCookie + tab, Value: secret, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Path: "/", MaxAge: 300})
	return map[string]any{"tab": tab, "account": f.Account, "expires": f.Expires}, nil
}

func (s *Server) leaveSupport(w http.ResponseWriter, r *http.Request) (any, error) {
	var in *struct{}
	if e := portalJSON(w, r, &in); e != nil || in == nil {
		return nil, problem(400, "仅接受空请求对象")
	}
	f := supportMode(r)
	if f == nil {
		return nil, problem(401, "未进入支持会话")
	}
	name := supportCookie + f.Binding
	s.portalAuth.lookup("support/"+browserHash(r, name), true)
	http.SetCookie(w, &http.Cookie{Name: name, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Path: "/", MaxAge: -1})
	return nil, audit(s.db, "admin", "support_leave", f.Account)
}

// The tab name has no authority. A separate secure cookie, the original
// administrator session, the account generation and current policy all apply.
// A request opting into support can never fall through to an admin/customer
// session, even if the same browser already has both kinds of cookies.
func (s *Server) commerceSupportGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tab := r.Header.Get(supportHeader)
		if tab == "" {
			next.ServeHTTP(w, r)
			return
		}
		refuse := func() { write(w, nil, problem(403, "当前临时支持会话无权执行此操作")) }
		if !commerceKey.MatchString(tab) || !s.appEnabled("commerce") {
			refuse()
			return
		}
		admin := s.supportAdmin(r)
		f, ok := s.portalAuth.lookup("support/"+browserHash(r, supportCookie+tab), false)
		if !ok || f.Binding != tab || admin == "" || !identity.Matches(admin, f.Browser) {
			write(w, nil, problem(401, "临时支持会话已失效"))
			return
		}
		if _, e := supportPrincipal(s.db, f); e != nil {
			write(w, nil, e)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v2/portal/state", "GET /api/v2/portal/selfservice", "GET /api/v2/portal/renewals",
			"GET /api/v2/portal/account-limits", "GET /api/v2/portal/metered", "GET /api/v2/portal/history",
			"GET /api/v2/portal/bulletins", "GET /api/v2/portal/notices", "POST /api/v2/portal/support/leave":
		case "POST /api/v2/portal/selfservice":
			b, e := io.ReadAll(io.LimitReader(r.Body, 16385))
			var q struct {
				Action string `json:"action"`
			}
			if e != nil || len(b) > 16384 || json.Unmarshal(b, &q) != nil || !slices.Contains(f.Actions, q.Action) {
				refuse()
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
		default:
			refuse()
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), supportContextKey{}, &f)))
	})
}

// Check consent on both sides of the handoff. A current private binding
// authorizes message delivery only. Sign-in requires an explicit opt-in.
func (s *Server) authorizedPortalBot(tx *sql.Tx, user, channel, binding string) (int64, error) {
	if user == "" || !s.appEnabled("commerce") || !s.appEnabled("bots") || binding == "" || s.botToken(channel) == "" {
		return 0, problem(403, "此通道尚未授权一次性登录")
	}
	policy, err := loadBotPolicy(tx)
	mode := policy.channel(channel)
	if err != nil || mode.Paused || !mode.Personal || !mode.Login {
		return 0, problem(403, "此通道尚未授权一次性登录")
	}
	recipient, generation, err := s.botDestination(tx, user, channel)
	if err != nil || recipient == "" || generation != binding ||
		!loginChatEnabled(tx, chatActor{Channel: channel, Account: user, Subject: s.botSubject(channel, recipient), Generation: generation}) {
		return 0, problem(403, "私聊绑定或本人登录授权已变更")
	}
	return policy.Version, nil
}

func (s *Server) commerceBotLogin(tx *sql.Tx, user, channel, binding string) (string, error) {
	version, err := s.authorizedPortalBot(tx, user, channel, binding)
	if err != nil {
		return "", err
	}
	_, security, err := portalSecurity(tx, user)
	if err != nil {
		return "", problem(403, "账号不可用")
	}
	token := identity.Random() + identity.Random()
	claim := portalProof{Version: version, Purpose: "login", Account: user, Channel: channel, Security: security, Binding: binding, Expires: time.Now().Unix() + 120}
	if err = audit(tx, "portal:"+user, "bot_login_issue", channel); err != nil {
		return "", err
	}
	if err = s.portalAuth.issue("bot/"+identity.Hash(token), claim); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Server) finishBotLogin(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		portalChallenge
		Token string `json:"token"`
		Code  string `json:"code"`
	}
	if e := portalJSON(w, r, &in); e != nil {
		return nil, e
	}
	if !s.appEnabled("bots") || !s.portalAuth.allow("bot-login/"+portalIP(r), 10, time.Minute) {
		return nil, problem(403, "一次性登录不可用")
	}
	p, e := accessPolicy(s.db)
	if e != nil {
		return nil, e
	}
	if e = s.verifyChallenge(r, p, "login", in.portalChallenge); e != nil {
		return nil, e
	}
	f, ok := s.portalAuth.lookup("bot/"+identity.Hash(in.Token), true)
	if !ok || f.Purpose != "login" || !s.factorAttempt(f.Account) {
		return nil, problem(403, "登录凭据无效或已过期")
	}
	err := s.issuePortal(w, f.Account, nil, in.Code, nil, func(tx *sql.Tx) error {
		version, err := s.authorizedPortalBot(tx, f.Account, f.Channel, f.Binding)
		if err != nil || version != f.Version {
			return problem(403, "原通道的登录授权已变化")
		}
		_, state, check := portalSecurity(tx, f.Account)
		if check != nil || !identity.Matches(state, f.Security) {
			return problem(403, "原账号或私聊绑定已变化")
		}
		return nil
	})
	s.portalAuth.loginResult(r, err)
	return nil, err
}

func init() {
	register(module{App: "commerce", Routes: func(s *Server, mux *http.ServeMux) {
		s.commerceAccessRoutes(mux)
		s.adminRoute(mux, "POST /commerce/support", s.supportRequest)
		for path, handler := range map[string]func(http.ResponseWriter, *http.Request) (any, error){
			"support/enter": s.enterSupport, "support/leave": s.leaveSupport,
			"login/once": s.finishBotLogin, "challenge": s.startChallenge,
			"security/code": s.startPortalCode,
			"security/reset": func(w http.ResponseWriter, r *http.Request) (any, error) {
				return nil, s.completePortalCode(w, r, false)
			},
			"security/verify": func(w http.ResponseWriter, r *http.Request) (any, error) {
				return nil, s.completePortalCode(w, r, true)
			},
		} {
			mux.HandleFunc("POST /api/v2/portal/"+path, func(w http.ResponseWriter, r *http.Request) { result, e := handler(w, r); write(w, result, e) })
		}
		mux.HandleFunc("GET /api/v2/portal/challenge/{kind}/{id}", s.showChallenge)
	}})
}
