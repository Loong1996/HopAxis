package control

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const (
	tgDraftFlag = "HOPAXIS_TELEGRAM_ADMIN_ALLOW_DRAFTS"
	dcDraftFlag = "HOPAXIS_DISCORD_ADMIN_ALLOW_DRAFTS"
	draftText   = "请帮我启用线路 #edge"
)

func botSite(t *testing.T, flag string) (*staffSite, webClient, ed25519.PrivateKey) {
	t.Helper()
	t.Setenv(tgDraftFlag, flag)
	t.Setenv(dcDraftFlag, flag)
	t.Setenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE", "")
	t.Setenv(tgSecretFile, "")
	key := discordTestKey(t)
	f := newStaffSite(t)
	return f, telegramSetup(t, f.Server), key
}

func discordDraftInput(id int, question string) string {
	return strings.Replace(discordInput(id, "9000000001", "draft", question), `"name":"code"`, `"name":"change"`, 1)
}

func botHistory(t *testing.T, f *staffSite, n int) assistantDrafts {
	t.Helper()
	list, err := loadAssistantDrafts(f.db)
	if err != nil || len(list) != n {
		t.Fatalf("got %d drafts, want %d, err %v", len(list), n, err)
	}
	return list
}

func TestAssistantBotAuthorization(t *testing.T) {
	f, api, key := botSite(t, "")
	tg, dc := telegramFixture(1, "/draft "+draftText), discordDraftInput(1, draftText)
	denied := func(api webClient) {
		t.Helper()
		api.call(t, testTelegramPath, tg, 204, telegramAuthorize)
		discordExpect(t, api, key, dc, "不支持")
	}
	denied(api)
	t.Setenv(tgWrites, "1")
	t.Setenv(tgDraftFlag, "true")
	t.Setenv(dcDraftFlag, "true")
	denied(testConsole(t, f.Server))

	t.Setenv(tgDraftFlag, "1")
	t.Setenv(dcDraftFlag, "1")
	t.Setenv(tgSecretFile, os.Getenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE"))
	t.Setenv("HOPAXIS_DISCORD_ADMIN_ID", "")
	denied(testConsole(t, f.Server))
	t.Setenv("HOPAXIS_DISCORD_ADMIN_ID", "9000000001")
	file := filepath.Join(t.TempDir(), "personal")
	settlementCheck(t, os.WriteFile(file, []byte(tgTestKey), 0600))
	t.Setenv(tgSecretFile, file)
	api = testConsole(t, f.Server)
	api.call(t, tgHook, tg, 204, tgTestAuth)
	api.call(t, testTelegramPath, tg, 403, tgTestAuth)
	api.call(t, testTelegramPath, tg, 403)
	for _, bad := range []string{
		strings.ReplaceAll(tg, "5000000001", "5000000002"),
		strings.Replace(tg, `"type":"private"`, `"type":"group"`, 1),
		strings.Replace(tg, `"is_bot":false`, `"is_bot":true`, 1),
		strings.Replace(tg, `"message_id"`, `"forward_origin":{},"message_id"`, 1),
		strings.Replace(tg, `"message_id"`, `"reply_to_message":{},"message_id"`, 1),
		strings.Replace(tg, `"date":`, `"date":-`, 1),
		strings.Replace(tg, "/draft ", "", 1),
		strings.Replace(tg, "/draft ", "/draft@other ", 1),
	} {
		api.call(t, testTelegramPath, bad, 204, telegramAuthorize)
	}
	api.call(t, discordHook, dc, 401)
	api.call(t, discordHook, dc+" ", 401, discordSignature(key, dc, 0))
	api.call(t, discordHook, dc, 401, discordSignature(key, dc, -140))
	discordExpect(t, api, key, strings.Replace(dc, "9000000001", "9000000002", 1), "不支持")
	for _, bad := range []string{
		strings.Replace(dc, `"context":1`, `"context":2`, 1),
		strings.Replace(dc, `"context":1`, `"context":1,"guild_id":"123"`, 1),
		strings.Replace(dc, `"channel":{"type":1}`, `"channel":{"type":3}`, 1),
		strings.Replace(dc, `"username"`, `"bot":true,"username"`, 1),
	} {
		discordExpect(t, api, key, bad, "一对一")
	}
	discordExpect(t, api, key, discordDraftInput(1, ""), "change")
	discordExpect(t, api, key, strings.Replace(dc, `"type":3`, `"type":4`, 1), "change")
	discordExpect(t, api, key, strings.Replace(dc, `"change"`, `"ticket"`, 1), "change")
	discordExpect(t, api, key, strings.Replace(dc, `"options":[`, `"options":[{"name":"apply","type":3,"value":"yes"},`, 1), "change")
	f.admin.call(t, "POST /apps", `{"action":"disable","id":"assistant","revision":1}`, 200)
	denied(api)
	api.call(t, testTelegramPath, telegramFixture(1, "/status"), 200, telegramAuthorize)
	discordExpect(t, api, key, discordInput(1, "9000000001", "status", ""), "个节点")
	botHistory(t, f, 0)
}

func TestAssistantBotReviewAndConfirm(t *testing.T) {
	for _, source := range []string{"telegram", "discord"} {
		t.Run(source, func(t *testing.T) {
			f, api, key := botSite(t, "1")
			before, err := current(f.db)
			settlementCheck(t, err)
			// Even a valid browser cookie on the webhook must not bind a ticket.
			api.cookie = f.admin.cookie
			var raw []byte
			if source == "telegram" {
				body := telegramFixture(7, "/draft "+draftText)
				raw, _ = api.call(t, testTelegramPath, body, 200, telegramAuthorize)
				again := testConsole(t, f.Server)
				again.call(t, testTelegramPath, body, 204, telegramAuthorize)
				again.call(t, testTelegramPath, telegramFixture(8, "/draft "+draftText), 204, telegramAuthorize)
				again.call(t, testTelegramPath, telegramFixture(9, "/confirm test"), 204, telegramAuthorize)
			} else {
				body := discordDraftInput(7, draftText)
				raw, _ = api.call(t, discordHook, body, 200, discordSignature(key, body, 0))
				discordExpect(t, testConsole(t, f.Server), key, body, "已处理")
				discordExpect(t, api, key, discordInput(8, "9000000001", "apply", ""), "不支持")
			}
			list := botHistory(t, f, 1)
			d := list[0]
			if d.Summary.Source != source || d.Summary.Status != "draft" || d.Summary.Action != "start" || d.Summary.ServiceID != "edge" ||
				d.Session != "" || d.Digest != "" || !d.Expires.IsZero() || d.Review == "" || d.Summary.JobID != "" {
				t.Fatal("unexpected proposal or approval state")
			}
			if !strings.Contains(string(raw), "已生成草稿 "+d.Summary.ID[:8]) || !strings.Contains(string(raw), "尚未执行") {
				t.Fatal("missing draft receipt")
			}
			for _, secret := range []string{"edge", "private", "10.1.0.", "22002", "0.0.0.0", "direct", "ticket", "sensitive-token", testTelegramSecret, d.Summary.ID, d.Review, api.cookie.Value} {
				if strings.Contains(string(raw), secret) {
					t.Fatal("disclosure in reply", secret)
				}
			}
			stored, _ := json.Marshal(list)
			logs, _ := f.admin.call(t, "GET /audit", "", 200)
			for _, secret := range []string{draftText, "5000000001", "9000000001", testTelegramSecret, api.cookie.Value, "sensitive-token"} {
				if strings.Contains(string(stored)+string(logs), secret) {
					t.Fatal("sensitive data in KV or audit")
				}
			}
			if !strings.Contains(string(logs), "bot:"+source) || !strings.Contains(string(logs), "assistant_draft") || !strings.Contains(string(logs), d.Summary.ID) {
				t.Fatal("missing attribution")
			}
			history, _ := f.admin.call(t, aiHistory, "", 200)
			if !strings.Contains(string(history), `"source":"`+source+`"`) || strings.Contains(string(history), d.Review) || strings.Contains(string(history), "ticket") {
				t.Fatal("incorrect public history projection")
			}
			p := assistantReview{assistantSummary: d.Summary, Ticket: d.Summary.ID[:8]}
			f.admin.call(t, aiAction(p, "apply"), aiConfirm(p), 409)
			f.admin.call(t, "POST /plans/"+p.ID+"/apply", "{}", 409)
			f.guest.call(t, aiAction(p, "resume"), "{}", 401)
			f.admin.call(t, aiAction(p, "resume"), "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.invalid") })
			f.admin.call(t, aiAction(p, "resume"), `{"confirm":true}`, 400)
			resumed := aiReadPreview(t, f.admin, aiAction(p, "resume"), "{}")
			if resumed.Source != source || resumed.Targets[0] != "private.test:443" {
				t.Fatal("missing origin or impact")
			}
			f.guest.login(t).call(t, aiAction(p, "apply"), aiConfirm(resumed), 409)
			f.admin.call(t, aiAction(p, "apply"), strings.Replace(aiConfirm(resumed), "true", "false", 1), 422)
			after, err := current(f.db)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("catalog changed without approval", err)
			}
			if currentJob, err := active(f.db); err != nil || currentJob.Job.ID != "" {
				t.Fatal("premature deployment", err)
			}
			f.admin.call(t, aiAction(p, "apply"), aiConfirm(resumed), 200)
			f.admin.call(t, aiAction(p, "apply"), aiConfirm(resumed), 409)
			f.ack(t)
			after, err = current(f.db)
			if err != nil || after.Revision != before.Revision+1 || after.Catalog.Services[0].Disabled {
				t.Fatal("missing confirmed change", err)
			}
			completed := botHistory(t, f, 1)[0]
			if completed.Summary.Source != source || completed.Summary.JobID == "" || completed.Digest != "" || completed.Review != "" {
				t.Fatal("invalid completed draft")
			}
		})
	}
}

func TestAssistantBotScopeAndModelIsolation(t *testing.T) {
	var hits atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(500)
	}))
	defer mock.Close()
	t.Setenv("HOPAXIS_AI_ENDPOINT", mock.URL+"/v1/chat/completions")
	t.Setenv("HOPAXIS_AI_MODEL", "local-test")
	t.Setenv("HOPAXIS_AI_API_KEY", "")
	f, api, key := botSite(t, "1")
	raw, _ := f.admin.call(t, "GET /assistant/config", "", 200)
	var cfg struct{ Binding string }
	settlementCheck(t, json.Unmarshal(raw, &cfg))
	if cfg.Binding == "" {
		t.Fatal("missing mock binding")
	}
	f.admin.call(t, "POST /assistant/config", fmt.Sprintf(`{"enabled":true,"binding":%q}`, cfg.Binding), 200)
	for i, question := range []string{
		"删除线路 #edge", "启用线路 #edge\n停用线路 #other", "启用线路 #edge; reboot",
		"线路 #edge 落地换成 127.0.0.1:443", "启用线路 #unknown", "启用线路 #managed",
		"启用线路 #cs-old", "启用线路 #ss-old", "启用线路 #metered-old", "启用线路 #conflict",
		"重启线路 #edge", strings.Repeat("x", 1025),
	} {
		discordExpect(t, api, key, discordDraftInput(i+1, question), "未生成草稿")
	}
	botHistory(t, f, 0)
	discordExpect(t, api, key, discordDraftInput(13, "线路 #edge 下行限速改为 25 Mbps"), "已生成草稿")
	d := botHistory(t, f, 1)[0]
	if d.Edit.DownMbps == nil || *d.Edit.DownMbps != 25 || d.Edit.UpMbps != nil {
		t.Fatal("lost rate direction")
	}
	settlementCheck(t, persist.Save(f.db, targetPolicyKey, targetPolicy{Version: 1, Targets: []string{"private.test:443"}}))
	body := telegramFixture(1, "/draft "+draftText)
	response, _ := api.call(t, testTelegramPath, body, 200, telegramAuthorize)
	if !strings.Contains(string(response), assistantBotFailure) || strings.Contains(string(response), "private.test") {
		t.Fatal("unredacted policy error or bypass")
	}
	botHistory(t, f, 1)
	settlementCheck(t, persist.Save(f.db, targetPolicyKey, targetPolicy{Version: 2, Targets: []string{}}))
	cur, err := current(f.db)
	settlementCheck(t, err)
	cur.Catalog.Services[0].Name = "changed"
	submit(t, f.Server, cur.Catalog, cur.Revision)
	p := assistantReview{assistantSummary: d.Summary}
	f.admin.call(t, aiAction(p, "resume"), "{}", 409)
	if hits.Load() != 0 {
		t.Fatal("provider was contacted")
	}
}

func TestAssistantBotConcurrentReplay(t *testing.T) {
	f, _, key := botSite(t, "1")
	handler := f.Handler()
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for i := range 12 {
		wg.Go(func() {
			body, path, auth := telegramFixture(i+1, "/draft "+draftText), telegramEndpoint, telegramAuthorize
			if i%2 == 1 {
				body = discordDraftInput(1, draftText)
				path, auth = "/api/v2/bots/discord", discordSignature(key, body, 0)
			}
			req := httptest.NewRequest("POST", path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			auth(req)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != 200 && w.Code != 204 {
				t.Errorf("bad response %d", w.Code)
			}
			if strings.Contains(w.Body.String(), "已生成草稿") {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	list := botHistory(t, f, 2)
	if accepted.Load() != 2 || list[0].Summary.Source == list[1].Summary.Source {
		t.Fatal("duplicate proposals")
	}
}

func TestAssistantBotProtectBrowserReview(t *testing.T) {
	f, api, key := botSite(t, "1")
	p := aiReadPreview(t, f.admin, aiPreview, aiStart)
	// Both bots share the website's bounded history. Neither may evict a
	// browser review that could still be resumed.
	for i := range 6 {
		body := strings.Replace(telegramFixture(i+1, "/draft "+draftText), `"message_id":101`, fmt.Sprintf(`"message_id":%d`, i+1), 1)
		api.call(t, testTelegramPath, body, 200, telegramAuthorize)
	}
	for i := range 13 {
		discordExpect(t, api, key, discordDraftInput(i+1, draftText), "已生成草稿")
	}
	discordExpect(t, api, key, discordDraftInput(14, draftText), "未生成草稿")
	if botHistory(t, f, assistantHistoryLimit).find(p.ID) == nil {
		t.Fatal("website review evicted")
	}
	f.admin.call(t, aiAction(p, "discard"), "{}", 200)
	discordExpect(t, api, key, discordDraftInput(15, draftText), "已生成草稿")
	if botHistory(t, f, assistantHistoryLimit).find(p.ID) != nil {
		t.Fatal("discarded review not evicted")
	}
}
