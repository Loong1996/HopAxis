package control

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/bcrypt"
)

const discordHook = "POST /bots/discord"

func discordTestKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	settlementCheck(t, err)
	t.Setenv("HOPAXIS_DISCORD_PUBLIC_KEY", hex.EncodeToString(pub))
	t.Setenv("HOPAXIS_DISCORD_APPLICATION_ID", "123456789")
	t.Setenv("HOPAXIS_DISCORD_ADMIN_ID", "9000000001")
	return priv
}

func discordSignature(priv ed25519.PrivateKey, body string, delta int64) func(*http.Request) {
	return func(r *http.Request) {
		stamp := strconv.FormatInt(time.Now().Unix()+delta, 10)
		r.Header.Set("X-Signature-Timestamp", stamp)
		r.Header.Set("X-Signature-Ed25519", hex.EncodeToString(ed25519.Sign(priv, []byte(stamp+body))))
	}
}

func discordInput(id int, user, name, code string) string {
	extra := ""
	if code != "" {
		extra = fmt.Sprintf(`,"options":[{"name":"code","type":3,"value":%q}]`, code)
	}
	return fmt.Sprintf(`{"type":2,"application_id":"123456789","id":"%d","context":1,"channel":{"type":1},"user":{"id":"%s","username":"admin"},"data":{"type":1,"name":%q%s},"token":"sensitive-token"}`, id, user, name, extra)
}

func discordExpect(t *testing.T, api webClient, priv ed25519.PrivateKey, body, want string) {
	t.Helper()
	raw, _ := api.call(t, discordHook, body, 200, discordSignature(priv, body, 0))
	var result struct {
		Type int
		Data struct {
			Flags   int
			Content string
			Allowed struct{ Parse []string } `json:"allowed_mentions"`
		}
	}
	settlementCheck(t, json.Unmarshal(raw, &result))
	if result.Type != 4 || result.Data.Flags != 64 || result.Data.Allowed.Parse == nil || len(result.Data.Allowed.Parse) != 0 || !strings.Contains(result.Data.Content, want) {
		t.Fatalf("unexpected interaction response %s, wanted %s", raw, want)
	}
	for _, secret := range []string{"sensitive", "@", "10.1.0.", "dest.test", "buyer", "sponsor", "9000000001", "已关闭"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("unexpected disclosure %s", raw)
		}
	}
}

func TestDiscordCodeExpiryAndConcurrentUse(t *testing.T) {
	f := newSettlementSite(t)
	key := discordTestKey(t)
	handler := f.Handler()
	code := identity.Random()
	pending := discordLink{Code: identity.Hash("123456789/code/" + code), Expires: time.Now().Unix() - 1}
	save := func() {
		settlementCheck(t, persist.Save(f.db, discordLinksKey, map[string]discordLink{f.user: pending}))
	}
	save()
	discordExpect(t, testConsole(t, f.Server), key, discordInput(1, "201", "bind", code), "无效")
	pending.Expires = time.Now().Unix() + 300
	save()
	results := make(chan string, 2)
	for i := range 2 {
		go func() {
			raw := discordInput(i+2, strconv.Itoa(201+i), "bind", code)
			r := httptest.NewRequest("POST", "/api/v2/bots/discord", strings.NewReader(raw))
			r.Header.Set("Content-Type", "application/json")
			discordSignature(key, raw, 0)(r)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			results <- w.Body.String()
		}()
	}
	got := <-results + <-results
	if strings.Count(got, "绑定成功") != 1 || strings.Count(got, "绑定码无效") != 1 {
		t.Fatalf("expected exactly one successful redemption: %s", got)
	}
}

func TestDiscordSignatureAndPrivacy(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	s, _ := fixture(t)
	const ping = `{ "type": 1 }`
	t.Setenv("HOPAXIS_DISCORD_PUBLIC_KEY", "")
	testConsole(t, s).call(t, discordHook, ping, 404)
	key := discordTestKey(t)
	api := testConsole(t, s)
	sign := discordSignature(key, ping, 0)
	api.call(t, discordHook, ping, 401)
	api.call(t, discordHook, ping+" ", 401, sign)
	api.call(t, discordHook, ping, 401, discordSignature(key, ping, -140))
	api.call(t, discordHook, ping, 401, discordSignature(key, ping, 40))
	api.call(t, discordHook, ping, 401, sign, func(r *http.Request) { r.Header.Add("X-Signature-Timestamp", "1") })
	raw, _ := api.call(t, discordHook, ping, 200, sign)
	if strings.TrimSpace(string(raw)) != `{"type":1}` {
		t.Fatal(string(raw))
	}
	body := discordInput(1, "9000000001", "status", "")
	wrong := strings.Replace(body, "123456789", "888888888", 1)
	api.call(t, discordHook, wrong, 401, discordSignature(key, wrong, 0))
	for _, part := range []string{`"context":0`, `"context":2`, `"context":1,"guild_id":"42"`, `"context":1,"member":{"permissions":"8"}`, `"version":1`} {
		discordExpect(t, api, key, strings.Replace(body, `"context":1`, part, 1), "一对一")
	}
	discordExpect(t, api, key, body, "个节点")
	discordExpect(t, testConsole(t, s), key, body, "已处理")
	discordExpect(t, api, key, discordInput(2, "9000000002", "status", ""), "用户中心")
	discordExpect(t, api, key, discordInput(3, "9000000001", "apply", ""), "不支持")
	discordExpect(t, api, key, discordInput(4, "9000000001", "tickets", ""), "用户中心")
}

func TestDiscordBindingAndQueries(t *testing.T) {
	f := newSettlementSite(t)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	cur, err := current(f.db)
	settlementCheck(t, err)
	sid := cur.Catalog.Services[0].ID
	u := spec.Usage{Day: time.Now().UTC().Format(time.DateOnly), NodeID: "a", ServiceID: sid, ListenerID: "sensitive", Role: "entry", RX: 2048, TX: 1024}
	_, err = f.exchange(f.peers["a"], spec.Report{Status: spec.NodeStatus{ID: "a"}, Batch: &spec.Batch{ID: "discord-test", Usage: []spec.Usage{u}}})
	settlementCheck(t, err)
	hash, err := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.MinCost)
	settlementCheck(t, err)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		if _, e := tx.Exec("UPDATE commerce_accounts SET password=? WHERE id=?", hash, f.user); e != nil {
			return e
		}
		if e := persist.Save(tx, "commerce-config", commerceSettings{Tickets: true}); e != nil {
			return e
		}
		if _, e := commerceTickets(tx, f.user, "", "sensitive", "sensitive", "create"); e != nil {
			return e
		}
		ticket, e := commerceTickets(tx, f.sponsor, "", "other", "other", "create")
		if e != nil {
			return e
		}
		_, e = commerceTickets(tx, f.sponsor, ticket.(map[string]string)["id"], "", "", "close")
		return e
	}))
	key := discordTestKey(t)
	api := testConsole(t, f.Server)
	api.call(t, "GET /portal/discord", "", 401)
	portal := api
	rec := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(rec, f.user))
	portal.cookie = rec.Result().Cookies()[0]
	issue := fmt.Sprintf(`{"account":%q,"action":"issue","password":"test-password"}`, f.user)
	portal.call(t, "POST /portal/discord", strings.Replace(issue, f.user, f.sponsor, 1), 401)
	portal.call(t, "POST /portal/discord", strings.Replace(issue, "test-password", "wrong", 1), 403)
	generate := func() string {
		raw, _ := portal.call(t, "POST /portal/discord", issue, 200)
		var data struct{ Code string }
		settlementCheck(t, json.Unmarshal(raw, &data))
		if data.Code == "" {
			t.Fatal("missing code")
		}
		var stored json.RawMessage
		settlementCheck(t, persist.Load(f.db, discordLinksKey, &stored))
		status, _ := portal.call(t, "GET /portal/discord", "", 200)
		if strings.Contains(string(stored)+string(status), data.Code) {
			t.Fatal("plain code retained")
		}
		return data.Code
	}
	old, code := generate(), generate()
	const user = "1234004321"
	cmd := func(id int, name, code, want string) {
		t.Helper()
		discordExpect(t, api, key, discordInput(id, user, name, code), want)
	}
	cmd(1, "bind", old, "无效")
	cmd(2, "bind", code, "成功")
	cmd(2, "bind", code, "已处理")
	discordExpect(t, api, key, discordInput(3, "1234004322", "bind", code), "无效")
	cmd(4, "traffic", "", "上传 2.00 KiB，下载 1.00 KiB")
	cmd(5, "plan", "", "Monthly · 有效")
	cmd(6, "tickets", "", "待回复")
	discordExpect(t, api, key, discordInput(7, "1234004322", "traffic", ""), "用户中心")
	portal.call(t, "POST /portal/discord", issue, 409)
	status, _ := portal.call(t, "GET /portal/discord", "", 200)
	if !strings.Contains(string(status), `"tail":"4321"`) || strings.Contains(string(status), user) {
		t.Fatal(string(status))
	}
	for _, enabled := range []bool{false, true} {
		_, err = f.db.Exec("UPDATE commerce_accounts SET enabled=? WHERE id=?", enabled, f.user)
		settlementCheck(t, err)
		if !enabled {
			cmd(8, "plan", "", "用户中心")
		}
	}
	portal.call(t, "POST /portal/discord", strings.Replace(issue, "issue", "unlink", 1), 200)
	cmd(9, "plan", "", "用户中心")
	cmd(10, "bind", code, "无效")
	after, err := current(f.db)
	settlementCheck(t, err)
	if cur.Revision != after.Revision {
		t.Fatal("unexpected deployment")
	}
}
