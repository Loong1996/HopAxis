package control

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const adminTelegramHook = "HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE"

var botHookFormat = regexp.MustCompile(`^[a-zA-Z0-9_-]{32,256}$`)

func init() {
	registerSettings(settingsSpec{
		ID: "telegram", Group: "messages", Name: "Telegram 机器人",
		Info:          "管理员和个人机器人请使用不同的回调密钥。只保存凭据不会联系平台，开启接收、投递和业务权限需要单独确认。变更身份后请复核授权。",
		Local:         []string{"TELEGRAM_BOT_TOKEN_FILE", "TELEGRAM_ADMIN_ID", "TELEGRAM_WEBHOOK_SECRET_FILE", "TELEGRAM_USER_WEBHOOK_SECRET_FILE"},
		SecretBinding: []string{"admin_id"},
		Fields: []settingField{
			field("admin_id", "管理员 Telegram ID", "text", "填写正整数个人账号 ID。管理员机器人和私聊管理命令使用此身份。"),
			field("token", "个人机器人 Bot Token", "secret", "由 BotFather 签发。私聊投递、在线自检、切换接收方式需要此令牌。"),
			field("webhook_secret", "个人机器人回调密钥", "secret", "32–256 个字母、数字、下划线或短横线。路径 /api/v2/bots/telegram"),
			field("admin_webhook_secret", "独立管理员回调密钥", "secret", "使用另一机器人，路径 /api/v2/telegram/webhook。无需旧版管理员机器人时留空。"),
			field("receive", "允许接收个人机器人消息", "check", "仍需在平台登记回调，或另行选择接收方式。"),
			field("admin_receive", "允许独立管理员回调", "check", "只处理指定 ID 的请求。草稿需另行授权。"),
			field("outbound", "允许使用机器人令牌", "check", "开启后可自检和私聊投递。切换到长轮询后才会持续请求。"),
		},
		parse: validateBotSection("telegram"), check: checkBotSection("telegram"),
	})
	registerSettings(settingsSpec{
		ID: "discord", Group: "messages", Name: "Discord 机器人",
		Info:          "核对同一 Discord 应用的 ID、公钥和令牌。保存凭据后分别启用交互接收和私聊投递，再核对个人服务和管理员权限。",
		Local:         []string{"DISCORD_APPLICATION_ID", "DISCORD_PUBLIC_KEY", "DISCORD_BOT_TOKEN_FILE", "DISCORD_ADMIN_ID"},
		SecretBinding: []string{"application_id", "public_key", "admin_id"},
		Fields: []settingField{
			field("application_id", "Application ID", "text!", "Discord 应用的数字编号。"),
			field("public_key", "应用公钥", "text", "64 位十六进制 Ed25519 公钥。交互端点为 /api/v2/bots/discord"),
			field("admin_id", "管理员 Discord ID", "text", "填写个人账号的数字 ID。"),
			field("token", "Bot Token", "secret", "使用该应用的独立 Bot Token，不带 Bot 前缀。"),
			field("receive", "允许接收 Discord 交互", "check", "需在 Discord 登记本站交互端点。"),
			field("outbound", "允许使用机器人令牌", "check", "客户提醒和私聊发送还需要各业务的授权。"),
		},
		parse: validateBotSection("discord"), check: checkBotSection("discord"),
	})
	registerSettings(settingsSpec{
		ID: "bot-portal", Group: "messages", Name: "机器人门户地址",
		Info:   "用于生成用户登录链接及 Telegram 回调地址。只填写公网 HTTPS 根地址，不含 /admin 或 /portal。修改后请重新核对平台回调地址。",
		Local:  []string{"PORTAL_URL", "ADVERTISE"},
		Fields: []settingField{field("origin", "门户 HTTPS 根地址", "url!", "例如 https://panel.example.org")},
		parse: func(rows []settingRow) (any, error) {
			text := rows[0]["origin"]
			if e := publicSettingsURL(text); e != nil {
				return nil, e
			}
			u, e := url.Parse(text)
			if e != nil || u.Path != "" && u.Path != "/" || strings.HasSuffix(u.Host, ":") {
				return nil, problem(422, "请只填写公网 HTTPS 根地址")
			}
			rows[0]["origin"] = "https://" + u.Host
			return nil, nil
		},
	})
}

func validateBotSection(channel string) func([]settingRow) (any, error) {
	return func(rows []settingRow) (any, error) {
		c := rows[0]
		admin, token := c["admin_id"], c["token"]
		if admin != "" && !discordID(admin) {
			return nil, problem(422, "管理员 ID 须为正整数")
		}
		if token != "" && !botCredentials[channel].MatchString(token) || c["outbound"] == "1" && token == "" {
			return nil, problem(422, "请核对机器人令牌。开启令牌使用前必须填写对应凭据")
		}
		if channel == "telegram" {
			if admin != "" {
				if _, e := strconv.ParseInt(admin, 10, 53); e != nil {
					return nil, problem(422, "请核对管理员 Telegram ID")
				}
			}
			user, private := c["webhook_secret"], c["admin_webhook_secret"]
			if user != "" && !botHookFormat.MatchString(user) || private != "" && !botHookFormat.MatchString(private) || user != "" && identity.Matches(user, private) {
				return nil, problem(422, "请使用不同的 32–256 位 Telegram 回调密钥")
			}
			if c["receive"] == "1" && user == "" || c["admin_receive"] == "1" && (private == "" || admin == "") {
				return nil, problem(422, "启用接收前请填写对应回调密钥，独立管理员回调还需管理员 ID")
			}
			if token == "" && user == "" && private == "" {
				return nil, problem(422, "请至少提供一项机器人凭据")
			}
		} else {
			if !discordID(c["application_id"]) {
				return nil, problem(422, "请核对 Discord Application ID")
			}
			key, e := hex.DecodeString(c["public_key"])
			if e != nil || c["public_key"] != "" && (len(key) != ed25519.PublicKeySize || string(key) == string(make([]byte, ed25519.PublicKeySize))) || c["receive"] == "1" && len(key) == 0 {
				return nil, problem(422, "请填写 Discord 应用对应的 64 位十六进制公钥")
			}
			if token != "" && strings.EqualFold(token, c["public_key"]) {
				return nil, problem(422, "公钥与私聊令牌不得相同")
			}
			if token == "" && len(key) == 0 {
				return nil, problem(422, "请填写 Discord 公钥或令牌")
			}
		}
		return nil, nil
	}
}

func checkBotSection(channel string) func(*Server, *sql.Tx, []settingRow, []settingRow) error {
	return func(s *Server, tx *sql.Tx, old, next []settingRow) error {
		// Revoke outstanding approvals when a channel changes. Keep business
		// choices visible for review, but never transfer grants to a new identity.
		current := s.botOwner(channel)
		after := os.Getenv(botVar(channel, "ADMIN_ID"))
		application := os.Getenv("HOPAXIS_DISCORD_APPLICATION_ID")
		token := botToken(channel)
		if len(next) > 0 {
			after = next[0]["admin_id"]
			application = next[0]["application_id"]
			token = next[0]["token"]
			if next[0]["outbound"] != "1" {
				token = ""
			}
		}
		identityChanged := current != after
		if len(next) > 0 {
			// Reject credential reuse between the inbound signing secret and
			// a different platform's outgoing token, even when not active yet.
			discordSecret := s.rawBotToken("discord")
			userHook, adminHook := s.telegramSecret(tgSecretFile), s.telegramSecret(adminTelegramHook)
			if row, ok := s.webBot("telegram"); ok {
				userHook, adminHook = row["webhook_secret"], row["admin_webhook_secret"]
			}
			if channel == "discord" {
				discordSecret = next[0]["token"]
			} else {
				userHook, adminHook = next[0]["webhook_secret"], next[0]["admin_webhook_secret"]
			}
			if discordSecret != "" && (identity.Matches(discordSecret, userHook) || identity.Matches(discordSecret, adminHook)) {
				return problem(422, "机器人和回调必须分别使用独立凭据")
			}
		}
		if channel == "discord" {
			identityChanged = identityChanged || s.discordAppID() != application
			if len(next) > 0 && next[0]["token"] != "" && s.discordAppID() != application && next[0]["token"] == s.rawBotToken(channel) {
				return problem(422, "更换 Discord 应用时请提供新应用的令牌")
			}
		} else {
			beforeID, _, _ := strings.Cut(s.botToken(channel), ":")
			nextID, _, _ := strings.Cut(token, ":")
			identityChanged = identityChanged || beforeID != "" && nextID != beforeID
			// Never resume a previous polling session simply by saving credentials.
			mode, e := loadTelegramMode(tx)
			if e != nil {
				return e
			}
			if mode.Mode == "poll" || mode.Credential != "" {
				mode = telegramMode{Mode: "off", Revision: identity.Random()}
				if e = persist.Save(tx, telegramModeKey, mode); e != nil {
					return e
				}
			}
		}
		p, e := loadBotPolicy(tx)
		if e != nil {
			return e
		}
		if p.Version > 0 {
			v := &p.Telegram
			if channel == "discord" {
				v = &p.Discord
			}
			if identityChanged && (v.Operations || v.Login || v.Personal || v.Writes || v.Drafts != nil && *v.Drafts) {
				v.Paused = true
			}
			p.Version++
			p.Changed = time.Now().Unix()
			return persist.Save(tx, botPolicyKey, p)
		}
		return nil
	}
}

// A web section replaces the whole channel. Never splice a server token
// into an unrelated web identity, even when only one field is missing.
func (s *Server) webBot(channel string) (settingRow, bool) {
	if s == nil || channel != "telegram" && channel != "discord" {
		return nil, false
	}
	if item := s.setting(channel); len(item.Rows) > 0 {
		return item.Rows[0], true
	}
	return nil, false
}
func (s *Server) rawBotToken(channel string) string {
	if v, ok := s.webBot(channel); ok {
		return v["token"]
	}
	return botToken(channel)
}
func (s *Server) draftsAllowed(v botChannel, channel string) bool {
	if _, web := s.webBot(channel); web && v.Drafts == nil {
		return false
	}
	return v.draftsAllowed(channel)
}
func (s *Server) telegramWrites(p botPolicy) bool {
	if _, web := s.webBot("telegram"); web && p.Version == 0 {
		return false
	}
	return p.legacyTelegramWrite()
}
func (s *Server) botToken(channel string) string {
	if v, ok := s.webBot(channel); ok {
		if v["outbound"] == "1" {
			return v["token"]
		}
		return ""
	}
	return botToken(channel)
}
func (s *Server) botOwner(channel string) string {
	if v, ok := s.webBot(channel); ok {
		return v["admin_id"]
	}
	return os.Getenv(botVar(channel, "ADMIN_ID"))
}
func (s *Server) discordAppID() string {
	if v, ok := s.webBot("discord"); ok {
		return v["application_id"]
	}
	return os.Getenv("HOPAXIS_DISCORD_APPLICATION_ID")
}
func (s *Server) discordPublic() string {
	if v, ok := s.webBot("discord"); ok {
		if v["receive"] == "1" {
			return v["public_key"]
		}
		return ""
	}
	return os.Getenv("HOPAXIS_DISCORD_PUBLIC_KEY")
}
func (s *Server) telegramSecret(variable string) string {
	if v, ok := s.webBot("telegram"); ok {
		if variable == tgSecretFile && v["receive"] == "1" {
			return v["webhook_secret"]
		}
		if variable == adminTelegramHook && v["admin_receive"] == "1" {
			return v["admin_webhook_secret"]
		}
		return ""
	}
	return telegramSecret(variable)
}
