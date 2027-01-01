package control

import (
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type ticketPush struct {
	Revision int64 `json:"revision"`
	Enabled  bool  `json:"enabled"`
	Telegram bool  `json:"telegram"`
	Discord  bool  `json:"discord"`
}
type ticketConsent struct {
	Settings   ticketPush
	Generation map[string]string
}

var ticketChannels = []string{"telegram", "discord"}

func (s ticketPush) allows(channel string) bool {
	return s.Enabled && (channel == "telegram" && s.Telegram || channel == "discord" && s.Discord)
}
func ticketConsentKey(account string) string {
	if account == "" {
		return "ticket-notification/global/v1"
	}
	return "ticket-notification/consent/" + account
}
func loadConsent(tx *sql.Tx, account string) (ticketConsent, error) {
	consent := ticketConsent{Settings: ticketPush{Revision: 1}}
	err := ticketLoad(tx, ticketConsentKey(account), &consent)
	return consent, err
}
func (s *Server) ticketChannelAvailable(tx *sql.Tx, account, channel string) (string, error) {
	if s.botToken(channel) == "" {
		return "", nil
	}
	dest, generation, e := s.botDestination(tx, account, channel)
	if e != nil || dest == "" || generation == "" {
		return "", e
	}
	return generation, nil
}
func (s *Server) canPushTicket(tx *sql.Tx, account, channel string) (bool, error) {
	global, e := loadConsent(tx, "")
	if e != nil || !global.Settings.allows(channel) {
		return false, e
	}
	cfg, e := commerceConfig(tx)
	if e != nil || !cfg.Tickets {
		return false, e
	}
	apps := appDefaults("full")
	if e = persist.Load(tx, appKey, &apps); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return false, e
	}
	if apps.Status["bots"] != "enabled" || apps.Status["tickets"] != "enabled" {
		return false, nil
	}
	current := global
	if account != "" {
		current, e = loadConsent(tx, account)
		if e != nil || !current.Settings.allows(channel) {
			return false, e
		}
	}
	generation, e := s.ticketChannelAvailable(tx, account, channel)
	return generation != "" && generation == current.Generation[channel], e
}
func clearPendingTickets(tx *sql.Tx, account string, after ticketPush) error {
	return cancelTicketNotices(tx, func(item *botLetter) bool {
		return (account == "" || item.Account == account) && !after.allows(item.Channel)
	})
}

// Read and rewrite the bounded outbox once per approved batch. The delivery
// worker independently rechecks the reference before starting a delivery.
func clearArchivedTickets(tx *sql.Tx, c ticketCommand) error {
	deleted := map[string]bool{}
	if c.Action == "delete" {
		deleted[c.ID] = true
	} else {
		for _, t := range c.Tickets {
			deleted[t.ID] = true
		}
	}
	return cancelTicketNotices(tx, func(item *botLetter) bool {
		return item.TicketID != "" && deleted[item.TicketID]
	})
}

func cancelTicketNotices(tx *sql.Tx, match func(*botLetter) bool) error {
	var q []botLetter
	if e := ticketLoad(tx, botDeliveryKey, &q); e != nil {
		return e
	}
	changed := false
	for i := range q {
		item := &q[i]
		if item.Ticket && item.Done == 0 && match(item) {
			item.Done = time.Now().Unix()
			item.Text = ""
			changed = true
		}
	}
	if changed {
		return persist.Save(tx, botDeliveryKey, q)
	}
	return nil
}

func (s *Server) ticketPreferences(tx *sql.Tx, actor string, c ticketCommand) (any, error) {
	user := actor
	if user == "admin" {
		user = ""
		if c.Account != "" {
			return nil, problem(400, "客户推送偏好仅能由本人管理")
		}
	}
	global, e := loadConsent(tx, "")
	if e != nil {
		return nil, e
	}
	current, e := loadConsent(tx, user)
	if e != nil {
		return nil, e
	}
	ready := map[string]bool{}
	active := map[string]bool{}
	gen := map[string]string{}
	for _, channel := range ticketChannels {
		if s.appEnabled("bots") && (user == "" || global.Settings.allows(channel)) {
			if gen[channel], e = s.ticketChannelAvailable(tx, user, channel); e != nil {
				return nil, e
			}
		}
		ready[channel] = gen[channel] != ""
	}
	if c.Preferences != nil {
		input := *c.Preferences
		if current.Settings.Revision != input.Revision {
			return nil, problem(409, "推送偏好已更新，请重新打开")
		}
		if input.Enabled && !input.Discord && !input.Telegram {
			return nil, problem(422, "请至少选择一个已授权的通知通道")
		}
		if !input.Enabled {
			input.Telegram, input.Discord = false, false
		}
		for _, channel := range ticketChannels {
			if input.allows(channel) && !ready[channel] {
				return nil, problem(409, "机器人未启用、未配置私聊地址或尚未完成绑定")
			}
			if !input.allows(channel) {
				delete(gen, channel)
			}
		}
		input.Revision++
		if e = clearPendingTickets(tx, user, input); e != nil {
			return nil, e
		}
		current = ticketConsent{Settings: input, Generation: gen}
		if e = persist.Save(tx, ticketConsentKey(user), current); e != nil {
			return nil, e
		}
		if e = audit(tx, actor, "ticket_notification", strconv.FormatBool(input.Enabled)); e != nil {
			return nil, e
		}
	}
	for _, channel := range ticketChannels {
		active[channel] = current.Settings.allows(channel) && ready[channel] && current.Generation[channel] == gen[channel]
	}
	return map[string]any{"account": user, "settings": current.Settings, "ready": ready, "active": active, "bots": s.appEnabled("bots"), "global": user == "" || global.Settings.Enabled}, nil
}

// Use short, fixed text only. Neither user-provided titles nor staff notes,
// tests, attachments, addresses or binding credentials are queued for bots.
func (s *Server) ticketPublicEvent(tx *sql.Tx, actor, owner, id, action, serial string) error {
	target := ""
	event := ""
	if actor == "admin" {
		target = owner
		event = map[string]string{"reply": "管理员已公开回复", "start": "工单处理中", "resolve": "工单已解决", "close": "工单已关闭", "reopen": "工单已重新打开", "update": "工单公开状态已更新"}[action]
	} else if actor == owner {
		event = map[string]string{"create": "客户新建了工单", "reply": "客户已回复", "reopen": "客户已重新打开工单", "close": "客户已关闭工单"}[action]
	}
	if event == "" {
		return nil
	}
	key := "ticket/" + id + "/" + action + "/" + serial
	message := "HopAxis · " + event + " · " + id[:min(10, len(id))] + "。请登录后查看。"
	for _, channel := range ticketChannels {
		ok, e := s.canPushTicket(tx, target, channel)
		if e != nil {
			return e
		}
		if !ok {
			continue
		}
		if e = s.botQueue(tx, key, target, channel, message); e != nil {
			var rejected *fail
			if !errors.As(e, &rejected) || rejected.code != 429 {
				return e
			}
			if e = audit(tx, "system", "ticket_push_skipped", channel+"/"+id); e != nil {
				return e
			}
		}
	}
	return nil
}
func init() { ticketBotAllowed = (*Server).canPushTicket }
