package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestChatMobilePersonalSignin(t *testing.T) {
	for _, channel := range []string{"telegram", "discord"} {
		t.Run(channel, func(t *testing.T) {
			h := accessFixture(t)
			h.stop()
			h.workers.Wait()
			signing := chatEnvironment(t, channel, true)
			uid := h.customer(t, "mobile@example.test")
			me := h.loginCustomer(t, "mobile@example.test")
			chatPolicyOn(t, h.Server, channel, botChannel{Personal: true, Login: true})
			bindChat(t, h.Server, channel, uid, botTestUser, true)
			api := testConsole(t, h.Server)
			options, _ := api.call(t, "GET /portal/options", "", 200)
			if !strings.Contains(string(options), `"bot_signin":true`) {
				t.Fatal("login discovery missing")
			}
			const path = "POST /bots/signin"
			page, resp := api.call(t, "GET /bots/signin", "", 200)
			if !strings.Contains(string(page), "bot-signin.js") || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
				t.Fatal("isolated login screen")
			}
			begin, _ := api.call(t, path, accessJSON(botSigninCommand{Action: "start", Channel: channel}), 200)
			var poll botSigninCommand
			settlementCheck(t, json.Unmarshal(begin, &poll))
			poll.Channel = channel
			poll.Action = "poll"
			attempt := poll
			attempt.Browser = identity.Random()
			api.call(t, path, accessJSON(attempt), 403)
			raw, _ := api.call(t, path, accessJSON(poll), 200)
			if !strings.Contains(string(raw), "\"ready\":false") {
				t.Fatal("unexpected ready")
			}
			chatSend(t, h.Server, channel, botTestAdmin, "/hx mobile "+poll.Code, "身份")
			cmd := chatOK(t, chatSend(t, h.Server, channel, botTestUser, "/hx mobile "+poll.Code, "配对码"))
			reply := chatSend(t, h.Server, channel, botTestUser, cmd, "回填码")
			chatSend(t, h.Server, channel, botTestUser, cmd, "已处理")
			raw, _ = api.call(t, path, accessJSON(poll), 200)
			if strings.Contains(string(raw), "token") || !strings.Contains(string(raw), "\"ready\":true") {
				t.Fatal("browser must supply independent PIN")
			}
			if channel == "discord" {
				input := strings.Replace(discordInput(801, botTestUser, "hx", "profile"), "\"code\"", "\"command\"", 1)
				api.call(t, discordHook, input+" ", 401, discordSignature(signing, input, 0))
				discordExpect(t, api, signing, input, "已授权")
				data, _ := me.call(t, "GET /portal/discord", "", 200)
				if !strings.Contains(string(data), "\"profile\":\"admin\"") {
					t.Fatal("signed display name missing")
				}
				me.call(t, "POST /portal/discord", accessJSON(discordPortalRequest{Action: "forget", Account: uid, Password: accessPassword}), 200)
				data, _ = me.call(t, "GET /portal/discord", "", 200)
				if strings.Contains(string(data), "\"profile\":\"admin\"") {
					t.Fatal("profile not removed")
				}
			}
			_, poll.Pin, _ = strings.Cut(reply.Text, "\n")
			data, _ := api.call(t, path, accessJSON(poll), 200)
			token := accessRead[map[string]string](t, data)["token"]
			if token == "" {
				t.Fatal("missing one-time token")
			}
			api.call(t, path, accessJSON(poll), 403)
			api.call(t, "POST /portal/login/once", accessJSON(map[string]string{"token": token}), 200)
			api.call(t, "POST /portal/login/once", accessJSON(map[string]string{"token": token}), 403)
		})
	}
}
func TestTelegramSignedWidgetAndMiniApp(t *testing.T) {
	h := accessFixture(t)
	h.stop()
	h.workers.Wait()
	chatEnvironment(t, "telegram", true)
	uid := h.customer(t, "widget@example.test")
	chatPolicyOn(t, h.Server, "telegram", botChannel{Personal: true, Login: true})
	bindChat(t, h.Server, "telegram", uid, botTestUser, false)
	signed := func(action string, stamp int64) botSigninCommand {
		date := strconv.FormatInt(stamp, 10)
		values := url.Values{"auth_date": {date}}
		var secret []byte
		var text string
		if action == "widget" {
			digest := sha256.Sum256([]byte(botToken("telegram")))
			secret = digest[:]
			values.Set("id", botTestUser)
			text = "auth_date=" + date + "\nid=" + botTestUser
		} else {
			secret = telegramHMAC([]byte("WebAppData"), botToken("telegram"))
			values.Set("user", "{\"id\":"+botTestUser+"}")
			text = "auth_date=" + date + "\nuser=" + values.Get("user")
		}
		values.Set("hash", hex.EncodeToString(telegramHMAC(secret, text)))
		return botSigninCommand{Action: action, Channel: "telegram", Data: values.Encode()}
	}
	invoke := func(c botSigninCommand, want int) []byte {
		r, _ := h.guest.call(t, "POST /bots/signin", accessJSON(c), want)
		return r
	}
	now := time.Now().Unix()
	invoke(signed("widget", now), 403)
	bindChat(t, h.Server, "telegram", uid, botTestUser, true)
	for _, method := range []string{"widget", "webapp"} {
		invoke(signed(method, now-121), 403)
		invoke(signed(method, now+30), 403)
		good := signed(method, now)
		invalid := good
		invalid.Data += "&auth_date=123"
		invoke(invalid, 403)
		invalid = good
		invalid.Data += "&query_id=changed"
		invoke(invalid, 403)
		data := invoke(good, 200)
		invoke(good, 403)
		h.guest.call(t, "POST /portal/login/once", string(data), 200)
	}
}
