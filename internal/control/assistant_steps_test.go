package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const guidePath = "POST /assistant/steps"

func useGuide(t *testing.T, s *Server) botPolicy {
	t.Helper()
	p := botPolicy{Version: 1, AdminGuide: true, UserGuide: true, Scopes: slices.Clone(guideScopes), MaxCents: 5000}
	settlementCheck(t, persist.Save(s.db, botPolicyKey, p))
	return p
}
func submitGuide(t *testing.T, c webClient, q guideResponse, action, value, stage string) guideResponse {
	t.Helper()
	b, _ := c.call(t, guidePath, accessJSON(guideRequest{ID: q.ID, Revision: q.Revision, Action: action, Text: value, Token: q.Token}), 200)
	out := accessRead[guideResponse](t, b)
	if out.Stage != stage {
		t.Fatalf("expected %s got %s (%s)", stage, out.Stage, out.Field)
	}
	return out
}
func TestAssistantStepsSixWritesAndReplay(t *testing.T) {
	f := newSettlementSite(t)
	admin := testConsole(t, f.Server).login(t)
	useGuide(t, f.Server)
	f.adjust(t, f.user, -2000)
	steps := []string{}
	for _, v := range []int{1, 2, 3, 4, -5, 6} {
		steps = append(steps, fmt.Sprintf("调账 %s %+d 测试调整", f.user, v))
	}
	q := submitGuide(t, admin, guideResponse{}, "begin", strings.Join(steps, "\n"), "review")
	if len(q.Steps) != 6 {
		t.Fatal("not a six-step plan")
	}
	total := int64(commerceMaxCents - 2200)
	for i, v := range []int{1, 2, 3, 4, -5, 6} {
		if i > 0 {
			q = submitGuide(t, admin, q, "next", "", "review")
		}
		body := accessJSON(guideRequest{ID: q.ID, Revision: q.Revision, Action: "confirm", Token: q.Token})
		other := testConsole(t, f.Server).login(t)
		other.call(t, guidePath, body, 409)
		var successes atomic.Int32
		handler := f.Handler()
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				req := httptest.NewRequest("POST", "/api/v2/assistant/steps", strings.NewReader(body))
				req.AddCookie(admin.cookie)
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				if w.Code == 200 {
					successes.Add(1)
				} else if w.Code != 409 {
					t.Errorf("unexpected status %d", w.Code)
				}
			})
		}
		wg.Wait()
		if successes.Load() != 1 {
			t.Fatal("duplicate execution", i, successes.Load())
		}
		total += int64(v)
		f.expect(t, total, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
		label := "ready"
		if i == 5 {
			label = "completed"
		}
		q = submitGuide(t, admin, q, "status", "", label)
		if q.Receipts[i] != "已完成" {
			t.Fatal(q.Receipts)
		}
	}
	f.expect(t, 7, "SELECT count(*) FROM commerce_ledger WHERE account=? AND kind='adjust'", f.user)
}
func TestAssistantStepsClarifyRenewAndCheckScope(t *testing.T) {
	f := newSettlementSite(t)
	f.adjust(t, f.user, -3000)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	c := testConsole(t, f.Server)
	admin := c.login(t)
	admin.call(t, guidePath, `{"action":"status"}`, 403)
	p := useGuide(t, f.Server)
	q := submitGuide(t, admin, guideResponse{}, "begin", "给测试账号调账并续期", "asking")
	if q.Field != "account" || len(q.Options) != 2 {
		t.Fatal(q.Field)
	}
	i := slices.IndexFunc(q.Options, func(v guideOption) bool { return v.Value == f.user })
	q = submitGuide(t, admin, q, "choice", strconv.Itoa(i), "asking")
	if q.Field != "cents" {
		t.Fatal(q.Field)
	}
	q = submitGuide(t, admin, q, "answer", "+100", "asking")
	if q.Field != "reason" {
		t.Fatal(q.Field)
	}
	q = submitGuide(t, admin, q, "answer", "工单补偿", "review")
	body := func(v guideResponse) string {
		return accessJSON(guideRequest{Action: "confirm", ID: v.ID, Token: v.Token, Revision: v.Revision})
	}
	f.adjust(t, f.user, 99)
	admin.call(t, guidePath, body(q), 409)
	q = submitGuide(t, admin, q, "resume", "", "review")
	q = submitGuide(t, admin, q, "confirm", "", "ready")
	f.expect(t, commerceMaxCents-4001, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	q = submitGuide(t, admin, q, "next", "", "asking")
	if q.Field != "subscription" || len(q.Options) != 1 || q.Options[0].Value != f.plan {
		t.Fatal("bad account carry")
	}
	q = submitGuide(t, admin, q, "choice", "0", "review")
	q = submitGuide(t, admin, q, "confirm", "", "waiting")
	admin.call(t, guidePath, body(q), 409)
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	submitGuide(t, admin, q, "status", "", "completed")
	q = submitGuide(t, admin, guideResponse{}, "begin", "调账 "+f.user+" +5 原因", "review")
	p.Scopes = []string{"ledger"}
	p.Version++
	settlementCheck(t, persist.Save(f.db, botPolicyKey, p))
	admin.call(t, guidePath, body(q), 403)
	admin.call(t, guidePath, `{"action":"begin","text":"更新面板"}`, 409)
	submitGuide(t, admin, q, "cancel", "", "canceled")
	for _, x := range []string{"换IP", "更新面板", "支付订单", "停止主机", "清除记录", "/ops update x", "drop table", "导出私钥"} {
		admin.call(t, guidePath, accessJSON(guideRequest{Action: "begin", Text: x}), 422)
	}
}
func TestAssistantStepsOperations(t *testing.T) {
	f := newSettlementSite(t)
	c := testConsole(t, f.Server).login(t)
	useGuide(t, f.Server)
	commands := []string{"grant " + f.user + " " + f.plan, "revoke " + f.user + " " + f.plan, "unlist " + f.plan, "publish " + f.plan,
		"registration on", "tickets on", "announce 计划通知 仅供隔离测试", "withdraw-notice", "ledger " + f.user, "disable-user " + f.user, "enable-user " + f.user}
	q := submitGuide(t, c, guideResponse{}, "begin", strings.Join(commands, "；"), "review")
	for i, op := range commands {
		if i > 0 {
			if op == "withdraw-notice" {
				q = submitGuide(t, c, q, "next", "", "asking")
				q = submitGuide(t, c, q, "choice", "0", "review")
			} else {
				q = submitGuide(t, c, q, "next", "", "review")
			}
		}
		label := "ready"
		if i == len(commands)-1 {
			label = "completed"
		}
		q = submitGuide(t, c, q, "confirm", "", label)
	}
	f.expect(t, 1, "SELECT enabled FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 0, "SELECT count(*) FROM commerce_grants WHERE account=? AND plan=?", f.user, f.plan)
}
func TestAssistantStepsNetworkScopeAndVersions(t *testing.T) {
	f := newStaffSite(t)
	useGuide(t, f.Server)
	c := f.admin
	q := submitGuide(t, c, guideResponse{}, "begin", "启用线路 #edge；停用线路 #edge", "review")
	q = submitGuide(t, c, q, "confirm", "", "waiting")
	f.ack(t)
	q = submitGuide(t, c, q, "next", "", "review")
	q = submitGuide(t, c, q, "confirm", "", "waiting")
	f.ack(t)
	submitGuide(t, c, q, "status", "", "completed")
	c.call(t, guidePath, accessJSON(guideRequest{Action: "begin", Text: "启用线路 #managed"}), 403)
	currentState, e := current(f.db)
	settlementCheck(t, e)
	cat := currentState.Catalog
	cat.Nodes = append(cat.Nodes, spec.Node{ID: "b", Address: "172.18.1.3"}, spec.Node{ID: "c", Address: "172.18.1.4"})
	cat.EntryGroups = []spec.EntryGroup{{ID: "g", Name: "set", Nodes: []string{"a"}}}
	cat.Templates = append(cat.Templates, spec.Template{ID: "route", Name: "chain", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"b", "c"}}}})
	submit(t, f.Server, cat, currentState.Revision)
	batch := "host b Singapore;template route Transit;template-meter route on;group in/g Group;add-member in/g b;remove-member in/g b;chain route a c,b;host-rate b 100 200"
	q = submitGuide(t, c, guideResponse{}, "begin", batch, "review")
	for i := range 8 {
		if i > 0 {
			q = submitGuide(t, c, q, "next", "", "review")
		}
		state := "ready"
		if i == 7 {
			state = "completed"
		}
		q = submitGuide(t, c, q, "confirm", "", state)
	}
	st, e := current(f.db)
	settlementCheck(t, e)
	if st.Catalog.EntryGroups[0].Name != "Group" || st.Catalog.Nodes[2].UpMbps != 100 || !slices.Equal(st.Catalog.Templates[1].Paths[0].Hops, []string{"c", "b"}) {
		t.Fatal("network steps not applied")
	}
}
func TestAssistantStepsExpiryAndRestart(t *testing.T) {
	dir := t.TempDir()
	opts := Options{DataDir: dir, Profile: "full", Password: "testing-credential-2026"}
	open := func() *Server { v, e := Open(opts); settlementCheck(t, e); return v }
	s := open()
	useGuide(t, s)
	c := testConsole(t, s).login(t)
	q := submitGuide(t, c, guideResponse{}, "begin", "registration on;tickets on", "review")
	q = submitGuide(t, c, q, "confirm", "", "ready")
	q = submitGuide(t, c, q, "next", "", "review")
	s.Close()
	s = open()
	defer s.Close()
	c = testConsole(t, s).login(t)
	c.call(t, guidePath, accessJSON(guideRequest{Action: "confirm", Token: q.Token, ID: q.ID, Revision: q.Revision}), 409)
	q = submitGuide(t, c, q, "resume", "", "review")
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		a := chatActor{Admin: true, Channel: "web", Subject: "admin", Security: identity.Hash(string(s.auth.PasswordHash))}
		st, e := s.readSequence(tx, a)
		if e != nil {
			return e
		}
		st.Expires = time.Now().Unix() - 1
		return s.saveSequence(tx, a, &st)
	}))
	c.call(t, guidePath, accessJSON(guideRequest{Action: "confirm", Token: q.Token, ID: q.ID, Revision: q.Revision}), 409)
	submitGuide(t, c, q, "cancel", "", "canceled")
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		cfg, e := commerceConfig(tx)
		if !cfg.Registration || cfg.Tickets {
			t.Fatal("partial commit lost")
		}
		return e
	}))
}
func TestAssistantStepsPrivateActors(t *testing.T) {
	for _, k := range []string{"telegram", "discord"} {
		t.Run(k, func(t *testing.T) {
			f := newSettlementSite(t)
			chatEnvironment(t, k, false)
			useGuide(t, f.Server)
			chatPolicyOn(t, f.Server, k, botChannel{Personal: true, Writes: true, Guide: true, Operations: true})
			bindChat(t, f.Server, k, f.user, botTestUser, false)
			grant := selfGrant{First: 21000, Last: 21002, Limit: 2, Templates: []selfOption{{"tpl", "模板"}}, Destinations: []selfOption{{"dest", "目标"}}}
			settlementCheck(t, f.selfGrantChange(nil, selfCommand{Action: "grant", Account: f.user, Revision: 2, Grant: &grant}))
			msg := chatSend(t, f.Server, k, botTestUser, "/ai 创建规则", "名称")
			for _, answer := range []string{"test", "choice", "choice", "21000", "choice", "choice", "choice"} {
				var cmd string
				if answer == "choice" {
					cmd = msg.Buttons[0].Data
				} else {
					_, token, ok := strings.Cut(msg.Text, " answer ")
					if !ok {
						t.Fatal("no challenge")
					}
					cmd = "ai answer " + strings.Fields(token)[0] + " " + answer
				}
				msg = chatSend(t, f.Server, k, botTestUser, "/"+cmd, "步骤")
			}
			if !strings.Contains(msg.Text, "确认只执行") {
				t.Fatal("not ready")
			}
			data := msg.Buttons[0].Data
			if _, ok := parseChat(data, true); !ok {
				t.Fatal("invalid control")
			}
			chatSend(t, f.Server, k, botTestUser, "/"+data, "等待")
			f.ack(t, "ix")
			f.ack(t, "a")
			chatSend(t, f.Server, k, botTestUser, "/ai resume", "全部步骤已完成")
			chatSend(t, f.Server, k, botTestUser, "/ai 调账 "+f.user+" +100 test", "核对")
			msg = chatSend(t, f.Server, k, botTestAdmin, "/ops ai 调账 "+f.user+" +10 reason;ledger "+f.user, "确认只执行")
			for _, b := range msg.Buttons {
				if _, ok := parseChat(b.Data, true); !ok {
					t.Fatal("missing callback support")
				}
			}
			chatSend(t, f.Server, k, botTestAdmin, "/"+msg.Buttons[0].Data, "本步已完成")
			f.expect(t, commerceMaxCents-190, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
		})
	}
}
func TestAssistantStepsProviderIsolated(t *testing.T) {
	f := newSettlementSite(t)
	useGuide(t, f.Server)
	calls := atomic.Int32{}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var payload struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if json.Unmarshal(b, &payload) != nil || len(payload.Messages) != 2 || strings.Contains(string(b), f.user) || strings.Contains(string(b), "009") || strings.Contains(string(b), "private-customer") {
			t.Error("sensitive payload")
		}
		calls.Add(1)
		io.WriteString(w, `{"choices":[{"message":{"content":"停用线路 #edge，调账 +3000"}}]}`)
	}))
	defer provider.Close()
	t.Setenv("HOPAXIS_AI_ENDPOINT", provider.URL+"/chat/completions")
	t.Setenv("HOPAXIS_AI_MODEL", "local")
	c := testConsole(t, f.Server).login(t)
	body, _ := c.call(t, "GET /assistant/config", "", 200)
	binding := accessRead[map[string]any](t, body)["binding"].(string)
	c.call(t, "POST /assistant/config", accessJSON(map[string]any{"enabled": true, "binding": binding}), 200)
	q := submitGuide(t, c, guideResponse{}, "begin", "adjust "+f.user+" +009 private-customer", "review")
	c.call(t, "POST /assistant/steps/advice", accessJSON(map[string]any{"binding": binding, "confirm": true, "revision": q.Revision, "id": q.ID}), 200)
	if calls.Load() != 1 {
		t.Fatal("missing model request")
	}
	f.expect(t, commerceMaxCents-200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	submitGuide(t, c, q, "confirm", "", "completed")
	f.expect(t, commerceMaxCents-191, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
}
