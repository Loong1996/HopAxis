package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/time/rate"
)

const telegramModeKey = "telegram/inbound/v1"

type telegramMode struct {
	Mode       string `json:"mode"`
	Revision   string `json:"revision"`
	Offset     int64  `json:"offset"`
	Last       int64  `json:"last"`
	Error      string `json:"error"`
	Credential string `json:"credential,omitempty"`
}

func loadTelegramMode(db persist.DB) (telegramMode, error) {
	var v telegramMode
	e := tgLoad(db, telegramModeKey, &v)
	if v.Mode == "" {
		v.Mode = "webhook"
	}
	return v, e
}

func (s *Server) telegramPublicHook() string {
	u, e := url.Parse(s.botPortal())
	if e != nil || u.Hostname() == "" || !slices.Contains([]string{"", "443", "80", "88", "8443"}, u.Port()) {
		return ""
	}
	return "https://" + u.Host + tgPath
}

type telegramClient struct {
	token     string
	transport http.RoundTripper
}

func (c telegramClient) call(ctx context.Context, method string, body, dst any) error {
	failed := problem(502, "Telegram 未确认请求，请核对令牌、网络、回调证书或其他轮询实例")
	if !botCredentials["telegram"].MatchString(c.token) || !slices.Contains([]string{"getMe", "getWebhookInfo", "getUpdates", "deleteWebhook", "setWebhook", "sendMessage", "answerCallbackQuery"}, method) {
		return failed
	}
	raw, e := json.Marshal(body)
	if e != nil {
		return failed
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+c.token+"/"+method, bytes.NewReader(raw))
	if e != nil {
		return failed
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 23 * time.Second, Transport: c.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return failed
	}
	defer resp.Body.Close()
	var payload struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 512<<10+1))
	if e != nil || len(b) > 512<<10 || resp.StatusCode != 200 || json.Unmarshal(b, &payload) != nil || !payload.OK || len(payload.Result) == 0 || bytes.Equal(payload.Result, []byte("null")) {
		return failed
	}
	if dst != nil && json.Unmarshal(payload.Result, dst) != nil {
		return failed
	}
	return nil
}

var telegramTransition sync.Mutex

func init() {
	register(module{Settings: "telegram,bot-portal", App: "bots", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "POST /bots/telegram/mode", func(r *http.Request) (any, error) { return s.changeTelegramMode(r, http.DefaultTransport) })
	}, Run: func(ctx context.Context, s *Server) {
		guard := rate.NewLimiter(8, 16)
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				s.pollTelegram(ctx, http.DefaultTransport, guard)
			}
		}
	}})
}
func (s *Server) telegramModeState() (map[string]any, error) {
	m, e := loadTelegramMode(s.db)
	changed := m.Credential != "" && m.Credential != identity.Hash(s.botToken("telegram"))
	m.Credential = ""
	return map[string]any{"settings": m, "changed": changed, "webhook": s.telegramPublicHook()}, e
}
func (s *Server) changeTelegramMode(r *http.Request, tr http.RoundTripper) (any, error) {
	var cmd struct {
		botCredentialsCheck
		Mode     string `json:"mode"`
		Revision string `json:"revision"`
	}
	if e := bulletinRequest(r, &cmd, 4096); e != nil {
		return nil, e
	}
	if !slices.Contains([]string{"check", "webhook", "poll", "off"}, cmd.Mode) {
		return nil, problem(422, "请选择长轮询、Webhook、停止或自检")
	}
	if !telegramTransition.TryLock() {
		return nil, problem(409, "正在切换接收方式")
	}
	defer telegramTransition.Unlock()
	client := telegramClient{s.botToken("telegram"), tr}
	hook := s.telegramPublicHook()
	secret := s.telegramSecret(tgSecretFile)
	if cmd.Mode != "off" && (!s.botLimits("telegram").Inbound || client.token == "") {
		return nil, problem(422, "请在接入凭据中配置个人回调密钥和 Bot Token，并允许接收和使用令牌")
	}
	if cmd.Mode == "webhook" && hook == "" {
		return nil, problem(422, "外部 HTTPS 地址仅允许端口 443、80、88 或 8443。可改用长轮询")
	}
	if e := s.botAuthenticate(r, cmd.botCredentialsCheck, func(tx *sql.Tx, _ string) error {
		v, e := loadTelegramMode(tx)
		if e != nil {
			return e
		}
		if v.Revision != cmd.Revision {
			return problem(409, "接收配置已变化，请刷新")
		}
		return audit(tx, "admin", "telegram_mode_request", cmd.Mode)
	}); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Second)
	defer cancel()
	if cmd.Mode == "check" {
		var me struct {
			ID       int64
			Username string
			Bot      bool `json:"is_bot"`
		}
		var info struct {
			URL     string
			Pending int      `json:"pending_update_count"`
			Last    int64    `json:"last_error_date"`
			Allowed []string `json:"allowed_updates"`
		}
		if e := client.call(ctx, "getMe", struct{}{}, &me); e != nil {
			return nil, e
		}
		if !me.Bot || me.ID <= 0 {
			return nil, problem(502, "未能确认机器人身份")
		}
		if e := client.call(ctx, "getWebhookInfo", struct{}{}, &info); e != nil {
			return nil, e
		}
		return map[string]any{"username": botText(me.Username, 64), "pending": info.Pending, "last_error": info.Last, "registered": info.URL != "", "matches": hook != "" && info.URL == hook, "messages": len(info.Allowed) == 0 || slices.Contains(info.Allowed, "message"), "callbacks": len(info.Allowed) == 0 || slices.Contains(info.Allowed, "callback_query")}, nil
	}
	// Off is local and works even with no network or token.
	if cmd.Mode != "off" {
		method := "deleteWebhook"
		payload := map[string]any{"drop_pending_updates": false}
		if cmd.Mode == "webhook" {
			method = "setWebhook"
			payload["url"] = hook
			payload["secret_token"] = secret
			payload["allowed_updates"] = []string{"message", "callback_query"}
		}
		var ok bool
		if e := client.call(ctx, method, payload, &ok); e != nil {
			return nil, e
		}
		if !ok {
			return nil, problem(502, "接收方式未确认")
		}
	}
	e := s.db.Update(func(tx *sql.Tx) error {
		old, e := loadTelegramMode(tx)
		if e != nil {
			return e
		}
		v := telegramMode{Mode: cmd.Mode, Revision: identity.Random(), Credential: identity.Hash(client.token)}
		if old.Credential == v.Credential {
			v.Offset = old.Offset
		}
		if e = persist.Save(tx, telegramModeKey, v); e != nil {
			return e
		}
		return audit(tx, "admin", "telegram_mode", cmd.Mode)
	})
	return map[string]bool{"ok": e == nil}, e
}
func (s *Server) pollTelegram(ctx context.Context, tr http.RoundTripper, guard *rate.Limiter) {
	mode, e := loadTelegramMode(s.db)
	if e != nil || mode.Mode != "poll" || !s.appEnabled("bots") {
		return
	}
	client := telegramClient{s.botToken("telegram"), tr}
	p, e := loadBotPolicy(s.db)
	if e != nil || p.Telegram.Paused || client.token == "" || mode.Credential != identity.Hash(client.token) || !s.botLimits("telegram").Inbound {
		return
	}
	var updates []json.RawMessage
	e = client.call(ctx, "getUpdates", map[string]any{"timeout": 18, "limit": 10, "offset": mode.Offset, "allowed_updates": []string{"message", "callback_query"}}, &updates)
	if ctx.Err() != nil {
		return
	}
	mode.Last = time.Now().Unix()
	mode.Error = ""
	if e != nil {
		mode.Error = "轮询失败，请自检令牌、网络、Webhook 冲突或重复轮询实例"
	}
	if e == nil {
		for _, raw := range updates {
			if ctx.Err() != nil || !s.appEnabled("bots") {
				return
			}
			var head struct {
				ID int64 `json:"update_id"`
			}
			if json.Unmarshal(raw, &head) != nil || head.ID <= 0 || head.ID >= 1<<52 || head.ID < mode.Offset {
				continue
			}
			if e = guard.Wait(ctx); e != nil {
				return
			}
			live, err := loadTelegramMode(s.db)
			if err != nil || live.Revision != mode.Revision || s.botToken("telegram") != client.token {
				return
			}
			var u telegramUpdate
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if len(raw) <= 16<<10 && dec.Decode(&u) == nil {
				if id := u.prepare(tgPath); id > 0 {
					if e = s.pollTelegramReply(ctx, client, u, id); e != nil {
						mode.Error = "私聊处理或答复未确认，请核对回执"
					}
				}
			}
			mode.Offset = head.ID + 1
		}
	}
	_ = s.db.Update(func(tx *sql.Tx) error {
		current, e := loadTelegramMode(tx)
		if e != nil || current.Revision != mode.Revision {
			return e
		}
		return persist.Save(tx, telegramModeKey, mode)
	})
}
func (s *Server) pollTelegramReply(ctx context.Context, c telegramClient, u telegramUpdate, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	reply := botReply{}
	ctx = context.WithValue(ctx, privateReplyKey{}, &reply)
	text, e := s.tgReceive(ctx, u, id, s.botLimits("telegram").Writes)
	if e != nil || strings.TrimSpace(text) == "" {
		return e
	}
	reply.Text = text
	if u.Callback != nil {
		_ = c.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": u.Callback.ID}, nil)
	}
	data := telegramData(id, reply)
	delete(data, "method")
	return c.call(ctx, "sendMessage", data, nil)
}
