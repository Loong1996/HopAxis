package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const botRecallKey = "bots/recall-v1"

type recallRecord struct {
	Channel, Handle, Message, Room, Bot string
	Due                                 int64
	Tries                               int
}
type botDeliveryResult struct {
	OK     bool   `json:"ok"`
	ID     string `json:"id"`
	Result struct {
		Message int64 `json:"message_id"`
	} `json:"result"`
}

func botPrivateHTTP(ctx context.Context, tr http.RoundTripper, channel, token, method, path string, data any) (botDeliveryResult, error) {
	var out botDeliveryResult
	base := "https://discord.com/api/v10/"
	if channel == "telegram" {
		base = "https://api.telegram.org/bot" + token + "/"
	}
	encoded, _ := json.Marshal(data)
	req, e := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(encoded))
	if e != nil {
		return out, errBotDelivery
	}
	if method == "DELETE" {
		req.Body = nil
		req.GetBody = nil
		req.ContentLength = 0
	}
	if channel == "discord" {
		req.Header.Set("Authorization", "Bot "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: tr, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return out, errBotDelivery
	}
	defer res.Body.Close()
	if method == "DELETE" && (res.StatusCode == 204 || res.StatusCode == 404) {
		return out, nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return out, errBotDelivery
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 65537))
	if e != nil || len(raw) > 65536 {
		return out, errBotDelivery
	}
	// Some Telegram methods return true rather than a Message object.
	if channel == "telegram" && path != "sendMessage" {
		var ack struct {
			OK bool `json:"ok"`
		}
		if json.Unmarshal(raw, &ack) != nil || !ack.OK {
			return out, errBotDelivery
		}
		out.OK = true
		return out, nil
	}
	if json.Unmarshal(raw, &out) != nil {
		return out, errBotDelivery
	}
	return out, nil
}

// A Discord interaction token expires before the longest configured delay.
// Use a bot-authored DM instead and keep only the sealed delivery reference.
func (s *Server) sendRecallable(ctx context.Context, tr http.RoundTripper, channel, to string, out botReply) botReply {
	token := s.botToken(channel)
	failed := message("私信发送结果待核实。请从原渠道继续核对，未收到回执时不要重复执行。")
	if token == "" || !discordID(to) || out.erase < 30 || out.erase > 1200 {
		return failed
	}
	room := to
	handle := identity.Random()
	var mid string
	switch channel {
	case "telegram":
		n, _ := strconv.ParseInt(to, 10, 64)
		d := telegramData(n, out)
		delete(d, "method")
		ack, e := botPrivateHTTP(ctx, tr, channel, token, "POST", "sendMessage", d)
		if e != nil || !ack.OK || ack.Result.Message <= 0 {
			return failed
		}
		mid = strconv.FormatInt(ack.Result.Message, 10)
	case "discord":
		dm, e := botPrivateHTTP(ctx, tr, channel, token, "POST", "users/@me/channels", map[string]string{"recipient_id": to})
		if e != nil || !discordID(dm.ID) {
			return failed
		}
		room = dm.ID
		d := discordData(out, false)
		d["nonce"] = handle[:24]
		d["enforce_nonce"] = true
		res, e := botPrivateHTTP(ctx, tr, channel, token, "POST", "channels/"+room+"/messages", d)
		if e != nil || !discordID(res.ID) {
			return failed
		}
		mid = res.ID
	default:
		return failed
	}
	sealed, e := identity.SealMaterial(s.auth.Root.Key, botRecallKey+"/"+handle, room)
	if e == nil {
		e = s.db.Update(func(tx *sql.Tx) error {
			var q []recallRecord
			if e := tgLoad(tx, botRecallKey, &q); e != nil {
				return e
			}
			if len(q) >= 1024 {
				return problem(429, "待撤回队列已满")
			}
			q = append(q, recallRecord{Channel: channel, Handle: handle, Room: sealed, Message: mid, Bot: identity.Hash(token), Due: time.Now().Unix() + int64(out.erase)})
			return persist.Save(tx, botRecallKey, q)
		})
	}
	if e != nil {
		// Failure to persist the timer is visible. Try an immediate deletion.
		_ = botDelete(ctx, tr, channel, token, room, mid)
		return message("无法安排撤回，已尝试立即删除。请手动核对。")
	}
	return message("已发送私信，将在约 " + strconv.Itoa(out.erase) + " 秒后尝试撤回助手答复。你的原消息、客户端通知及截图不会被清除。")
}
func botDelete(ctx context.Context, tr http.RoundTripper, channel, token, room, mid string) error {
	if token == "" || !discordID(room) || !discordID(mid) {
		return errBotDelivery
	}
	if channel == "telegram" {
		n, _ := strconv.ParseInt(mid, 10, 64)
		_, e := botPrivateHTTP(ctx, tr, channel, token, "POST", "deleteMessage", map[string]any{"chat_id": room, "message_id": n})
		return e
	}
	if channel == "discord" {
		_, e := botPrivateHTTP(ctx, tr, channel, token, "DELETE", "channels/"+room+"/messages/"+mid, nil)
		return e
	}
	return errBotDelivery
}
func (s *Server) flushRecall(ctx context.Context, tr http.RoundTripper, now time.Time) {
	var queue []recallRecord
	if tgLoad(s.db, botRecallKey, &queue) != nil {
		return
	}
	processed := 0
	for _, x := range queue {
		if ctx.Err() != nil || processed >= 16 {
			return
		}
		if x.Due > now.Unix() {
			continue
		}
		processed++
		token := s.botToken(x.Channel)
		room, e := identity.OpenMaterial(s.auth.Root.Key, botRecallKey+"/"+x.Handle, x.Room)
		success := e == nil && token != "" && identity.Matches(x.Bot, identity.Hash(token)) && botDelete(ctx, tr, x.Channel, token, room, x.Message) == nil
		_ = s.db.Update(func(tx *sql.Tx) error {
			var q []recallRecord
			if e := tgLoad(tx, botRecallKey, &q); e != nil {
				return e
			}
			for i, v := range q {
				if v.Handle != x.Handle || v.Tries != x.Tries {
					continue
				}
				op := "bot_recall_retry"
				if success || v.Tries >= 3 {
					op = "bot_recall_failed"
					if success {
						op = "bot_recall_confirmed"
					}
					q = append(q[:i], q[i+1:]...)
				} else {
					q[i].Tries++
					q[i].Due = now.Unix() + int64(10<<v.Tries)
				}
				if e := persist.Save(tx, botRecallKey, q); e != nil {
					return e
				}
				return audit(tx, "system", op, x.Channel+"/"+x.Handle[:8])
			}
			return nil
		})
	}
}
func (s *Server) alertBotFailures(since time.Time) {
	p, e := loadBotPolicy(s.db)
	if e != nil || !s.appEnabled("bots") || (!p.Telegram.Alerts && !p.Discord.Alerts) {
		return
	}
	_ = s.db.Update(func(tx *sql.Tx) error {
		jobs, e := list[spec.Job](tx, "SELECT body FROM jobs ORDER BY revision DESC LIMIT 50")
		if e != nil {
			return e
		}
		for _, job := range jobs {
			if job.Status != "failed" || job.UpdatedAt.Before(since) || job.UpdatedAt.Unix() < p.Changed {
				continue
			}
			for _, channel := range []string{"discord", "telegram"} {
				v := p.channel(channel)
				if v.Paused || !v.Alerts || !v.Operations || s.botAdminID(channel) == "" {
					continue
				}
				if e = s.botQueue(tx, "job-failed/"+job.ID, "", channel, "变更作业失败。版本 "+strconv.FormatInt(job.Revision, 10)+"，请到控制台核对回退与节点状态。"); e != nil {
					return e
				}
			}
		}
		return nil
	})
}
