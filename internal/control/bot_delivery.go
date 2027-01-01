package control

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const botDeliveryKey = "bots/delivery-v1"

var ticketBotAllowed func(s *Server, tx *sql.Tx, account, channel string) (bool, error)

type botLetter struct {
	TicketID                                string `json:",omitempty"`
	Ticket                                  bool   `json:",omitempty"`
	Key, Account, Channel, Generation, Text string
	Created, Next, Done                     int64
	Attempts                                int
}

var errBotDelivery = errors.New("机器人私聊投递未确认，请核对本机授权、绑定和网络")
var botCredentials = map[string]*regexp.Regexp{
	"telegram": regexp.MustCompile(`^[0-9]+:[a-zA-Z0-9_-]{12,120}$`),
	"discord":  regexp.MustCompile(`^[A-Za-z0-9._-]{20,240}$`),
}

func botToken(channel string) string {
	valid := botCredentials[channel]
	if valid == nil {
		return ""
	}
	path := os.Getenv("HOPAXIS_" + strings.ToUpper(channel) + "_BOT_TOKEN_FILE")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 256 {
		return ""
	}
	raw, err := os.ReadFile(path)
	val := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if err != nil || !valid.MatchString(val) {
		return ""
	}
	return val
}

// An existing one-way Discord binding does not become a DM destination.
// Opt-in and a new authenticated interaction are required. A rotated local
// bot secret cannot decrypt an old delivery address.
func (s *Server) botAddressKey(channel string) cipher.AEAD {
	token := s.botToken(channel)
	if token == "" {
		return nil
	}
	key := sha256.Sum256([]byte("HopAxis/" + channel + "/DM/v1\x00" + token))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil
	}
	return box
}
func (s *Server) protectBotRecipient(channel, account, id string) string {
	box := s.botAddressKey(channel)
	if box == nil || !discordID(id) {
		return ""
	}
	return base64.RawStdEncoding.EncodeToString(box.Seal(nil, nil, []byte(id), []byte(account)))
}
func (s *Server) readBotRecipient(channel, account, recipient, hash string) string {
	box := s.botAddressKey(channel)
	if box == nil {
		return ""
	}
	buf, err := base64.RawStdEncoding.DecodeString(recipient)
	if err != nil || len(buf) < box.Overhead() {
		return ""
	}
	raw, err := box.Open(nil, nil, buf, []byte(account))
	prefix := s.discordAppID()
	if channel == "telegram" {
		prefix = "telegram"
	}
	if err != nil || !discordID(string(raw)) || !identity.Matches(hash, identity.Hash(prefix+"/"+string(raw))) {
		return ""
	}
	return string(raw)
}
func (s *Server) botDestination(tx *sql.Tx, account, channel string) (recipient, generation string, err error) {
	if botCredentials[channel] == nil {
		return "", "", errBotDelivery
	}
	if account == "" {
		id := s.botOwner(channel)
		if !discordID(id) {
			return "", "", nil
		}
		scope := channel + "/" + id
		if _, web := s.webBot(channel); web {
			scope += "/" + identity.Hash(s.botToken(channel))
		}
		return id, identity.Hash(scope), nil
	}
	ok, err := tgEnabled(tx, account)
	if err != nil || !ok {
		return "", "", err
	}
	if channel == "telegram" {
		var link tgLink
		if err = tgLoad(tx, tgAccountKey+account, &link); err != nil || link.Generation == "" || link.Chat == "" {
			return "", "", err
		}
		var user string
		if err = tgLoad(tx, tgChatKey+link.Chat, &user); err != nil || user != account {
			return "", "", err
		}
		return s.readBotRecipient(channel, account, link.Recipient, link.Chat), link.Generation, nil
	}
	links, err := discordLinks(tx, time.Now().Unix())
	if err != nil {
		return "", "", err
	}
	l := links[account]
	return s.readBotRecipient(channel, account, l.Recipient, l.User), l.Generation, nil
}
func (s *Server) botQueue(tx *sql.Tx, key, account, channel, message string) error {
	if key == "" || len(key) > 512 || len(message) > 7500 || !utf8.ValidString(message) || utf8.RuneCountInString(message) > 1800 || message == "" || botCredentials[channel] == nil {
		return errBotDelivery
	}
	if s.botToken(channel) == "" {
		return nil
	}
	to, gen, err := s.botDestination(tx, account, channel)
	if err != nil || to == "" || gen == "" {
		return err
	}
	var items []botLetter
	if err = tgLoad(tx, botDeliveryKey, &items); err != nil {
		return err
	}
	digest := identity.Hash(channel + "\x00" + account + "\x00" + key)
	now := time.Now().Unix()
	keep := items[:0]
	for _, d := range items {
		if d.Key == digest {
			return nil
		}
		if d.Created > now-7*86400 {
			keep = append(keep, d)
		}
	}
	if len(keep) >= 2048 {
		return problem(429, "机器人通知队列已满")
	}
	var ticketID string
	if rest, ok := strings.CutPrefix(key, "ticket/"); ok {
		ticketID, _, _ = strings.Cut(rest, "/")
	}
	keep = append(keep, botLetter{TicketID: ticketID, Ticket: strings.HasPrefix(key, "ticket/"), Key: digest, Account: account, Channel: channel, Generation: gen, Text: message, Created: now, Next: now})
	return persist.Save(tx, botDeliveryKey, keep)
}

func (s *Server) deliverPrivateBot(ctx context.Context, channel, recipient, message string) error {
	return s.deliverBotVia(ctx, http.DefaultTransport, channel, recipient, message, identity.Random())
}
func (s *Server) deliverBotVia(ctx context.Context, tr http.RoundTripper, channel, to, text, nonce string) error {
	token := s.botToken(channel)
	if token == "" || !discordID(to) || text == "" || utf8.RuneCountInString(text) > 1800 {
		return errBotDelivery
	}
	client := http.Client{Timeout: 8 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	post := func(url string, data any) (result struct {
		OK bool   `json:"ok"`
		ID string `json:"id"`
	}, err error) {
		payload, _ := json.Marshal(data)
		req, e := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(payload))
		if e != nil {
			return result, errBotDelivery
		}
		req.Header.Set("Content-Type", "application/json")
		if channel == "discord" {
			req.Header.Set("Authorization", "Bot "+token)
		}
		res, e := client.Do(req)
		if e != nil {
			return result, errBotDelivery
		}
		defer res.Body.Close()
		b, e := io.ReadAll(io.LimitReader(res.Body, 65537))
		if e != nil || len(b) > 65536 || res.StatusCode < 200 || res.StatusCode >= 300 || json.Unmarshal(b, &result) != nil {
			return result, errBotDelivery
		}
		return result, nil
	}
	if channel == "telegram" {
		r, err := post("https://api.telegram.org/bot"+token+"/sendMessage", map[string]any{"chat_id": to, "text": text, "protect_content": true, "link_preview_options": map[string]bool{"is_disabled": true}})
		if err != nil || !r.OK {
			return errBotDelivery
		}
		return nil
	}
	const discordAPI = "https://discord.com/api/v10"
	dm, err := post(discordAPI+"/users/@me/channels", map[string]string{"recipient_id": to})
	if err != nil || !discordID(dm.ID) {
		return errBotDelivery
	}
	r, err := post(discordAPI+"/channels/"+dm.ID+"/messages", map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}, "flags": 4, "nonce": identity.Hash(nonce)[:24], "enforce_nonce": true})
	if err != nil || !discordID(r.ID) {
		return errBotDelivery
	}
	return nil
}
func init() {
	register(module{App: "bots", Run: func(ctx context.Context, s *Server) {
		last := time.Now().UTC()
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if s.botToken("telegram") == "" && s.botToken("discord") == "" {
					last = time.Now().UTC()
					continue
				}
				s.flushRecall(ctx, http.DefaultTransport, time.Now())
				if time.Since(last) >= 30*time.Second {
					now := time.Now()
					s.alertBotFailures(last.Add(-5 * time.Second))
					last = now
				}
				s.flushBotQueue(ctx, http.DefaultTransport)
			}
		}
	}})
}
func (s *Server) flushBotQueue(ctx context.Context, tr http.RoundTripper) {
	s.console.gate.RLock()
	defer s.console.gate.RUnlock()
	for range 5 {
		if ctx.Err() != nil || !s.appEnabled("bots") {
			return
		}
		var item botLetter
		var to string
		now := time.Now().Unix()
		err := s.db.Update(func(tx *sql.Tx) error {
			var q []botLetter
			if err := tgLoad(tx, botDeliveryKey, &q); err != nil {
				return err
			}
			for i := range q {
				l := &q[i]
				if l.Done != 0 || l.Next > now {
					continue
				}
				dest, gen, e := s.botDestination(tx, l.Account, l.Channel)
				if e != nil {
					return e
				}
				policy, e := loadBotPolicy(tx)
				if e != nil {
					return e
				}
				mode := policy.channel(l.Channel)
				if mode.Paused || !l.Ticket && l.Account == "" && (!mode.Operations || !mode.Alerts || s.botAdminID(l.Channel) == "" || l.Created < policy.Changed) {
					dest = ""
				}
				if l.Ticket {
					allowed := false
					if s.appEnabled("tickets") && ticketBotAllowed != nil {
						allowed, e = ticketBotAllowed(s, tx, l.Account, l.Channel)
						if e != nil {
							return e
						}
					}
					if allowed && l.TicketID != "" {
						var owner string
						err := tx.QueryRow("SELECT account FROM commerce_tickets WHERE id=?", l.TicketID).Scan(&owner)
						if err != nil && !errors.Is(err, sql.ErrNoRows) {
							return err
						}
						allowed = err == nil && (l.Account == "" || l.Account == owner)
					}
					if !allowed {
						dest = ""
					}
				}
				if dest == "" || gen == "" || l.Generation != gen || now-l.Created > 86400 || l.Attempts >= 8 {
					l.Text = ""
					l.Done = now
				} else {
					l.Attempts++
					l.Next = now + (15 << l.Attempts)
					to = dest
					item = *l
				}
				return persist.Save(tx, botDeliveryKey, q)
			}
			return nil
		})
		if err != nil || to == "" {
			return
		}
		sent := s.deliverBotVia(ctx, tr, item.Channel, to, item.Text, item.Key) == nil
		if s.db.Update(func(tx *sql.Tx) error {
			var q []botLetter
			if err := tgLoad(tx, botDeliveryKey, &q); err != nil {
				return err
			}
			for i := range q {
				if q[i].Key != item.Key || q[i].Attempts != item.Attempts {
					continue
				}
				state := "retry"
				if sent {
					q[i].Done = now
					q[i].Text = ""
					state = "ack"
				}
				if err := persist.Save(tx, botDeliveryKey, q); err != nil {
					return err
				}
				return audit(tx, "system", "bot_delivery_"+state, item.Channel+"/"+item.Key[:12])
			}
			return nil
		}) != nil {
			return
		}
	}
}

func protectBotRecipient(channel, account, id string) string {
	return (*Server)(nil).protectBotRecipient(channel, account, id)
}
