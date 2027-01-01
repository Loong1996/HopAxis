package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func init() { register(module{App: "bots", Routes: (*Server).discordRoutes}) }

type discordBot struct {
	server     *Server
	app, admin string
	key        ed25519.PublicKey
	drafts     bool
}

func discordID(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == id
}

func (s *Server) discordRoutes(mux *http.ServeMux) {
	bot := discordBot{server: s, app: os.Getenv("HOPAXIS_DISCORD_APPLICATION_ID"), admin: os.Getenv("HOPAXIS_DISCORD_ADMIN_ID")}
	key, err := hex.DecodeString(os.Getenv("HOPAXIS_DISCORD_PUBLIC_KEY"))
	if discordID(bot.app) && err == nil && len(key) == ed25519.PublicKeySize && string(key) != string(make([]byte, ed25519.PublicKeySize)) {
		bot.key = key
		bot.drafts = discordID(bot.admin) && botGrant("discord", "ADMIN_ALLOW_DRAFTS")
		mux.HandleFunc("POST /api/v2/bots/discord", bot.interaction)
	}
	// Keep revocation available even if the operator has disabled the endpoint.
	mux.HandleFunc("GET /api/v2/portal/discord", bot.portal)
	mux.HandleFunc("POST /api/v2/portal/discord", bot.portal)
}

type discordInteraction struct {
	ID          string          `json:"id"`
	Application string          `json:"application_id"`
	Type        int             `json:"type"`
	Context     *int            `json:"context"`
	Guild       string          `json:"guild_id"`
	Member      json.RawMessage `json:"member"`
	Channel     *struct {
		Type int `json:"type"`
	} `json:"channel"`
	User struct {
		ID       string `json:"id"`
		Bot      bool   `json:"bot"`
		System   bool   `json:"system"`
		Username string `json:"username"`
		Display  string `json:"global_name"`
	} `json:"user"`
	Data struct {
		CustomID  string `json:"custom_id"`
		Component int    `json:"component_type"`
		Name      string `json:"name"`
		Type      int    `json:"type"`
		Options   []struct {
			Name  string `json:"name"`
			Type  int    `json:"type"`
			Value string `json:"value"`
		} `json:"options"`
	} `json:"data"`
}

func (b discordBot) verify(h http.Header, body []byte) bool {
	stamps, sigs := h.Values("X-Signature-Timestamp"), h.Values("X-Signature-Ed25519")
	if len(stamps) != 1 || len(sigs) != 1 || len(sigs[0]) != 2*ed25519.SignatureSize {
		return false
	}
	stamp, err := strconv.ParseInt(stamps[0], 10, 64)
	now := time.Now().Unix()
	if err != nil || stamp < now-120 || stamp > now+10 || strconv.FormatInt(stamp, 10) != stamps[0] {
		return false
	}
	sig, err := hex.DecodeString(sigs[0])
	return err == nil && ed25519.Verify(b.key, append([]byte(stamps[0]), body...), sig)
}

func discordReply(w http.ResponseWriter, content string) {
	write(w, map[string]any{"type": 4, "data": map[string]any{
		"content": content, "flags": 64, "allowed_mentions": map[string]any{"parse": []string{}},
	}}, nil)
}

func (b discordBot) interaction(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2200*time.Millisecond)
	defer cancel()
	deadline, _ := ctx.Deadline()
	_ = http.NewResponseController(w).SetReadDeadline(deadline)
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		write(w, nil, problem(415, "请求须使用 application/json"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		write(w, nil, problem(400, "无法读取 Discord 请求"))
		return
	}
	if r.URL.RawQuery != "" || !b.verify(r.Header, body) {
		write(w, nil, problem(401, "Discord 请求验证失败"))
		return
	}
	var in discordInteraction
	if json.Unmarshal(body, &in) != nil {
		write(w, nil, problem(400, "无效的 Discord 请求"))
		return
	}
	if in.Application != b.app && !(in.Type == 1 && in.Application == "") {
		write(w, nil, problem(401, "Discord 应用不匹配"))
		return
	}
	if in.Type == 1 {
		write(w, map[string]int{"type": 1}, nil)
		return
	}
	if !(in.Type == 2 && in.Data.Type == 1 || in.Type == 3 && in.Data.Component == 2) || !discordID(in.ID) {
		write(w, nil, problem(400, "仅支持斜杠命令"))
		return
	}
	// PRIVATE_CHANNEL also includes group DMs. Only BOT_DM is safe for codes.
	if in.Context == nil || *in.Context != 1 || in.Guild != "" || len(in.Member) != 0 ||
		(in.Channel != nil && in.Channel.Type != 1) || !discordID(in.User.ID) || in.User.Bot || in.User.System {
		discordReply(w, "请在与 HopAxis 机器人的一对一私聊中使用。")
		return
	}
	p, err := loadBotPolicy(b.server.db)
	if err != nil || p.Discord.Paused {
		discordReply(w, "该通道已暂停。")
		return
	}
	opts := in.Data.Options
	if in.Type == 3 || in.Data.Name == "ops" || in.Data.Name == "hx" || in.Data.Name == "ai" {
		raw := "/" + in.Data.Name
		if in.Type == 3 {
			raw = in.Data.CustomID
		} else if len(opts) > 0 {
			if len(opts) != 1 || opts[0].Name != "command" || opts[0].Type != 3 || strings.TrimSpace(opts[0].Value) == "" {
				discordReply(w, "请在 command 中填写命令。")
				return
			}
			raw += " " + opts[0].Value
		}
		cmd, ok := parseChat(raw, in.Type == 3)
		if !ok {
			discordReply(w, "不支持此操作。")
			return
		}
		answer := b.handlePrivate(ctx, in, cmd)
		write(w, map[string]any{"type": 4, "data": discordData(answer, true)}, nil)
		return
	}
	switch in.Data.Name {
	case "draft":
		if !b.drafts || !p.Discord.draftsAllowed("discord") || in.User.ID != b.admin || !b.server.appEnabled("assistant") {
			discordReply(w, "不支持此命令。")
			return
		}
		if len(opts) != 1 || opts[0].Type != 3 || opts[0].Name != "change" || opts[0].Value == "" {
			discordReply(w, "请在 change 中填写一条线路的变更描述。")
			return
		}
	case "bind":
		if len(opts) != 1 || opts[0].Type != 3 || opts[0].Name != "code" || len(opts[0].Value) < 20 || len(opts[0].Value) > 80 {
			discordReply(w, "请在用户中心生成绑定码后使用 /bind。")
			return
		}
	case "status", "traffic", "plan", "tickets":
		if len(opts) != 0 {
			discordReply(w, "此命令不接受参数。")
			return
		}
	default:
		discordReply(w, "不支持此命令。")
		return
	}
	text, err := b.handle(ctx, in)
	if err != nil {
		text = "暂时无法处理，请稍后在用户中心核对状态。"
	}
	discordReply(w, text)
}

type discordReceipt struct {
	ID   string
	User string
	At   int64
}

// Persist receipts in the same single-writer transaction as code consumption.
// Never evict a still-valid receipt just to admit another request.
func discordClaim(tx *sql.Tx, id, user string, now int64) (string, error) {
	const key = "discord/receipts"
	var all []discordReceipt
	if err := persist.Load(tx, key, &all); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	kept := all[:0]
	recent := 0
	for _, r := range all {
		if r.At < now-150 {
			continue
		}
		if id == r.ID {
			return "此请求已处理。", nil
		}
		if user == r.User && r.At > now-60 {
			recent++
		}
		kept = append(kept, r)
	}
	if recent >= 15 || len(kept) >= 1024 {
		return "请求频繁，请稍后再试。", nil
	}
	return "", persist.Save(tx, key, append(kept, discordReceipt{id, user, now}))
}

func (b discordBot) handle(ctx context.Context, in discordInteraction) (string, error) {
	tx, err := b.server.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	user := identity.Hash(b.app + "/" + in.User.ID)
	now := time.Now().Unix()
	if msg, err := discordClaim(tx, in.ID, user, now); err != nil || msg != "" {
		return msg, err
	}
	// Only a locally designated ID may request admin operations. Do not
	// trust Discord roles, app_permissions or an account name for privilege.
	if in.User.ID == b.admin && (in.Data.Name == "status" || in.Data.Name == "draft" && b.drafts) {
		if in.Data.Name == "draft" {
			policy, err := loadBotPolicy(tx)
			if err != nil || !policy.Discord.draftsAllowed("discord") {
				return "不支持此命令。", err
			}
		}
		// Commit the replay receipt and release the writer before previewing.
		if err = tx.Commit(); err != nil {
			return "", err
		}
		if in.Data.Name == "draft" {
			return b.server.assistantBotDraft(ctx, "discord", in.Data.Options[0].Value), nil
		}
		report, err := b.server.assistantQuery(ctx, assistant.Query{Topic: assistant.Nodes})
		if err != nil {
			return "", err
		}
		return report.Summary(), nil
	}
	text, err := b.accountCommand(tx, in, user, now)
	if err != nil {
		return "", err
	}
	return text, tx.Commit()
}
