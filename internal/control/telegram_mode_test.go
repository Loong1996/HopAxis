package control

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/time/rate"
)

type telegramTransport func(*http.Request) (*http.Response, error)

func (f telegramTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestTelegramModePrivatePoll(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	chatEnvironment(t, "telegram", true)
	api := testConsole(t, s)
	admin := api.login(t)
	_, uid := bulletinUser(t, s, api, "poll@example.test")
	chatPolicyOn(t, s, "telegram", botChannel{Personal: true})
	bindChat(t, s, "telegram", uid, botTestUser, false)
	api.call(t, "POST /bots/telegram/mode", "{}", 401)
	admin.call(t, "POST /bots/telegram/mode", `{"mode":"poll","url":"https://invalid.test"}`, 400)
	sends := 0
	tr := telegramTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.telegram.org" || r.URL.Scheme != "https" || r.Method != "POST" {
			t.Fatal("invalid transport")
		}
		var args map[string]any
		settlementCheck(t, json.NewDecoder(r.Body).Decode(&args))
		method := strings.TrimPrefix(r.URL.Path, "/bot"+botToken("telegram")+"/")
		result := "true"
		switch method {
		case "getMe":
			result = `{"username":"local","id":1234567,"is_bot":true}`
		case "getWebhookInfo":
			result = `{"url":"https://secret.invalid/key","pending_update_count":3}`
		case "setWebhook":
			if args["url"] != "https://private.example.org"+tgPath || args["secret_token"] != tgTestKey {
				t.Fatal("wrong registration")
			}
		case "deleteWebhook":
			if args["drop_pending_updates"] != false {
				t.Fatal("pending lost")
			}
		case "getUpdates":
			result = "[" + telegramFixture(90, "/hx help") + "," + strings.Replace(telegramFixture(91, "/hx help"), "private\"", "group\"", 1) + "," + telegramFixture(92, "/hx help") + "]"
		case "sendMessage":
			sends++
			if args["protect_content"] != true || !strings.Contains(args["text"].(string), "rules") {
				t.Fatal("unprotected reply")
			}
		default:
			t.Fatal("unexpected method")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + "}"))}, nil
	})
	change := func(mode string, want bool) {
		old, e := loadTelegramMode(s.db)
		settlementCheck(t, e)
		raw := accessJSON(map[string]any{"mode": mode, "revision": old.Revision, "password": "testing-credential-2026", "confirm": true})
		r := httptest.NewRequest("POST", "https://panel.example.test/api/v2/bots/telegram/mode", strings.NewReader(raw))
		r.AddCookie(admin.cookie)
		r.Header.Set("Content-Type", "application/json")
		out, e := s.changeTelegramMode(r, tr)
		if want != (e == nil) {
			t.Fatalf("%s %v", mode, e)
		}
		if strings.Contains(accessJSON(out), "secret.invalid") {
			t.Fatal("remote URL leaked")
		}
	}
	change("webhook", false)
	change("check", true)
	change("poll", true)
	tgSend(t, api, 80, "/hx help", 204)
	for range 2 {
		s.pollTelegram(t.Context(), tr, rate.NewLimiter(8, 16))
	}
	v, e := loadTelegramMode(s.db)
	settlementCheck(t, e)
	if sends != 1 || v.Offset != 93 || v.Error != "" {
		t.Fatalf("sent=%d cursor=%d err=%s", sends, v.Offset, v.Error)
	}
	t.Setenv("HOPAXIS_PORTAL_URL", "https://private.example.org")
	change("webhook", true)
	tgSend(t, api, 99, "/hx help", 200)
	change("off", true)
	tgSend(t, api, 100, "/hx help", 204)
}
