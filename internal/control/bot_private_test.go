package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

const botTestAdmin = "9000000001"
const botTestUser = "5000000001"

func chatEnvironment(t *testing.T, channel string, token bool) ed25519.PrivateKey {
	t.Helper()
	file := filepath.Join(t.TempDir(), "secret")
	settlementCheck(t, os.WriteFile(file, []byte(tgTestKey), 0600))
	t.Setenv(tgSecretFile, file)
	t.Setenv("HOPAXIS_PORTAL_URL", "https://private.example.org:1234")
	t.Setenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE", "")
	var key ed25519.PrivateKey
	if channel == "discord" {
		key = discordTestKey(t)
	}
	t.Setenv(botVar(channel, "USER_ALLOW_WRITES"), "1")
	t.Setenv(botVar(channel, "ADMIN_ID"), botTestAdmin)
	t.Setenv(botVar(channel, "ADMIN_ALLOW_ACTIONS"), "1")
	t.Setenv(botVar(channel, "BOT_TOKEN_FILE"), "")
	if token {
		file = filepath.Join(t.TempDir(), "token")
		value := "synthetic-channel-credential-000"
		if channel == "telegram" {
			value = "1234567:" + value
		}
		settlementCheck(t, os.WriteFile(file, []byte(value), 0600))
		t.Setenv(botVar(channel, "BOT_TOKEN_FILE"), file)
	}
	return key
}
func chatPolicyOn(t *testing.T, s *Server, channel string, mode botChannel) botPolicy {
	t.Helper()
	p, e := loadBotPolicy(s.db)
	settlementCheck(t, e)
	p.Version++
	if channel == "discord" {
		p.Discord = mode
	} else {
		p.Telegram = mode
	}
	settlementCheck(t, persist.Save(s.db, botPolicyKey, p))
	return p
}
func bindChat(t *testing.T, s *Server, channel, uid, id string, login bool) string {
	t.Helper()
	subject := botSubject(channel, id)
	generation := identity.Random()
	sealed := protectBotRecipient(channel, uid, id)
	if channel == "telegram" {
		settlementCheck(t, persist.Save(s.db, tgChatKey+subject, uid))
		settlementCheck(t, persist.Save(s.db, tgAccountKey+uid, tgLink{Generation: generation, Chat: subject, Recipient: sealed, Login: login}))
	} else {
		settlementCheck(t, persist.Save(s.db, discordLinksKey, map[string]discordLink{uid: {Generation: generation, User: subject, Recipient: sealed, Login: login}}))
	}
	return generation
}
func chatSend(t *testing.T, s *Server, channel, user, command, expected string) botReply {
	t.Helper()
	in, ok := parseChat(command, false)
	if !ok {
		t.Fatal(command)
	}
	v := s.privateCommand(t.Context(), channel, user, in)
	if !strings.Contains(v.Text, expected) {
		if strings.Contains(v.Text, "#one-time=") || strings.Contains(v.Text, " ok ") {
			t.Fatalf("%s: private approval response did not contain %q", strings.Fields(command)[0], expected)
		}
		t.Fatalf("%s: got %q, want %q", strings.Fields(command)[0], v.Text, expected)
	}
	return v
}
func chatOK(t *testing.T, v botReply) string {
	t.Helper()
	if len(v.Buttons) == 0 || !strings.Contains(v.Buttons[0].Data, " ok ") {
		t.Fatal("no confirmation", v.Text)
	}
	return "/" + v.Buttons[0].Data
}
func TestChatChannelRuleLifecycle(t *testing.T) {
	for _, channel := range []string{"telegram", "discord"} {
		t.Run(channel, func(t *testing.T) {
			f := newSettlementSite(t)
			chatEnvironment(t, channel, false)
			mode := botChannel{Personal: true, Operations: true}
			chatPolicyOn(t, f.Server, channel, mode)
			bindChat(t, f.Server, channel, f.user, botTestUser, false)
			grant := selfGrant{First: 21000, Last: 21002, Limit: 2, Templates: []selfOption{{"tpl", "模板"}}, Destinations: []selfOption{{"dest", "目标"}}}
			settlementCheck(t, f.selfGrantChange(nil, selfCommand{Action: "grant", Account: f.user, Revision: 2, Grant: &grant}))
			send := func(c, expected string) botReply { return chatSend(t, f.Server, channel, botTestUser, c, expected) }
			send("/ops users", "身份")
			send("/hx grants", "固定")
			create := fmt.Sprintf("/hx create first manual %s 21001 #%s tcp inherit", selfHandle(f.user, "t", "tpl"), selfHandle(f.user, "d", "dest"))
			send(create, "只读")
			mode.Writes = true
			chatPolicyOn(t, f.Server, channel, mode)
			send(strings.Replace(create, "inherit", "v2", 1), "不允许")
			ok := chatOK(t, send(create, "21001"))
			chatSend(t, f.Server, channel, "1234", ok, "身份")
			send(ok, "已提交")
			send(ok, "已处理")
			f.ack(t, "ix")
			f.ack(t, "a")
			send("/hx result", "已完成")
			handle := strings.Fields(send("/hx rules", "21001").Text)[0]
			send("/hx stop notmine", "不允许")
			ok = chatOK(t, send("/hx stop "+handle, "停用"))
			mode.Writes = false
			chatPolicyOn(t, f.Server, channel, mode)
			send(ok, "失效")
			cur, e := current(f.db)
			settlementCheck(t, e)
			if len(cur.Catalog.Services) != 1 || cur.Catalog.Services[0].Disabled {
				t.Fatal("revoked change applied")
			}
			admin := func(c, expected string) botReply { return chatSend(t, f.Server, channel, botTestAdmin, c, expected) }
			admin("/ops user buyer@test.example", handle)
			reset := chatOK(t, admin("/ops reset "+f.user+" display", "保留原始"))
			admin(reset, "已更新")
			admin(reset, "已处理")
			send(chatOK(t, send("/hx unlink", "解绑")), "已解绑")
			send("/hx usage", "身份")
		})
	}
}
func TestChatLoginConsentExpirationAndMFA(t *testing.T) {
	for _, channel := range []string{"telegram", "discord"} {
		t.Run(channel, func(t *testing.T) {
			h := accessFixture(t)
			h.stop()
			h.workers.Wait()
			key := chatEnvironment(t, channel, true)
			_ = key
			email := "test@example.net"
			uid := h.customer(t, email)
			h.config.SingleSession = true
			h.save(t)
			me := h.loginCustomer(t, email)
			mode := botChannel{Personal: true, Login: true}
			chatPolicyOn(t, h.Server, channel, mode)
			gen := bindChat(t, h.Server, channel, uid, botTestUser, false)
			send := func(c, expected string) botReply { return chatSend(t, h.Server, channel, botTestUser, c, expected) }
			send("/hx login", "确认绑定")
			request := map[string]any{"channel": channel, "account": uid, "enable": true, "review": identity.Hash(gen), "password": accessPassword}
			me.call(t, "POST /portal/bots/login", accessJSON(request), 200)
			me.call(t, "POST /portal/bots/login", accessJSON(request), 409)
			token := func() string {
				ok := chatOK(t, send("/hx login", "签发"))
				v := send(ok, "一次")
				_, link, ok2 := strings.Cut(v.Text, "#one-time=")
				if !ok2 || strings.Contains(v.Text, "127.0.0.1") {
					t.Fatal("no link")
				}
				return strings.TrimSuffix(link, ">")
			}
			use := func(raw string, want int) {
				h.guest.call(t, "POST /portal/login/once", accessJSON(map[string]string{"token": raw}), want)
			}
			one := token()
			h.mutateProof("bot/"+identity.Hash(one), func(f *portalProof) { f.Expires = 0 })
			use(one, 403)
			two := token()
			use(two, 200)
			use(two, 403)
			me.call(t, "GET /portal/state", "", 401)
			three := token()
			mode.Login = false
			chatPolicyOn(t, h.Server, channel, mode)
			use(three, 403)
			mode.Login = true
			chatPolicyOn(t, h.Server, channel, mode)
			_, e := h.db.Exec("INSERT INTO portal_totp(account,secret,recovery,last_step) VALUES(?,?,?,?)", uid, "JBSWY3DPEHPK3PXP", "", 0)
			settlementCheck(t, e)
			use(token(), 403)
			last := token()
			send(chatOK(t, send("/hx unlink", "解绑")), "已解绑")
			use(last, 403)
		})
	}
}
func chatVoucher(t *testing.T, f *settlementSite, kind string) string {
	t.Helper()
	v := voucherRequest{Key: identity.Random(), Name: "Synthetic", Kind: kind, Amount: 100, Count: 1, Uses: 1, Expires: time.Now().Unix() + 600}
	if kind == "subscription" {
		v.Amount = 0
		v.Plan = f.plan
		v.PlanVersion = 1
		v.Days = 7
	}
	var code string
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		r, e := issueVouchers(tx, v, time.Now().UTC())
		if e != nil {
			return e
		}
		code = r.Codes[0]
		return nil
	}))
	return code
}
func TestChatPrivateRedeemRenewAndDuplicate(t *testing.T) {
	for _, channel := range []string{"telegram", "discord"} {
		t.Run(channel, func(t *testing.T) {
			f := newSettlementSite(t)
			chatEnvironment(t, channel, false)
			mode := botChannel{Personal: true, Writes: true, Operations: true}
			chatPolicyOn(t, f.Server, channel, mode)
			bindChat(t, f.Server, channel, f.user, botTestUser, false)
			send := func(c, expected string) botReply { return chatSend(t, f.Server, channel, botTestUser, c, expected) }
			code := chatVoucher(t, f, "credit")
			pending := send("/hx redeem "+code, "100 分")
			if strings.Contains(pending.Text, code) {
				t.Fatal("credit code disclosed")
			}
			var saved []byte
			settlementCheck(t, f.db.QueryRow("SELECT v FROM kv WHERE k=?", chatKey(chatActor{Account: f.user, Channel: channel})).Scan(&saved))
			if strings.Contains(string(saved), code) {
				t.Fatal("plaintext voucher in approval")
			}
			ok, _ := parseChat(chatOK(t, pending), false)
			results := make(chan botReply, 6)
			var group sync.WaitGroup
			for range 6 {
				group.Go(func() { results <- f.privateCommand(t.Context(), channel, botTestUser, ok) })
			}
			group.Wait()
			successes := 0
			for range 6 {
				if strings.Contains((<-results).Text, "兑换成功") {
					successes++
				}
			}
			if successes != 1 {
				t.Fatal("duplicate or lost redemption", successes)
			}
			f.expect(t, commerceMaxCents-100, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
			code = chatVoucher(t, f, "subscription")
			send(chatOK(t, send("/hx redeem "+code, "7 天")), "套餐兑换已受理")
			f.ack(t, "ix")
			f.ack(t, "a")
			settlementCheck(t, f.commerceReconcile())
			send("/hx result", "已完成")
			admin := func(c, expected string) botReply { return chatSend(t, f.Server, channel, botTestAdmin, c, expected) }
			renew := chatOK(t, admin("/ops renew "+f.user+" "+f.plan, "赠送续期"))
			admin(renew, "已受理")
			admin(renew, "已处理")
			f.ack(t, "a")
			settlementCheck(t, f.commerceReconcile())
			admin("/ops result", "已完成")
			f.expect(t, commerceMaxCents-100, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
			f.expect(t, 2, "SELECT count(*) FROM commerce_orders WHERE account=?", f.user)
		})
	}
}
func TestChatUpdatesPanelAndNode(t *testing.T) {
	for _, channel := range []string{"telegram", "discord"} {
		t.Run(channel, func(t *testing.T) {
			s, _, admin, h := updateFixture(t)
			chatEnvironment(t, channel, false)
			mode := botChannel{Operations: true, Updates: true}
			p := chatPolicyOn(t, s, channel, mode)
			authorize := func(client webClient, token string, revision int64, node string) string {
				raw, _ := client.call(t, "POST /bots/update", requestJSON(t, map[string]any{"password": "testing-credential-2026", "confirm": true, "policy": p.Version, "node": node, "channel": channel, "ticket": token, "current": "v2.2.0", "target": "v2.3.0", "revision": revision}), 200)
				r := accessRead[map[string]any](t, raw)
				return r["command"].(string)
			}
			x := authorize(admin, previewUpgrade(t, admin).Ticket, 0, "")
			chatSend(t, s, channel, botTestUser, x, "身份")
			chatSend(t, s, channel, botTestAdmin, x, "已确认")
			chatSend(t, s, channel, botTestAdmin, x, "未找到")
			b, e := os.ReadFile(filepath.Join(s.options.UpdateBridge, "request.json"))
			settlementCheck(t, e)
			req := accessRead[updatecenter.Request](t, b)
			if req.Target != "v2.3.0" || req.Generation != h.Generation || s.updates.approved.Ticket != req.ID {
				t.Fatal("local handover")
			}
			h.History = []updatecenter.Record{{ID: req.ID, Status: "succeeded"}}
			setTestHost(t, s, h, time.Now())
			chatSend(t, s, channel, botTestAdmin, "/ops receipts", "已完成")
			f := newSettlementSite(t)
			p = chatPolicyOn(t, f.Server, channel, mode)
			st := spec.NodeStatus{ID: "a", Drivers: []string{"native", "maint-v1", "updates-v1"}, Version: "v2.2.0"}
			_, e = f.exchange(f.peers["a"], spec.Report{Status: st})
			settlementCheck(t, e)
			cmd := authorize(testConsole(t, f.Server).login(t), "", 2, "a")
			t.Setenv(botVar(channel, "ADMIN_ALLOW_ACTIONS"), "0")
			chatSend(t, f.Server, channel, botTestAdmin, cmd, "身份")
			t.Setenv(botVar(channel, "ADMIN_ALLOW_ACTIONS"), "1")
			chatSend(t, f.Server, channel, botTestAdmin, cmd, "已确认")
			reply, e := f.exchange(f.peers["a"], spec.Report{Status: st})
			settlementCheck(t, e)
			if reply.Maintenance == nil || reply.Maintenance.Version != "v2.3.0" {
				t.Fatal("node task missing")
			}
			st.Version = "v2.3.0"
			_, e = f.exchange(f.peers["a"], spec.Report{Status: st, Maintenance: &spec.MaintenanceReceipt{ID: reply.Maintenance.ID, Version: st.Version}})
			settlementCheck(t, e)
			chatSend(t, f.Server, channel, botTestAdmin, "/ops receipts", "已完成")
		})
	}
}
func TestChatWireControls(t *testing.T) {
	for _, k := range []string{"telegram", "discord"} {
		t.Run(k, func(t *testing.T) {
			f := newSettlementSite(t)
			signing := chatEnvironment(t, k, false)
			chatPolicyOn(t, f.Server, k, botChannel{Personal: true})
			bindChat(t, f.Server, k, f.user, botTestUser, false)
			api := testConsole(t, f.Server)
			if k == "telegram" {
				if !strings.Contains(tgSend(t, api, 201, "/hx help", 200), "rules") {
					t.Fatal("menu")
				}
				raw := fmt.Sprintf(`{"update_id":202,"callback_query":{"id":"q1","from":{"id":5000000001,"is_bot":false},"chat_instance":"ab","message":{"date":%d,"chat":{"id":5000000001,"type":"private"},"message_id":11,"from":{"is_bot":true}},"data":"hx usage"}}`, time.Now().Unix())
				b, _ := api.call(t, tgHook, raw, 200, tgTestAuth)
				if !strings.Contains(string(b), "用量") {
					t.Fatal("callback missing")
				}
				api.call(t, tgHook, raw, 204, tgTestAuth)
				api.call(t, tgHook, strings.Replace(raw, `"private"`, `"group"`, 1), 204, tgTestAuth)
			} else {
				raw := strings.Replace(discordInput(500, botTestUser, "hx", "help"), "\"code\"", "\"command\"", 1)
				discordExpect(t, api, signing, raw, "rules")
				button := fmt.Sprintf(`{"type":3,"id":"501","application_id":"123456789","context":1,"user":{"id":"%s"},"data":{"component_type":2,"custom_id":"hx usage"}}`, botTestUser)
				discordExpect(t, api, signing, button, "用量")
				discordExpect(t, api, signing, button, "已处理")
				discordExpect(t, api, signing, strings.Replace(button, `"context":1`, `"context":0`, 1), "一对一")
			}
		})
	}
}
func TestChatRecallQueue(t *testing.T) {
	f := newSettlementSite(t)
	for i, k := range []string{"discord", "telegram"} {
		chatEnvironment(t, k, true)
		deleted := 0
		tr := syntheticTicketTransport(func(r *http.Request) (*http.Response, error) {
			reply := `{"ok":true,"result":{"message_id":77}}`
			status := 200
			if k == "discord" {
				reply = `{"id":"765"}`
				if r.Method == "DELETE" {
					deleted++
					status = 204
					reply = ""
				}
			} else if strings.HasSuffix(r.URL.Path, "deleteMessage") {
				deleted++
				reply = `{"ok":true,"result":true}`
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(reply))}, nil
		})
		wait := []int{30, 1200}[i]
		out := f.sendRecallable(context.Background(), tr, k, botTestUser, botReply{Text: "checked summary", erase: wait})
		if !strings.Contains(out.Text, strconv.Itoa(wait)) {
			t.Fatal(out.Text)
		}
		f.flushRecall(t.Context(), tr, time.Now().Add(time.Duration(wait-5)*time.Second))
		if deleted != 0 {
			t.Fatal("early deletion")
		}
		f.flushRecall(t.Context(), tr, time.Now().Add(time.Duration(wait+5)*time.Second))
		if deleted != 1 {
			t.Fatal("missing cleanup")
		}
		var q []recallRecord
		settlementCheck(t, tgLoad(f.db, botRecallKey, &q))
		if len(q) != 0 {
			b, _ := json.Marshal(q)
			t.Fatal("not removed", len(b))
		}
	}
}
