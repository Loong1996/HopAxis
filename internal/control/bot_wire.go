package control

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type privateReplyKey struct{}

func parseChat(raw string, button bool) (chatInput, bool) {
	if !button {
		var ok bool
		raw, ok = strings.CutPrefix(raw, "/")
		if !ok {
			return chatInput{}, false
		}
	}
	ns, line, _ := strings.Cut(raw, " ")
	if ns != "hx" && ns != "ops" && ns != "ai" {
		return chatInput{}, false
	}
	if button {
		if len(raw) > 64 {
			return chatInput{}, false
		}
		// Never execute a money/upgrade command from an arbitrary button ID.
		// Write buttons either preview the affected object or carry a scoped nonce.
		inner := line
		guided := ns == "ai"
		if ns == "ops" && strings.HasPrefix(inner, "ai ") {
			inner = inner[3:]
			guided = true
		}
		op, _, _ := strings.Cut(inner, " ")
		if guided {
			switch op {
			case "next", "back", "confirm", "cancel", "choice", "more", "resume":
			default:
				return chatInput{}, false
			}
		} else {
			switch op {
			case "ok", "cancel", "result", "help", "rules", "grants", "usage", "login", "start", "stop", "receipts", "users", "user":
			default:
				return chatInput{}, false
			}
		}

	}
	return chatInput{ns, strings.TrimSpace(line)}, true
}
func telegramButtons(row []botButton) any {
	lines := [][]map[string]string{}
	for _, b := range row {
		if len(b.Data) > 64 || b.Label == "" {
			continue
		}
		if len(lines) == 0 || len(lines[len(lines)-1]) == 2 {
			lines = append(lines, []map[string]string{})
		}
		n := len(lines) - 1
		lines[n] = append(lines[n], map[string]string{"text": b.Label, "callback_data": b.Data})
	}
	return map[string]any{"inline_keyboard": lines}
}
func discordData(reply botReply, ephemeral bool) map[string]any {
	data := map[string]any{"content": reply.Text, "allowed_mentions": map[string]any{"parse": []string{}}}
	if ephemeral {
		data["flags"] = 64
	} else {
		data["flags"] = 4
	}
	var blocks []map[string]any
	for i := 0; i < len(reply.Buttons) && i < 15; i += 3 {
		var controls []map[string]any
		for _, b := range reply.Buttons[i:min(i+3, len(reply.Buttons))] {
			if len(b.Data) > 64 || b.Label == "" {
				continue
			}
			controls = append(controls, map[string]any{"type": 2, "style": 2, "label": b.Label, "custom_id": b.Data})
		}
		if len(controls) > 0 {
			blocks = append(blocks, map[string]any{"type": 1, "components": controls})
		}
	}
	if len(blocks) > 0 {
		data["components"] = blocks
	}
	return data
}
func telegramData(id int64, reply botReply) map[string]any {
	out := map[string]any{"method": "sendMessage", "chat_id": id, "text": "HopAxis\n" + reply.Text, "protect_content": true, "link_preview_options": map[string]bool{"is_disabled": true}}
	if len(reply.Buttons) > 0 {
		out["reply_markup"] = telegramButtons(reply.Buttons)
	}
	return out
}

func (s *Server) telegramPrivate(ctx context.Context, u telegramUpdate, who int64, in chatInput) (string, error) {
	sid := strconv.FormatInt(who, 10)
	key := s.botSubject("telegram", sid)
	var ok bool
	err := s.db.Update(func(tx *sql.Tx) error {
		if u.Callback != nil {
			u.Message.ID = -u.ID
		}
		var e error
		ok, e = tgClaim(tx, u, key, time.Now().Unix())
		return e
	})
	if err != nil || !ok {
		return "", err
	}
	answer := s.privateCommand(ctx, "telegram", sid, in)
	if answer.erase > 0 {
		answer = s.sendRecallable(ctx, http.DefaultTransport, "telegram", sid, answer)
	}
	if target, _ := ctx.Value(privateReplyKey{}).(*botReply); target != nil {
		*target = answer
	}
	return answer.Text, nil
}
func (b discordBot) handlePrivate(ctx context.Context, in discordInteraction, cmd chatInput) botReply {
	var msg string
	err := b.server.db.Update(func(tx *sql.Tx) error {
		var e error
		msg, e = discordClaim(tx, in.ID, b.server.botSubject("discord", in.User.ID), time.Now().Unix())
		if e == nil && msg == "" && cmd.Namespace == "hx" && cmd.Line == "profile" && in.Type == 2 {
			returnMsg, err := b.refreshProfile(tx, in)
			msg = returnMsg
			return err
		}
		return e
	})
	if err != nil {
		return message("服务繁忙，请稍后重试。")
	}
	if msg != "" {
		return message(msg)
	}
	out := b.server.privateCommand(ctx, "discord", in.User.ID, cmd)
	if out.erase > 0 {
		out = b.server.sendRecallable(ctx, http.DefaultTransport, "discord", in.User.ID, out)
	}
	return out
}

func (s *Server) chatLoginConsent(w http.ResponseWriter, r *http.Request) (any, error) {
	var cmd struct {
		Account  string `json:"account"`
		Channel  string `json:"channel"`
		Password string `json:"password"`
		Code     string `json:"code"`
		Review   string `json:"review"`
		Enable   bool   `json:"enable"`
	}
	if err := portalJSON(w, r, &cmd); err != nil {
		return nil, err
	}
	if cmd.Channel != "telegram" && cmd.Channel != "discord" || supportMode(r) != nil {
		return nil, problem(403, "需要本人登录")
	}
	user, hash, err := s.reauthenticate(r, cmd.Password)
	if err != nil {
		return nil, err
	}
	if user != cmd.Account {
		return nil, problem(401, "登录状态已变更")
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		if e := checkAccount(tx, r, user, hash); e != nil {
			return e
		}
		if e := requireFactor(tx, user, cmd.Code); e != nil {
			return e
		}
		p, e := loadBotPolicy(tx)
		if e != nil {
			return e
		}
		mode := p.channel(cmd.Channel)
		if cmd.Enable && (!mode.Login || mode.Paused || !mode.Personal || !s.botLimits(cmd.Channel).Login) {
			return problem(403, "该私聊登录通道未启用")
		}
		who, gen, e := s.botDestination(tx, user, cmd.Channel)
		if e != nil {
			return e
		}
		if (cmd.Enable && who == "") || gen == "" || !identity.Matches(identity.Hash(gen), cmd.Review) {
			return problem(409, "绑定已变化或无法使用，请重新绑定后核对")
		}
		if cmd.Channel == "telegram" {
			var link tgLink
			if e = tgLoad(tx, tgAccountKey+user, &link); e != nil {
				return e
			}
			link.Login = cmd.Enable
			link.Generation = identity.Random()
			link.Pending = nil
			if e = persist.Save(tx, tgAccountKey+user, link); e != nil {
				return e
			}
		} else {
			links, e := discordLinks(tx, time.Now().Unix())
			if e != nil {
				return e
			}
			l := links[user]
			l.Login = cmd.Enable
			l.Generation = identity.Random()
			links[user] = l
			if e = persist.Save(tx, discordLinksKey, links); e != nil {
				return e
			}
		}
		return audit(tx, "portal:"+user, "bot_login_consent", cmd.Channel+"/"+strconv.FormatBool(cmd.Enable))
	})
	return nil, err
}
func init() {
	register(module{Settings: "telegram,discord", App: "bots", Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("POST /api/v2/portal/bots/login", func(w http.ResponseWriter, r *http.Request) { v, e := s.chatLoginConsent(w, r); write(w, v, e) })
	}})
}
