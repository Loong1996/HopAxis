package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const tgHook = "POST /bots/telegram"
const tgPost = "POST /portal/telegram"
const tgTestKey = "independent_telegram_bot_secret_for_test"

func tgTestAuth(r *http.Request) { r.Header.Set(telegramHeader, tgTestKey) }
func tgClients(t *testing.T, f *settlementSite, writes string) (webClient, webClient) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "key")
	settlementCheck(t, os.WriteFile(file, []byte(tgTestKey), 0600))
	t.Setenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE", "")
	t.Setenv(tgSecretFile, file)
	t.Setenv(tgWrites, writes)
	hook := testConsole(t, f.Server)
	rec := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(rec, f.user))
	user := hook
	user.cookie = rec.Result().Cookies()[0]
	return hook, user
}

func tgIssue(t *testing.T, user webClient, uid string) string {
	t.Helper()
	b, _ := user.call(t, tgPost, fmt.Sprintf(`{"action":"issue","account":%q}`, uid), 200)
	var out struct{ Code string }
	settlementCheck(t, json.Unmarshal(b, &out))
	if out.Code == "" {
		t.Fatal("missing binding code")
	}
	return "/bind " + out.Code
}

func tgSend(t *testing.T, hook webClient, id int, cmd string, want int) string {
	t.Helper()
	body := strings.Replace(telegramFixture(id, cmd), `"message_id":101`, fmt.Sprintf(`"message_id":%d`, id), 1)
	b, _ := hook.call(t, tgHook, body, want, tgTestAuth)
	if want == 204 {
		return ""
	}
	var out struct {
		Method, Text string
		Chat         int64 `json:"chat_id"`
		Protect      bool  `json:"protect_content"`
	}
	settlementCheck(t, json.Unmarshal(b, &out))
	if out.Method != "sendMessage" || out.Chat != 5000000001 || !out.Protect || strings.Contains(out.Text, "dest.test") {
		t.Fatal("unsafe response")
	}
	return out.Text
}

func TestTelegramUserBindingAndScope(t *testing.T) {
	f := newSettlementSite(t)
	hook, user := tgClients(t, f, "")
	hook.call(t, "GET /portal/telegram", "", 401)
	user.call(t, tgPost, fmt.Sprintf(`{"action":"issue","account":%q}`, f.sponsor), 401)
	hook.call(t, tgHook, telegramFixture(1, "/account"), 403, telegramAuthorize)
	tgSend(t, hook, 1, "/account", 204)
	old := tgIssue(t, user, f.user)
	bind := tgIssue(t, user, f.user)
	b, _ := user.call(t, "GET /portal/telegram", "", 200)
	if strings.Contains(string(b), "code") {
		t.Fatal("code returned twice")
	}
	tgSend(t, hook, 2, old, 204)
	hook.call(t, tgHook, strings.Replace(telegramFixture(3, bind), `"message_id"`, `"forward_origin":{},"message_id"`, 1), 204, tgTestAuth)
	tgSend(t, hook, 3, bind, 200)
	other := strings.ReplaceAll(telegramFixture(4, bind), "5000000001", "6000000001")
	hook.call(t, tgHook, other, 204, tgTestAuth)
	hook.call(t, tgHook, strings.Replace(other, bind, "/account", 1), 204, tgTestAuth)
	if msg := tgSend(t, hook, 5, "/account", 200); !strings.Contains(msg, "999999998.00") {
		t.Fatal(msg)
	}
	tgSend(t, testConsole(t, f.Server), 5, "/account", 204)
	tgSend(t, hook, 6, "/enable 012345abcdef", 204)
	tgSend(t, hook, 7, "/status", 204)
	tgSend(t, hook, 8, "/account "+f.sponsor, 204)
	tgSend(t, hook, 9, "/disable 127.0.0.1:22", 204)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	var service string
	var expires int64
	settlementCheck(t, f.db.QueryRow("SELECT service,expires FROM commerce_subscriptions WHERE account=? AND plan=?", f.user, f.plan).Scan(&service, &expires))
	usage := spec.Usage{Day: time.Now().UTC().Format(time.DateOnly), NodeID: "a", ServiceID: service, ListenerID: "listener", Role: "entry", RX: 124, TX: 456}
	_, err := f.exchange(f.peers["a"], spec.Report{Status: spec.NodeStatus{ID: "a"}, Batch: &spec.Batch{ID: "tg-batch", Usage: []spec.Usage{usage}}})
	settlementCheck(t, err)
	if msg := tgSend(t, hook, 10, "/usage", 200); !strings.Contains(msg, "124 B，下载 456 B") {
		t.Fatal(msg)
	}
	if msg := tgSend(t, hook, 11, "/expiry", 200); !strings.Contains(msg, time.Unix(expires, 0).UTC().Format(time.DateTime)) {
		t.Fatal(msg)
	}
	user.call(t, tgPost, fmt.Sprintf(`{"action":"revoke","account":%q}`, f.user), 200)
	tgSend(t, hook, 12, "/account", 204)
	tgSend(t, hook, 13, bind, 204)
}

func TestTelegramUserConfirmRule(t *testing.T) {
	f := newSettlementSite(t)
	hook, user := tgClients(t, f, "1")
	grant := selfGrant{First: 21000, Last: 21002, Limit: 1, Templates: []selfOption{{"tpl", "模板"}}, Destinations: []selfOption{{"dest", "目标"}}}
	settlementCheck(t, f.selfGrantChange(nil, selfCommand{Action: "grant", Account: f.user, Revision: 2, Grant: &grant}))
	create := selfCommand{Action: "create", Account: f.user, Revision: 2, Version: 1, Name: "hidden", Template: selfHandle(f.user, "t", "tpl"), Destination: selfHandle(f.user, "d", "dest"), Port: 21001}
	raw, _ := json.Marshal(create)
	user.call(t, "POST /portal/selfservice", string(raw), 200)
	f.ack(t, "ix")
	f.ack(t, "a")
	tgSend(t, hook, 1, tgIssue(t, user, f.user), 200)
	rules := tgSend(t, hook, 2, "/rules", 200)
	if !strings.Contains(rules, "21001") {
		t.Fatal(rules)
	}
	handle := strings.Fields(rules)[1]
	start := func(id int, op string) string {
		prompt := tgSend(t, hook, id, op+" "+handle, 200)
		_, confirm, ok := strings.Cut(prompt, "\n/confirm ")
		if !ok {
			t.Fatal(prompt)
		}
		return "/confirm " + confirm
	}
	confirm := start(3, "/disable")
	tgSend(t, hook, 4, "/confirm "+identity.Random(), 204)
	tgSend(t, hook, 5, confirm, 204)
	confirm = start(6, "/disable")
	if d, err := active(f.db); err != nil || d.Job.ID != "" {
		t.Fatal("changed without confirmation")
	}
	if msg := tgSend(t, hook, 7, confirm, 200); !strings.Contains(msg, "已提交") {
		t.Fatal(msg)
	}
	tgSend(t, hook, 8, confirm, 204)
	f.ack(t, "a")
	f.ack(t, "ix")
	cur, err := current(f.db)
	settlementCheck(t, err)
	if !cur.Catalog.Services[0].Disabled {
		t.Fatal("not disabled")
	}
	confirm = start(9, "/enable")
	rec, err := selfLoad(f.db, f.user)
	settlementCheck(t, err)
	rec.Version++
	settlementCheck(t, persist.Save(f.db, "selfservice/"+f.user, rec))
	if msg := tgSend(t, hook, 10, confirm, 200); !strings.Contains(msg, "未能") {
		t.Fatal(msg)
	}
	confirm = start(11, "/enable")
	if msg := tgSend(t, hook, 12, confirm, 200); !strings.Contains(msg, "已提交") {
		t.Fatal(msg)
	}
	f.ack(t, "ix")
	f.ack(t, "a")
	cur, err = current(f.db)
	settlementCheck(t, err)
	if cur.Catalog.Services[0].Disabled {
		t.Fatal("not enabled")
	}
}

func TestTelegramUserExpiryAndRevocation(t *testing.T) {
	f := newSettlementSite(t)
	hook, user := tgClients(t, f, "1")
	t.Setenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE", os.Getenv(tgSecretFile))
	testConsole(t, f.Server).call(t, tgHook, telegramFixture(1, "/account"), 404, tgTestAuth)
	t.Setenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE", "")
	cmd := tgIssue(t, user, f.user)
	hash := identity.Hash(strings.TrimPrefix(cmd, "/bind "))
	var codes map[string]tgCode
	settlementCheck(t, persist.Load(f.db, tgCodesKey, &codes))
	if len(codes) != 1 || codes[hash].Account != f.user {
		t.Fatal("expected one hashed code")
	}
	codes[hash] = tgCode{f.user, time.Now().Unix() - 1}
	settlementCheck(t, persist.Save(f.db, tgCodesKey, codes))
	tgSend(t, hook, 1, cmd, 204)
	tgSend(t, hook, 2, tgIssue(t, user, f.user), 200)
	var link tgLink
	settlementCheck(t, persist.Load(f.db, tgAccountKey+f.user, &link))
	token := identity.Random()
	link.Pending = &tgConfirmation{Hash: identity.Hash(token), Generation: link.Generation, Expires: time.Now().Unix() - 1, Command: selfCommand{Account: f.user, Action: "start"}}
	settlementCheck(t, persist.Save(f.db, tgAccountKey+f.user, link))
	tgSend(t, hook, 3, "/confirm "+token, 204)
	_, err := f.db.Exec("UPDATE commerce_accounts SET enabled=? WHERE id=?", false, f.user)
	settlementCheck(t, err)
	tgSend(t, hook, 4, "/account", 204)
	tgSend(t, hook, 5, "/rules", 204)
}
