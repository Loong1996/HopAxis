package control

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const botSettingsToken = "7755432:local_only_synthetic_bot_credential"
const discordSettingsToken = "synthetic_discord_settings_bot_token"

func clearBotSettings(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HOPAXIS_TELEGRAM_BOT_TOKEN_FILE", "HOPAXIS_TELEGRAM_ADMIN_ID", tgSecretFile, adminTelegramHook,
		"HOPAXIS_DISCORD_BOT_TOKEN_FILE", "HOPAXIS_DISCORD_ADMIN_ID", "HOPAXIS_DISCORD_PUBLIC_KEY", "HOPAXIS_DISCORD_APPLICATION_ID", "HOPAXIS_PORTAL_URL"} {
		t.Setenv(k, "")
	}
}

func botSectionBody(version int64, row settingRow, keep ...string) string {
	cmd := map[string]any{"revision": version, "password": adminTestPass, "confirm": true}
	if row == nil {
		cmd["reset"] = true
	} else {
		prev := 0
		if len(keep) > 0 {
			prev = 1
		}
		cmd["rows"] = []any{map[string]any{"previous": prev, "values": row, "keep": keep}}
	}
	return accessJSON(cmd)
}
func botNonDisclosure(t *testing.T, raw []byte) {
	t.Helper()
	for _, v := range []string{botSettingsToken, discordSettingsToken, tgTestKey, testTelegramSecret, adminTestPass} {
		if strings.Contains(string(raw), v) {
			t.Fatal("secret in response")
		}
	}
}
func saveBotSection(t *testing.T, admin webClient, name string, version int64, row settingRow, keep ...string) int64 {
	t.Helper()
	raw, _ := admin.call(t, "POST /console-settings/"+name, botSectionBody(version, row, keep...), 200)
	botNonDisclosure(t, raw)
	var data struct{ Revision int64 }
	if json.Unmarshal(raw, &data) != nil || data.Revision <= version {
		t.Fatal("revision")
	}
	return data.Revision
}

func TestBotSettingsTelegramRuntime(t *testing.T) {
	clearBotSettings(t)
	f := newSettlementSite(t)
	api := testConsole(t, f.Server)
	admin := api.login(t)
	old := telegramFixture(681, "/status")
	api.call(t, testTelegramPath, old, 404, telegramAuthorize)
	values := settingRow{"admin_id": botTestUser, "token": botSettingsToken, "webhook_secret": tgTestKey, "admin_webhook_secret": testTelegramSecret}
	api.call(t, "POST /console-settings/telegram", botSectionBody(0, values), 401)
	admin.call(t, "POST /console-settings/telegram", strings.Replace(botSectionBody(0, values), adminTestPass, "invalid", 1), 403)
	raw := botSectionBody(0, values)
	admin.call(t, "POST /console-settings/telegram", strings.Replace(raw, tgTestKey, testTelegramSecret, 1), 422)
	version := saveBotSection(t, admin, "telegram", 0, values)
	api.call(t, testTelegramPath, old, 404, telegramAuthorize)
	if f.botToken("telegram") != "" || f.botLimits("telegram").Inbound {
		t.Fatal("saving credentials unexpectedly activated the service")
	}
	switches := settingRow{"admin_id": botTestUser, "receive": "1", "admin_receive": "1", "outbound": "1"}
	keep := []string{"token", "admin_webhook_secret", "webhook_secret"}
	admin.call(t, "POST /console-settings/telegram", strings.Replace(botSectionBody(version, switches, keep...), botTestUser, botTestAdmin, 1), 422)
	version = saveBotSection(t, admin, "telegram", version, switches, keep...)
	if caps := f.botLimits("telegram"); !caps.Web || !caps.Admin || !caps.Inbound || !caps.Outbound {
		t.Fatal("activation")
	}
	api.call(t, testTelegramPath, old, 403, tgTestAuth)
	api.call(t, testTelegramPath, old, 200, telegramAuthorize)
	rec := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(rec, f.user))
	customer := api
	customer.cookie = rec.Result().Cookies()[0]
	tgSend(t, api, 682, tgIssue(t, customer, f.user), 200)
	if text := tgSend(t, api, 683, "/help", 200); strings.Contains(text, "/disable") {
		t.Fatal("implicit write grant")
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		recipient, gen, e := f.botDestination(tx, f.user, "telegram")
		if recipient != botTestUser || gen == "" {
			t.Fatal("account binding unavailable")
		}
		return e
	}))
	var stored settingsBook
	settlementCheck(t, persist.Load(f.db, consoleSettingsKey, &stored))
	botNonDisclosure(t, []byte(accessJSON(stored)))
	for _, path := range []string{"GET /bots/control", "GET /console-settings", "GET /console-settings/telegram", "GET /audit"} {
		b, _ := admin.call(t, path, "", 200)
		botNonDisclosure(t, b)
	}
	// No real transport. Verify only a fake request's destination and identity.
	called := 0
	tr := telegramTransport(func(r *http.Request) (*http.Response, error) {
		called++
		if r.URL.Host != "api.telegram.org" || r.URL.Path != "/bot"+botSettingsToken+"/sendMessage" {
			t.Fatal("incorrect recipient transport")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})
	settlementCheck(t, f.deliverBotVia(t.Context(), tr, "telegram", botTestUser, "test", "nonce"))
	settlementCheck(t, persist.Save(f.db, telegramModeKey, telegramMode{Mode: "poll", Credential: identity.Hash(botSettingsToken), Revision: "polling"}))
	version = saveBotSection(t, admin, "telegram", version, values)
	if e := f.deliverBotVia(t.Context(), tr, "telegram", botTestUser, "test", "nonce"); e == nil || called != 1 {
		t.Fatal("disabled credential remained usable")
	}
	if mode, e := loadTelegramMode(f.db); e != nil || mode.Mode != "off" {
		t.Fatal("old poll session not stopped")
	}
	api.call(t, tgHook, telegramFixture(684, "/help"), 404, tgTestAuth)
	api.call(t, testTelegramPath, old, 404, telegramAuthorize)
	saveBotSection(t, admin, "telegram", version, nil)
	if _, ok := f.webBot("telegram"); ok {
		t.Fatal("unexpected web profile")
	}
}

func TestBotSettingsDiscordRuntime(t *testing.T) {
	clearBotSettings(t)
	f := newSettlementSite(t)
	api := testConsole(t, f.Server)
	admin := api.login(t)
	public, priv, e := ed25519.GenerateKey(nil)
	settlementCheck(t, e)
	values := settingRow{"application_id": "123456789", "admin_id": botTestAdmin, "public_key": hex.EncodeToString(public), "token": discordSettingsToken, "outbound": "1", "receive": "1"}
	ping := `{"type":1}`
	api.call(t, discordHook, ping, 404, discordSignature(priv, ping, 0))
	admin.call(t, "POST /console-settings/discord", strings.Replace(botSectionBody(0, values), hex.EncodeToString(public), "broken", 1), 422)
	version := saveBotSection(t, admin, "discord", 0, values)
	api.call(t, discordHook, ping, 200, discordSignature(priv, ping, 0))
	api.call(t, discordHook, ping, 401)
	raw, _ := admin.call(t, "GET /console-settings/discord", "", 200)
	botNonDisclosure(t, raw)
	sub := f.botSubject("discord", botTestUser)
	sealed := f.protectBotRecipient("discord", f.user, botTestUser)
	if f.readBotRecipient("discord", f.user, sealed, sub) != botTestUser {
		t.Fatal("web credential not bound")
	}
	if botToken("discord") != "" {
		t.Fatal("process environment changed")
	}
	separate := newSettlementSite(t)
	if separate.botToken("discord") != "" || separate.discordAppID() != "" || separate.readBotRecipient("discord", f.user, sealed, sub) != "" {
		t.Fatal("cross-controller leak")
	}
	calls := 0
	tr := telegramTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "discord.com" || r.Header.Get("Authorization") != "Bot "+discordSettingsToken {
			t.Fatal("invalid discord transport")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"123456789"}`))}, nil
	})
	settlementCheck(t, f.deliverBotVia(t.Context(), tr, "discord", botTestUser, "test", "nonce"))
	if calls != 2 {
		t.Fatal("expected private channel then message")
	}
	chatPolicyOn(t, f.Server, "discord", botChannel{Personal: true, Operations: true})
	newKey, newPriv, e := ed25519.GenerateKey(nil)
	settlementCheck(t, e)
	values["application_id"] = "789123456"
	values["public_key"] = hex.EncodeToString(newKey)
	admin.call(t, "POST /console-settings/discord", botSectionBody(version, values), 422)
	values["token"] = "new_discord_application_private_token"
	version = saveBotSection(t, admin, "discord", version, values)
	api.call(t, discordHook, ping, 401, discordSignature(priv, ping, 0))
	api.call(t, discordHook, ping, 200, discordSignature(newPriv, ping, 0))
	if f.readBotRecipient("discord", f.user, sealed, sub) != "" {
		t.Fatal("previous application recipient reused")
	}
	if p, e := loadBotPolicy(f.db); e != nil || !p.Discord.Paused || !p.Discord.Operations {
		t.Fatal("review required on identity change")
	}
	saveBotSection(t, admin, "discord", version, nil)
	api.call(t, discordHook, ping, 404, discordSignature(newPriv, ping, 0))
}

func TestBotSettingsPortalAndLegacyFallback(t *testing.T) {
	clearBotSettings(t)
	old := filepath.Join(t.TempDir(), "old")
	settlementCheck(t, os.WriteFile(old, []byte(tgTestKey), 0600))
	t.Setenv(tgSecretFile, old)
	t.Setenv("HOPAXIS_PORTAL_URL", "https://old.example.org")
	f := newSettlementSite(t)
	api := testConsole(t, f.Server)
	admin := api.login(t)
	if f.botPortal() != "https://old.example.org/portal" || !f.botLimits("telegram").Inbound {
		t.Fatal("legacy unavailable")
	}
	for _, origin := range []string{"http://example.org", "https://bad@example.org", "https://example.org/admin", "https://127.0.0.1:8000", "https://example.org/?key=secret"} {
		admin.call(t, "POST /console-settings/bot-portal", botSectionBody(0, settingRow{"origin": origin}), 422)
	}
	ver := saveBotSection(t, admin, "bot-portal", 0, settingRow{"origin": "https://console.example.org:8443/"})
	if f.botPortal() != "https://console.example.org:8443/portal" || f.telegramPublicHook() != "https://console.example.org:8443"+tgPath {
		t.Fatal("portal origin not updated")
	}
	v := saveBotSection(t, admin, "telegram", 0, settingRow{"token": botSettingsToken})
	if f.botLimits("telegram").Inbound {
		t.Fatal("partial web config inherited another webhook")
	}
	saveBotSection(t, admin, "telegram", v, nil)
	saveBotSection(t, admin, "bot-portal", ver, nil)
	if !f.botLimits("telegram").Inbound || f.botPortal() != "https://old.example.org/portal" {
		t.Fatal("fallback not restored")
	}
}
