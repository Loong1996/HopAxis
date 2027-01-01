package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/time/rate"
)

const (
	telegramEndpoint  = "/api/v2/telegram/webhook"
	telegramHeader    = "X-Telegram-Bot-Api-Secret-Token"
	telegramCursorKey = "telegram/command-receipts"
)

func init() {
	register(module{Settings: "telegram", App: "notifications", Routes: (*Server).telegramRoutes})
}

// Never reuse the outbound bot token, panel password or a user's login secret.
// Invalid or incomplete configuration leaves the route unregistered.
func (s *Server) telegramRoutes(mux *http.ServeMux) {
	raw := s.botOwner("telegram")
	admin, err := strconv.ParseInt(raw, 10, 53)
	if err != nil || admin <= 0 || strconv.FormatInt(admin, 10) != raw {
		return
	}
	secret := s.telegramSecret("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE")
	if secret == "" {
		return
	}
	drafts := botGrant("telegram", "ADMIN_ALLOW_DRAFTS") && !identity.Matches(secret, s.telegramSecret(tgSecretFile))
	s.telegramWebhook(mux, telegramEndpoint, secret, func(ctx context.Context, u telegramUpdate, sender int64) (string, error) {
		if sender != admin {
			return "", nil
		}
		if question, draft := strings.CutPrefix(u.Message.Text, "/draft "); draft {
			p, e := loadBotPolicy(s.db)
			if e != nil || !drafts || !s.draftsAllowed(p.Telegram, "telegram") || !s.appEnabled("assistant") {
				return "", nil
			}
			admitted, err := s.telegramClaimUpdate(ctx, u.ID, u.Message.ID, time.Now().UTC())
			if err != nil || !admitted {
				return "", err
			}
			return s.assistantBotDraft(ctx, "telegram", question), nil
		}
		if !u.valid(admin, time.Now()) {
			return "", nil
		}
		admitted, err := s.telegramClaim(ctx, u.ID, time.Now().UTC())
		if err != nil || !admitted {
			return "", err
		}
		text, err := s.telegramSummary(ctx, u.Message.Text)
		if err != nil {
			text = "数据暂不可用，请稍后重新查询。"
		}
		return text, nil
	})
}

func telegramSecret(variable string) string {
	file, err := os.Open(os.Getenv(variable))
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 258 {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(file, 259))
	secret := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if err != nil || !regexp.MustCompile(`^[a-zA-Z0-9_-]{32,256}$`).MatchString(secret) {
		return ""
	}
	return secret
}

func (s *Server) telegramWebhook(mux *http.ServeMux, path, secret string, handle func(context.Context, telegramUpdate, int64) (string, error)) {
	guard := rate.NewLimiter(8, 16)
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Values(telegramHeader)
		if len(auth) != 1 || !identity.Matches(auth[0], secret) || r.URL.RawQuery != "" {
			write(w, nil, problem(403, "请求未获授权"))
			return
		}
		// The ingress bucket also limits authenticated but irrelevant updates.
		if !guard.Allow() {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
			write(w, nil, problem(415, "请提交 JSON"))
			return
		}
		deadline := time.Now().Add(4 * time.Second)
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		_ = http.NewResponseController(w).SetReadDeadline(deadline)
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		var u telegramUpdate
		if decode(r, &u) != nil {
			// Acknowledge unsupported messages without triggering redelivery.
			w.WriteHeader(http.StatusNoContent)
			return
		}
		sender := u.prepare(path)
		if sender == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		reply := botReply{}
		ctx = context.WithValue(ctx, privateReplyKey{}, &reply)
		text, err := handle(ctx, u, sender)
		if err != nil {
			write(w, nil, problem(503, "暂时无法处理查询"))
			return
		}
		if text == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// No callback supplies a URL. Rich button responses are restricted
		// to independently authenticated, private commands.
		reply.Text = text
		if cb := u.Callback; cb != nil {
			if token := s.botToken("telegram"); token != "" {
				ackCtx, done := context.WithTimeout(ctx, 800*time.Millisecond)
				_, _ = botPrivateHTTP(ackCtx, http.DefaultTransport, "telegram", token, "POST", "answerCallbackQuery", map[string]string{"callback_query_id": cb.ID})
				done()
			} else if len([]rune(text)) < 170 && len(reply.Buttons) == 0 {
				write(w, map[string]any{"method": "answerCallbackQuery", "callback_query_id": cb.ID, "text": text, "show_alert": true}, nil)
				return
			}
		}
		write(w, telegramData(sender, reply), nil)
	})
}

// A strict allowlist at Update and Message rejects edits, forwards (including
// older API versions), via_bot, business messages, replies and sender_chat.
// Harmless User and Chat profile fields vary by client, so decode them separately.
type telegramUpdate struct {
	Callback *struct {
		ID       string          `json:"id"`
		From     json.RawMessage `json:"from"`
		Instance string          `json:"chat_instance"`
		Message  json.RawMessage `json:"message"`
		Data     string          `json:"data"`
	} `json:"callback_query,omitempty"`
	ID      int64 `json:"update_id"`
	Message struct {
		ID        int64           `json:"message_id"`
		Chat      json.RawMessage `json:"chat"`
		From      json.RawMessage `json:"from"`
		Text      string          `json:"text"`
		Date      int64           `json:"date"`
		Entities  json.RawMessage `json:"entities"`
		Protected bool            `json:"has_protected_content"`
	} `json:"message"`
}

func (u telegramUpdate) valid(admin int64, now time.Time) bool {
	switch u.Message.Text {
	case "/status", "/traffic", "/alerts":
		return admin > 0 && u.sender(now) == admin
	default:
		return false
	}
}

func (u telegramUpdate) sender(now time.Time) int64 {
	m := u.Message
	if u.ID <= 0 || m.ID <= 0 || m.Date < now.Unix()-120 || m.Date > now.Unix()+10 {
		return 0
	}
	var from struct {
		ID  int64 `json:"id"`
		Bot *bool `json:"is_bot"`
	}
	var chat struct {
		ID     int64  `json:"id"`
		Type   string `json:"type"`
		Direct bool   `json:"is_direct_messages"`
	}
	if json.Unmarshal(m.From, &from) == nil && from.ID > 0 && from.ID < 1<<52 && from.Bot != nil && !*from.Bot &&
		json.Unmarshal(m.Chat, &chat) == nil && chat.Type == "private" && !chat.Direct && chat.ID == from.ID {
		return from.ID
	}
	return 0
}

type telegramReceipt struct {
	ID, At  int64
	Message int64 `json:",omitempty"`
}

func (s *Server) telegramClaim(ctx context.Context, id int64, now time.Time) (bool, error) {
	return s.telegramClaimUpdate(ctx, id, 0, now)
}

// Count distinct accepted update IDs in a rolling minute, retaining receipts
// for longer than the validity window. A monotonic high-water mark would drop
// out-of-order deliveries and newly randomized update IDs after an idle week.
func (s *Server) telegramClaimUpdate(ctx context.Context, id, message int64, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var list []telegramReceipt
	if err = persist.Load(tx, telegramCursorKey, &list); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	keep := list[:0]
	recent := 0
	for _, r := range list {
		if r.At < now.Unix()-180 {
			continue
		}
		if r.ID == id || message != 0 && r.Message == message {
			return false, nil
		}
		if r.At > now.Unix()-60 {
			recent++
		}
		keep = append(keep, r)
	}
	if recent >= 6 {
		return false, nil
	}
	if err = persist.Save(tx, telegramCursorKey, append(keep, telegramReceipt{ID: id, At: now.Unix(), Message: message})); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Server) telegramSummary(ctx context.Context, command string) (string, error) {
	// assistantQuery is the in-process, numeric-only SQL projection. No prompt,
	// conversation, model or upstream API participates in these commands.
	switch command {
	case "/status", "/traffic":
		q := assistant.Query{Topic: assistant.Nodes}
		if command == "/traffic" {
			q = assistant.Query{Topic: assistant.Traffic, Period: "today"}
		}
		report, err := s.assistantQuery(ctx, q)
		if err != nil {
			return "", err
		}
		return report.Summary(), nil
	case "/alerts":
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return "", err
		}
		defer tx.Rollback()
		var h boardMonitor
		if err = loadBoard(tx, boardStateKey, &h); err != nil {
			return "", err
		}
		if age := time.Since(h.At); age < 0 || age > 2*time.Minute {
			return "暂无近期告警采样，请稍后再查。", nil
		}
		var offline, resources, probes int
		for key := range h.Open {
			category, _, _ := strings.Cut(key, "/")
			switch category {
			case "offline":
				offline++
			case "CPU", "内存", "磁盘":
				resources++
			case "probe":
				probes++
			}
		}
		return fmt.Sprintf("尚有 %d 条告警，离线 %d 条，资源 %d 条，探测 %d 条，其他 %d 条。采样时间 %s UTC。", len(h.Open), offline, resources, probes, len(h.Open)-offline-resources-probes, h.At.UTC().Format("15:04:05")), nil
	default:
		return "", errors.New("未知查询")
	}
}

// Polling and webhook input must pass the same callback, private sender and freshness checks.
func (u *telegramUpdate) prepare(path string) int64 {
	if cb := u.Callback; cb != nil {
		var m struct {
			ID   int64           `json:"message_id"`
			Chat json.RawMessage `json:"chat"`
			Date int64           `json:"date"`
			From struct {
				Bot bool `json:"is_bot"`
			} `json:"from"`
		}
		if path != tgPath || u.Message.ID != 0 || u.Message.Text != "" || cb.ID == "" || len(cb.ID) > 128 || cb.Instance == "" || json.Unmarshal(cb.Message, &m) != nil || !m.From.Bot || m.ID <= 0 || m.Date <= 0 || m.Date > time.Now().Unix()+10 || m.Date < time.Now().Unix()-3600 {
			return 0
		}
		if _, ok := parseChat(cb.Data, true); !ok {
			return 0
		}
		u.Message.ID = m.ID
		u.Message.From = cb.From
		u.Message.Chat = m.Chat
		u.Message.Date = time.Now().Unix()
		u.Message.Text = cb.Data
	}
	return u.sender(time.Now())
}
