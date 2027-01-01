package control

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const telegramLoginReceipts = "bots/signin/telegram/v1"

var loginField = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")

func telegramHMAC(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

// The widget and the Mini App use distinct Telegram verification schemes.
// Do not trust profile names, unverified IDs, client timestamps or initDataUnsafe.
func telegramLoginProof(method, raw, token string, now int64) (string, string, error) {
	denied := problem(403, "Telegram 签名无效或已过期，请从本人客户端重新开始")
	fields, e := url.ParseQuery(raw)
	if e != nil || token == "" || len(fields) > 32 {
		return "", "", denied
	}
	lines := []string{}
	for k, v := range fields {
		if len(v) != 1 || !loginField.MatchString(k) || strings.ContainsAny(v[0], "\n\r\x00") {
			return "", "", denied
		}
		if k != "hash" {
			lines = append(lines, k+"="+v[0])
		}
	}
	slices.Sort(lines)
	given, e := hex.DecodeString(fields.Get("hash"))
	if e != nil || len(given) != 32 {
		return "", "", denied
	}
	date, e := strconv.ParseInt(fields.Get("auth_date"), 10, 64)
	if e != nil || date < now-120 || date > now+10 {
		return "", "", denied
	}
	var key []byte
	var id string
	switch method {
	case "widget":
		digest := sha256.Sum256([]byte(token))
		key = digest[:]
		id = fields.Get("id")
	case "webapp":
		key = telegramHMAC([]byte("WebAppData"), token)
		var user struct {
			ID  int64 `json:"id"`
			Bot bool  `json:"is_bot"`
		}
		if json.Unmarshal([]byte(fields.Get("user")), &user) != nil || user.Bot || user.ID <= 0 {
			return "", "", denied
		}
		id = strconv.FormatInt(user.ID, 10)
	default:
		return "", "", denied
	}
	if !discordID(id) || !hmac.Equal(given, telegramHMAC(key, strings.Join(lines, "\n"))) {
		return "", "", denied
	}
	return id, identity.Hash(string(given)), nil
}

type botSigninCommand struct {
	Action  string `json:"action"`
	Data    string `json:"data"`
	Channel string `json:"channel"`
	Code    string `json:"code"`
	Browser string `json:"browser"`
	Pin     string `json:"pin"`
}

func init() {
	register(module{Settings: "telegram,discord,bot-portal", App: "bots", Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("GET /api/v2/bots/signin", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, botSigninPage)
		})
		m.HandleFunc("POST /api/v2/bots/signin", func(w http.ResponseWriter, r *http.Request) { v, e := s.botSignin(r); write(w, v, e) })
	}})
}

const botSigninPage = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>HopAxis · 本人私聊登录</title>
<link rel="stylesheet" href="/assets/style.css"><link rel="stylesheet" href="/assets/commerce.css"><link rel="stylesheet" href="/assets/portal.css">
<script type="module" src="/assets/bot-signin.js"></script></head>
<body><main class="biz-page"><section class="biz-auth glass"><h1>本人私聊登录</h1>
<p>请先在用户中心绑定私聊账号并授权登录。只在本人打开的页面操作，不向他人发送确认码。</p>
<div id="bot-signin"></div><p id="result" role="status">正在核对通道…</p>
<a href="/portal">返回用户中心</a></section></main></body></html>`

func (s *Server) personalLogin(p botPolicy, channel string) bool {
	m := p.channel(channel)
	return m.Personal && m.Login && !m.Paused && s.botLimits(channel).Login
}
func (s *Server) hasBotSignin() bool {
	if !s.appEnabled("bots") {
		return false
	}
	policy, e := loadBotPolicy(s.db)
	return e == nil && (s.personalLogin(policy, "telegram") || s.personalLogin(policy, "discord"))
}

func (s *Server) botSignin(r *http.Request) (any, error) {
	var in botSigninCommand
	if e := bulletinRequest(r, &in, 24<<10); e != nil {
		return nil, e
	}
	if supportMode(r) != nil || !s.appEnabled("commerce") {
		return nil, problem(403, "此入口不可用")
	}
	if !s.portalAuth.allow("personal-signin/"+portalIP(r), 60, time.Minute) {
		return nil, problem(429, "操作过于频繁，请稍后再试")
	}
	p, e := loadBotPolicy(s.db)
	if e != nil {
		return nil, e
	}
	allowed := func(channel string) bool { return s.personalLogin(p, channel) }
	if in.Action == "status" {
		id := ""
		if allowed("telegram") {
			id, _, _ = strings.Cut(s.botToken("telegram"), ":")
		}
		return map[string]any{"telegram": id, "discord": allowed("discord")}, nil
	}
	if !allowed(in.Channel) {
		return nil, problem(403, "私聊登录未启用")
	}
	switch in.Action {
	case "start":
		if !s.portalAuth.allow("mobile-start/"+portalIP(r), 5, time.Minute) {
			return nil, problem(429, "请稍后再试")
		}
		code, browser := identity.Random(), identity.Random()
		f := portalProof{Browser: identity.Hash(browser), Purpose: "mobile", Channel: in.Channel, Expires: time.Now().Unix() + 180, Version: p.Version}
		if e = s.portalAuth.issue("mobile/"+identity.Hash(code), f); e != nil {
			return nil, e
		}
		return map[string]any{"code": code, "browser": browser, "expires": f.Expires}, nil
	case "poll":
		return s.pollBotSignin(in, p)
	case "webapp", "widget":
		if in.Channel != "telegram" {
			return nil, problem(400, "仅支持 Telegram")
		}
		id, receipt, e := telegramLoginProof(in.Action, in.Data, s.botToken("telegram"), time.Now().Unix())
		if e != nil {
			return nil, e
		}
		var token string
		err := s.db.Update(func(tx *sql.Tx) error {
			a, e := s.botIdentity(tx, "telegram", id, false, p)
			if e != nil || !loginChatEnabled(tx, a) {
				return problem(403, "请先核对本人绑定和登录授权")
			}
			receipts := map[string]int64{}
			if e = tgLoad(tx, telegramLoginReceipts, &receipts); e != nil {
				return e
			}
			now := time.Now().Unix()
			for k, t := range receipts {
				if t <= now {
					delete(receipts, k)
				}
			}
			if receipts[receipt] != 0 || len(receipts) >= 4096 {
				return problem(403, "登录证明已使用，请重新打开组件")
			}
			receipts[receipt] = now + 150
			if e = persist.Save(tx, telegramLoginReceipts, receipts); e != nil {
				return e
			}
			if e = audit(tx, a.label(), "bot_signin", in.Action); e != nil {
				return e
			}
			token, e = s.commerceBotLogin(tx, a.Account, "telegram", a.Generation)
			return e
		})
		return map[string]string{"token": token}, err
	}
	return nil, problem(400, "不支持该登录方式")
}

// The private challenge and the browser secret travel separately. Even a
// forwarded command and an accidental approval do not authorize the browser
// without the independent PIN returned to the bound DM.
func (s *Server) approveMobile(tx *sql.Tx, a chatActor, p botPolicy, digest string) (botReply, error) {
	key := "mobile/" + digest
	f, ok := s.portalAuth.lookup(key, false)
	if !ok || f.Channel != a.Channel || f.Version != p.Version || f.Ready || !s.botLimits(a.Channel).Login || !loginChatEnabled(tx, a) {
		return message("登录请求已过期或授权已变化。"), nil
	}
	if _, e := s.authorizedPortalBot(tx, a.Account, a.Channel, a.Generation); e != nil {
		return botReply{}, e
	}
	if e := audit(tx, a.label(), "bot_mobile_confirm", a.Channel); e != nil {
		return botReply{}, e
	}
	pin := identity.Random()[:10]
	f.Account = a.Account
	f.Security = a.Security
	f.Binding = a.Generation
	f.Ready = true
	f.Digest = identity.Hash(pin)
	if e := s.portalAuth.issue(key, f); e != nil {
		return botReply{}, e
	}
	return message("仅在本人发起请求的页面输入以下回填码，切勿转发：\n" + pin), nil
}
func (s *Server) pollBotSignin(in botSigninCommand, p botPolicy) (any, error) {
	key := "mobile/" + identity.Hash(in.Code)
	f, ok := s.portalAuth.lookup(key, false)
	denied := problem(403, "登录已过期或验证失败，请重新发起")
	if !ok || f.Channel != in.Channel || f.Version != p.Version || !identity.Matches(f.Browser, identity.Hash(in.Browser)) {
		return nil, denied
	}
	if !f.Ready || in.Pin == "" {
		return map[string]bool{"ready": f.Ready}, nil
	}
	f, ok = s.portalAuth.lookup(key, true)
	if !ok || !identity.Matches(identity.Hash(in.Pin), f.Digest) {
		return nil, denied
	}
	var token string
	err := s.db.Update(func(tx *sql.Tx) error {
		v, e := s.authorizedPortalBot(tx, f.Account, f.Channel, f.Binding)
		if e != nil || v != f.Version {
			return denied
		}
		_, security, e := portalSecurity(tx, f.Account)
		if e != nil || !identity.Matches(security, f.Security) {
			return denied
		}
		token, e = s.commerceBotLogin(tx, f.Account, f.Channel, f.Binding)
		return e
	})
	return map[string]string{"token": token}, err
}
