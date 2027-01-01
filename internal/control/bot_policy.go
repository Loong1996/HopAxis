package control

import (
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/crypto/bcrypt"
)

const botPolicyKey = "bots/controls-v1"

// Local files set the outer boundary. Panel switches only narrow those
// capabilities. Zero values retain the old read-only queries and bindings.
type botChannel struct {
	Drafts     *bool `json:"drafts,omitempty"`
	Paused     bool  `json:"paused"`
	Personal   bool  `json:"personal"`
	Writes     bool  `json:"writes"`
	Login      bool  `json:"login"`
	Operations bool  `json:"operations"`
	Updates    bool  `json:"updates"`
	Alerts     bool  `json:"alerts"`
	Guide      bool  `json:"guide"`
	Recall     int   `json:"recall"`
}
type botPolicy struct {
	Changed    int64      `json:"changed,omitempty"`
	Version    int64      `json:"version"`
	Telegram   botChannel `json:"telegram"`
	Discord    botChannel `json:"discord"`
	UserGuide  bool       `json:"user_guide"`
	AdminGuide bool       `json:"admin_guide"`
	Scopes     []string   `json:"scopes,omitempty"`
	MaxCents   int64      `json:"max_cents"`
}
type botCapabilities struct {
	Web      bool `json:"web"`
	Inbound  bool `json:"inbound"`
	Outbound bool `json:"outbound"`
	Writes   bool `json:"writes"`
	Admin    bool `json:"admin"`
	Login    bool `json:"login"`
}

var guideScopes = []string{"routes", "accounts", "grants", "hosts", "templates", "groups", "chains", "plans", "subscriptions", "ledger", "adjust", "bulletins", "settings"}

func loadBotPolicy(db persist.DB) (botPolicy, error) {
	var v botPolicy
	err := tgLoad(db, botPolicyKey, &v)
	return v, err
}
func (p botPolicy) channel(channel string) botChannel {
	if channel == "discord" {
		return p.Discord
	}
	if channel == "telegram" {
		return p.Telegram
	}
	return botChannel{Paused: true}
}
func botVar(channel, suffix string) string {
	return "HOPAXIS_" + strings.ToUpper(channel) + "_" + suffix
}

// Available capability does not activate any business behavior. Legacy
// Telegram writes and draft endpoints retain their explicit opt-in until
// an administrator saves the corresponding panel setting.
func botGrant(channel, suffix string) bool {
	if channel != "telegram" && channel != "discord" {
		return false
	}
	switch suffix {
	case "ADMIN_ALLOW_ACTIONS", "USER_ALLOW_WRITES", "ADMIN_ALLOW_DRAFTS":
		v, ok := os.LookupEnv(botVar(channel, suffix))
		return !ok || v == "1"
	}
	return false
}
func (v botChannel) draftsAllowed(channel string) bool {
	if v.Paused || !botGrant(channel, "ADMIN_ALLOW_DRAFTS") {
		return false
	}
	if v.Drafts != nil {
		return *v.Drafts
	}
	return os.Getenv(botVar(channel, "ADMIN_ALLOW_DRAFTS")) == "1"
}
func (p botPolicy) legacyTelegramWrite() bool {
	if p.Version == 0 {
		return os.Getenv(tgWrites) == "1"
	}
	return p.Telegram.Personal && p.Telegram.Writes
}
func (s *Server) botAdminID(channel string) string {
	id := s.botOwner(channel)
	if !discordID(id) || !botGrant(channel, "ADMIN_ALLOW_ACTIONS") {
		return ""
	}
	return id
}
func (s *Server) botPortal() string {
	// Never use the webhook Host header to build a login link.
	base := s.options.Advertise
	if v := os.Getenv("HOPAXIS_PORTAL_URL"); v != "" {
		base = v
	}
	if v := s.settingText("bot-portal", "origin"); v != "" {
		base = v
	}
	u, e := url.Parse(base)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return ""
	}
	return "https://" + u.Host + "/portal"
}
func (s *Server) botLimits(channel string) botCapabilities {
	var v botCapabilities
	_, v.Web = s.webBot(channel)
	switch channel {
	case "telegram":
		key := s.telegramSecret(tgSecretFile)
		v.Inbound = key != "" && !identity.Matches(key, s.telegramSecret("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE"))
	case "discord":
		pub, e := hex.DecodeString(s.discordPublic())
		v.Inbound = e == nil && len(pub) == 32 && string(pub) != string(make([]byte, 32)) && discordID(s.discordAppID())
	default:
		return v
	}
	v.Outbound = s.botToken(channel) != ""
	v.Admin = v.Inbound && s.botAdminID(channel) != ""
	v.Writes = v.Inbound && botGrant(channel, "USER_ALLOW_WRITES")
	v.Login = v.Inbound && v.Outbound && s.botPortal() != ""
	return v
}
func (s *Server) botSettings() (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, e := loadBotPolicy(s.db)
	if e != nil {
		return nil, e
	}
	mfa, e := readAdminFactor(s.db)
	if e != nil {
		return nil, e
	}
	updates, e := s.botApprovals()
	if e != nil {
		return nil, e
	}
	mode, e := s.telegramModeState()
	if e != nil {
		return nil, e
	}
	for k, c := range map[string]*botChannel{"telegram": &p.Telegram, "discord": &p.Discord} {
		if c.Drafts == nil {
			_, web := s.webBot(k)
			legacy := !web && os.Getenv(botVar(k, "ADMIN_ALLOW_DRAFTS")) == "1"
			c.Drafts = &legacy
		}
	}
	return map[string]any{"portal": s.botPortal(), "legacy_writes": p.Version == 0 && s.telegramWrites(p), "inbound": mode, "policy": p, "scopes": guideScopes, "telegram": s.botLimits("telegram"), "discord": s.botLimits("discord"),
		"bots": s.appEnabled("bots"), "assistant": s.appEnabled("assistant"), "mfa": mfa.Mode == "enabled", "approvals": updates}, nil
}

type botCredentialsCheck struct {
	Password string `json:"password"`
	OTP      string `json:"otp"`
	Confirm  bool   `json:"confirm"`
}

func (s *Server) botAuthenticate(r *http.Request, cred botCredentialsCheck, apply func(*sql.Tx, string) error) error {
	session := browserHash(r, cookieName)
	if !cred.Confirm || session == "" || len(cred.Password) > 72 || !s.factorAttempt("bot-admin:"+session) || bcrypt.CompareHashAndPassword(s.auth.PasswordHash, []byte(cred.Password)) != nil {
		return problem(403, "需要管理员重新确认，请核对密码和请求范围")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.sessions[session]) {
		return problem(401, "请重新登录")
	}
	return s.db.Update(func(tx *sql.Tx) error {
		f, e := readAdminFactor(tx)
		if e != nil {
			return e
		}
		if f.Mode == "enabled" {
			if e = f.consume(tx, cred.OTP); e != nil {
				return e
			}
			if e = persist.Save(tx, adminFactorKey, f); e != nil {
				return e
			}
		}
		return apply(tx, session)
	})
}
func (s *Server) saveBotSettings(r *http.Request) (any, error) {
	var cmd struct {
		botCredentialsCheck
		Policy botPolicy `json:"policy"`
	}
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	p := cmd.Policy
	if p.MaxCents < 0 || p.MaxCents > 10000000 || len(p.Scopes) > len(guideScopes) {
		return nil, problem(422, "请核对助手的操作范围和单笔调账上限")
	}
	for i, scope := range p.Scopes {
		if !slices.Contains(guideScopes, scope) || slices.Contains(p.Scopes[:i], scope) || scope == "adjust" && p.MaxCents == 0 {
			return nil, problem(422, "调账需指定正数上限，不能重复授权")
		}
	}
	for _, channel := range []string{"telegram", "discord"} {
		v := p.channel(channel)
		if v.Paused {
			continue
		}
		caps := s.botLimits(channel)
		if v.Drafts != nil && *v.Drafts && (!botGrant(channel, "ADMIN_ALLOW_DRAFTS") || !discordID(s.botOwner(channel))) {
			return nil, problem(422, channel+" 需要配置管理员身份并允许草稿")
		}
		if v.Personal && !caps.Inbound || v.Writes && (!v.Personal || !caps.Writes) || v.Login && (!v.Personal || !caps.Login) || v.Operations && !caps.Admin || v.Updates && !v.Operations || v.Alerts && (!v.Operations || !caps.Outbound) || v.Guide && (!v.Operations && !v.Writes) || v.Recall != 0 && (v.Recall < 30 || v.Recall > 1200 || !caps.Outbound || !v.Guide) {
			return nil, problem(422, channel+" 请先核对接入凭据和通道授权")
		}
	}
	err := s.botAuthenticate(r, cmd.botCredentialsCheck, func(tx *sql.Tx, session string) error {
		previous, e := loadBotPolicy(tx)
		if e != nil {
			return e
		}
		if previous.Version != p.Version {
			return problem(409, "机器人授权已更新，请刷新后重新核对")
		}
		p.Version++
		p.Changed = time.Now().Unix()
		if e = persist.Save(tx, botPolicyKey, p); e != nil {
			return e
		}
		return audit(tx, "admin", "bot_permissions", memberHash(p))
	})
	if err != nil {
		return nil, err
	}
	return s.botSettings()
}
func init() {
	register(module{Settings: "telegram,discord,bot-portal", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /bots/control", func(*http.Request) (any, error) { return s.botSettings() })
		s.adminRoute(m, "POST /bots/control", s.saveBotSettings)
		s.adminRoute(m, "POST /bots/update", s.botUpdateAuthorize)
	}})
}
