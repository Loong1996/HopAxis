package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAssistantProfileDiscoveryAndSwitch(t *testing.T) {
	var calls atomic.Int64
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+assistantTestKey || r.Header.Get("Cookie") != "" {
			t.Error("credentials")
		}
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			fmt.Fprintf(w, `{"data":[{"id":"b"},{"id":"a"},{"id":"a"},{"id":"<tag>"},{"id":%q},{"id":%q}]}`, assistantTestKey, assistantTestToken)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		assistantCheckPublic(t, raw)
		if !strings.Contains(string(raw), `"temperature":0.75`) || !strings.Contains(string(raw), `"max_tokens":245`) || !strings.Contains(string(raw), `"model":"a"`) {
			t.Errorf("parameters %s", raw)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"只读"}}]}`)
	}))
	defer mock.Close()
	t.Setenv("HOPAXIS_AI_PROFILES", fmt.Sprintf(`[{"id":"LOCAL","endpoint":"%s/v1/chat/completions","model":"b"},{"id":"SECOND","preset":"deepseek","model":"example"}]`, mock.URL))
	t.Setenv("HOPAXIS_AI_KEY_LOCAL", assistantTestKey)
	t.Setenv("HOPAXIS_AI_ENDPOINT", "")
	t.Setenv("HOPAXIS_MCP_TOKEN", assistantTestToken)
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	host := strings.TrimPrefix(mock.URL, "http://")
	read := func() string {
		raw, _ := admin.call(t, "GET /assistant/config", "", 200)
		assistantCheckPublic(t, raw)
		var c struct {
			Providers []assistant.Profile
			Binding   string
		}
		if json.Unmarshal(raw, &c) != nil || len(c.Providers) != 2 {
			t.Fatal(string(raw))
		}
		return c.Binding
	}
	if read() != "" {
		t.Fatal("implicit provider")
	}
	list := fmt.Sprintf(`{"id":"LOCAL","host":%q,"confirm":true}`, host)
	guest.call(t, "POST /assistant/models", list, 401)
	admin.call(t, "POST /assistant/models", strings.Replace(list, host, "wrong", 1), 409)
	raw, _ := admin.call(t, "POST /assistant/models", list, 200)
	if strings.TrimSpace(string(raw)) != `{"models":["a","b"]}` {
		t.Fatal(string(raw))
	}
	cfg := fmt.Sprintf(`{"id":"LOCAL","host":%q,"version":0,"temperature":0.75,"max_tokens":245,"model":"a","confirm":true}`, host)
	admin.call(t, "POST /assistant/providers", strings.Replace(cfg, "0.75", "3", 1), 422)
	save := func(payload string) {
		t.Helper()
		preview, _ := admin.call(t, "POST /assistant/providers", strings.Replace(payload, `"confirm":true`, `"confirm":false`, 1), 200)
		var response struct{ Ticket string }
		settlementCheck(t, json.Unmarshal(preview, &response))
		approved := strings.TrimSuffix(payload, "}") + fmt.Sprintf(`,"ticket":%q}`, response.Ticket)
		admin.call(t, "POST /assistant/providers", approved, 200)
		admin.call(t, "POST /assistant/providers", approved, 409)
	}
	admin.call(t, "POST /assistant/providers", cfg, 409)
	save(cfg)
	admin.call(t, "POST /assistant/providers", cfg, 409)
	binding := read()
	admin.call(t, "POST /assistant/chat", `{"analyze":true,"question":"节点"}`, 409)
	admin.call(t, "POST /assistant/config", fmt.Sprintf(`{"enabled":true,"binding":%q}`, binding), 200)
	raw, _ = admin.call(t, "POST /assistant/chat", fmt.Sprintf(`{"analyze":true,"question":"节点 UNTRUSTED","binding":%q}`, binding), 200)
	if calls.Load() != 2 || !strings.Contains(string(raw), "只读") {
		t.Fatal(string(raw))
	}
	save(strings.Replace(strings.Replace(cfg, `"version":0`, `"version":1`, 1), "0.75", "0.2", 1))
	if read() == binding {
		t.Fatal("stale binding")
	}
	admin.call(t, "POST /assistant/chat", `{"analyze":true,"question":"节点"}`, 409)
}

func issueAssistantClient(t *testing.T, admin webClient, owner string, tools []string) (mcpCard, string) {
	t.Helper()
	req := mcpRequest{Action: "create", Owner: owner, Name: "本地客户端", Days: 7, Tools: tools}
	raw, _ := admin.call(t, "POST /assistant/clients", accessJSON(req), 200)
	var reply struct {
		Client        mcpCard
		Ticket, Token string
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Ticket == "" || reply.Token != "" {
		t.Fatal("preview")
	}
	req.Ticket = reply.Ticket
	body := accessJSON(req)
	admin.call(t, "POST /assistant/clients", strings.Replace(body, "本地客户端", "另一个客户端", 1), 409)
	raw, _ = admin.call(t, "POST /assistant/clients", body, 200)
	if json.Unmarshal(raw, &reply) != nil || reply.Client.ID == "" || !strings.HasPrefix(reply.Token, assistant.ClientPrefix) {
		t.Fatal("issuance")
	}
	admin.call(t, "POST /assistant/clients", body, 409)
	raw, _ = admin.call(t, "GET /assistant/clients", "", 200)
	if strings.Contains(string(raw), reply.Token) || !strings.Contains(string(raw), reply.Client.ID) {
		t.Fatal("unsafe listing")
	}
	return reply.Client, reply.Token
}

func mcpCallFor(t *testing.T, c webClient, tool, args string, want ...string) string {
	t.Helper()
	raw, _ := c.call(t, "POST /mcp", fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"hopaxis_%s","arguments":%s}}`, tool, args), 200)
	assistantCheckPublic(t, raw)
	for _, v := range want {
		if !strings.Contains(string(raw), v) {
			t.Fatalf("%s expected %s in %s", tool, v, raw)
		}
	}
	return string(raw)
}

func TestAssistantClientRevocationScope(t *testing.T) {
	t.Setenv("HOPAXIS_MCP_TOKEN", "")
	f := newStaffSite(t)
	f.admin.call(t, "POST /staff", opCreate, 200)
	f.admin.call(t, "POST /assistant/config", `{"mcp_tools":["hopaxis_rules","hopaxis_accounts"]}`, 200)
	f.admin.call(t, "POST /assistant/clients", accessJSON(mcpRequest{Action: "create", Name: "test", Owner: "alice", Tools: []string{"hopaxis_accounts"}, Days: 1}), 403)
	card, key := issueAssistantClient(t, f.admin, "alice", []string{"hopaxis_rules"})
	_, second := issueAssistantClient(t, f.admin, "alice", []string{"hopaxis_rules"})
	c := f.guest
	c.token = key
	c.call(t, "GET /assistant/clients", "", 401)
	raw := mcpCallFor(t, c, "rules", "{}", `"total":2`, "edge", "conflict")
	for _, bad := range []string{"other", "private.test", "direct", "managed"} {
		if strings.Contains(raw, bad) {
			t.Fatal(raw)
		}
	}
	mcpCallFor(t, c, "rules", `{"id":"other"}`, `"total":0`)
	mcpCallFor(t, c, "accounts", "{}", "-32602")
	f.admin.call(t, "POST /assistant/config", `{"mcp_tools":[]}`, 200)
	mcpCallFor(t, c, "rules", "{}", "-32602")
	f.admin.call(t, "POST /assistant/config", `{"mcp_tools":["hopaxis_rules"]}`, 200)
	req := mcpRequest{Action: "revoke", ID: card.ID}
	reply, _ := f.admin.call(t, "POST /assistant/clients", accessJSON(req), 200)
	var preview struct{ Ticket string }
	settlementCheck(t, json.Unmarshal(reply, &preview))
	req.Ticket = preview.Ticket
	f.admin.call(t, "POST /assistant/clients", accessJSON(req), 200)
	c.call(t, "POST /mcp", "{}", 401)
	c.token = second
	mcpCallFor(t, c, "rules", "{}", "edge")
	f.admin.call(t, "POST /staff/alice/grant", `{"version":1,"role":"observer"}`, 200)
	c.call(t, "POST /mcp", "{}", 401)
	_, c.token = issueAssistantClient(t, f.admin, "alice", []string{"hopaxis_rules"})
	f.admin.call(t, "POST /staff/alice/disable", `{"version":2}`, 200)
	c.call(t, "POST /mcp", "{}", 401)
}

func TestAssistantClientDetails(t *testing.T) {
	t.Setenv("HOPAXIS_MCP_TOKEN", assistantTestToken)
	t.Setenv("HOPAXIS_AI_API_KEY", "")
	f := newSettlementSite(t)
	c := testConsole(t, f.Server)
	admin := c.login(t)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	cur, e := current(f.db)
	settlementCheck(t, e)
	sid := cur.Catalog.Services[0].ID
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		return saveBatch(tx, "a", spec.Batch{ID: "assistusage", Usage: []spec.Usage{{Day: time.Now().UTC().Format(time.DateOnly), NodeID: "a", Role: "entry", ServiceID: sid, ListenerID: "sample", RX: 9007199254740993, TX: 11, Incomplete: true}}})
	}))
	names := []string{"hopaxis_rules", "hopaxis_accounts", "hopaxis_account_stats", "hopaxis_hosts", "hopaxis_checkup", "hopaxis_usage_rank", "hopaxis_tunnels", "hopaxis_subscriptions"}
	admin.call(t, "POST /assistant/config", accessJSON(map[string]any{"mcp_tools": names}), 200)
	c.token = assistantTestToken
	mcpCallFor(t, c, "accounts", "{}", "-32602")
	_, c.token = issueAssistantClient(t, admin, "admin", names)
	raw := mcpCallFor(t, c, "accounts", `{"search":"buyer@test.example"}`, f.user, `"total":1`)
	if strings.Contains(raw, "@") || strings.Contains(raw, f.sponsor) {
		t.Fatal(raw)
	}
	mcpCallFor(t, c, "account_stats", "{}", `"accounts":2`, `"active_subscriptions":1`)
	mcpCallFor(t, c, "usage_rank", `{"period":"today","group":"account"}`, f.user, `"bytes":"9007199254741004"`, `"incomplete":true`)
	mcpCallFor(t, c, "subscriptions", `{"active":true}`, f.user, f.plan, sid)
	mcpCallFor(t, c, "rules", `{"node":"ix"}`, sid)
	mcpCallFor(t, c, "hosts", `{"limit":1}`, `"total":2`)
	mcpCallFor(t, c, "tunnels", `{"search":"priv"}`, `"rules":1`)
	mcpCallFor(t, c, "checkup", "{}", sid, `"unplanned":false`)
	for _, a := range []string{`{"limit":101}`, `{"account":"x"}`, `{"id":null}`, `{"command":"run"}`} {
		mcpCallFor(t, c, "rules", a, "-32602")
	}
	store, e := readMCP(f.db)
	settlementCheck(t, e)
	if store.Clients[0].Hash == c.token {
		t.Fatal("stored token")
	}
	store.Clients[0].Card.Expires = time.Now().Unix()
	settlementCheck(t, persist.Save(f.db, assistantClientKey, store))
	c.call(t, "POST /mcp", "{}", 401)
}

func TestAssistantProductsAndRecovery(t *testing.T) {
	f := newSettlementSite(t)
	admin := testConsole(t, f.Server).login(t)
	p := useGuide(t, f.Server)
	for _, kind := range []string{"create-group", "create-template", "create-plan", "meter-policy", "resource-grant", "resource-revoke", "meter-grant", "meter-stop", "plan-price"} {
		op, ok := assistant.OperationFor(kind)
		if !ok || f.guideAllowed(chatActor{Channel: "telegram", Admin: true}, p, op) || f.guideAllowed(chatActor{Channel: "portal"}, p, op) {
			t.Fatalf("channel scope %s", kind)
		}
	}
	q := submitGuide(t, admin, guideResponse{}, "begin", "创建分组 测试 in a,ix；创建模板 本地 a tcp 192.0.2.0/24 on；创建套餐 体验 tpl dest 14 300 5", "review")
	for i := range 3 {
		if i > 0 {
			q = submitGuide(t, admin, q, "next", "", "review")
		}
		if q.Summary == "" {
			t.Fatal("missing preview")
		}
		q = submitGuide(t, admin, q, "status", "", "review")
		if q.Token != "" {
			t.Fatal("status issued confirmation")
		}
		q = submitGuide(t, admin, q, "resume", "", "review")
		next := "ready"
		if i == 2 {
			next = "completed"
		}
		q = submitGuide(t, admin, q, "confirm", "", next)
	}
	cur, e := current(f.db)
	settlementCheck(t, e)
	if len(cur.Catalog.EntryGroups) != 1 || len(cur.Catalog.Templates) != 2 || !cur.Catalog.Templates[1].Meter {
		t.Fatal("catalog changes")
	}
	id := strings.TrimPrefix(q.Receipts[2], "已创建套餐 #")
	for _, msg := range []string{"修改套餐价格 " + id + " 490", "授权自助资源 " + f.user + " tpl dest 21000 21002 2 " + time.Now().Add(48*time.Hour).Format(time.RFC3339), "收回自助资源 " + f.user} {
		q = submitGuide(t, admin, q, "begin", msg, "review")
		q = submitGuide(t, admin, q, "confirm", "", "completed")
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		plan, e := salePlan(tx, id)
		if e != nil {
			return e
		}
		if plan.Public || plan.Price != 490 || plan.Days != 14 {
			t.Fatal("offer or price")
		}
		return nil
	}))
	rec, e := selfLoad(f.db, f.user)
	settlementCheck(t, e)
	if rec.Grant.Enabled || rec.Grant.Limit != 2 {
		t.Fatal("resource grant state")
	}
}
func TestAssistantLinkedOwnerAndRevoke(t *testing.T) {
	f := newInventorySite(t)
	useGuide(t, f.Server)
	q := submitGuide(t, f.admin, guideResponse{}, "begin", "授权自助资源 "+f.user+" tpl dest 21000 21002 2 "+time.Now().Add(12*time.Hour).Format(time.RFC3339), "review")
	submitGuide(t, f.admin, q, "confirm", "", "completed")
	cmd := selfCommandAt(t, f, "create")
	cmd.Name = "客户规则"
	cmd.Template = selfHandle(f.user, "t", "tpl")
	cmd.Destination = selfHandle(f.user, "d", "dest")
	cmd.Source = "manual"
	cmd.Port = 21000
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
	f.ack(t, "ix")
	f.ack(t, "a")
	cur, e := current(f.db)
	settlementCheck(t, e)
	id := cur.Catalog.Services[0].ID
	users := map[string]staffAccount{}
	for name, uid := range map[string]string{"linked": f.user, "second": f.sponsor} {
		_, generation, e := portalSecurity(f.db, uid)
		settlementCheck(t, e)
		users[name] = staffAccount{CustomerGeneration: generation, Profile: staffProfile{Customer: uid, Username: name, Role: "observer", Version: 1, MFA: true, Permissions: staffRoles["observer"]}, Hash: []byte("test"), Secret: "mock"}
	}
	settlementCheck(t, persist.Save(f.db, staffKey, users))
	tools := []string{"hopaxis_rules", "hopaxis_usage_rank"}
	f.admin.call(t, "POST /assistant/config", accessJSON(map[string]any{"mcp_tools": tools}), 200)
	first := testConsole(t, f.Server)
	_, first.token = issueAssistantClient(t, f.admin, "linked", tools)
	mcpCallFor(t, first, "rules", "{}", id, `"total":1`)
	other := first
	_, other.token = issueAssistantClient(t, f.admin, "second", tools)
	mcpCallFor(t, other, "rules", "{}", `"total":0`)
	mcpCallFor(t, other, "usage_rank", fmt.Sprintf(`{"account":%q}`, f.user), "-32603")
	q = submitGuide(t, f.admin, q, "begin", "收回自助资源 "+f.user, "review")
	q = submitGuide(t, f.admin, q, "confirm", "", "waiting")
	f.ack(t, "a")
	f.ack(t, "ix")
	submitGuide(t, f.admin, q, "status", "", "completed")
	cur, rec := selfCurrent(t, f)
	if rec.Grant.Enabled || !cur.Catalog.Services[0].Disabled {
		t.Fatal("revocation failed")
	}
	mcpCallFor(t, first, "rules", "{}", `"total":0`)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return bumpSecurity(tx, f.user) }))
	first.call(t, "POST /mcp", "{}", 401)
	mcpCallFor(t, other, "rules", "{}", `"total":0`)
}

func TestAssistantMeteringGuide(t *testing.T) {
	f := newMeteredStockSite(t)
	useGuide(t, f.Server)
	q := submitGuide(t, f.admin, guideResponse{}, "begin", "调整按量计费 metered-tpl 3 2 on", "review")
	q = submitGuide(t, f.admin, q, "confirm", "", "completed")
	f.stock(t, 0, 0, 0, 3)
	q = submitGuide(t, f.admin, q, "begin", "授权按量线路 "+f.user+" line-a 250 1000", "review")
	q = submitGuide(t, f.admin, q, "confirm", "", "waiting")
	finishMeteredChange(t, f.settlementSite)
	q = submitGuide(t, f.admin, q, "status", "", "completed")
	list, e := meteredLoad(f.db)
	settlementCheck(t, e)
	if len(list) != 1 || !list[0].Double || list[0].Rate.PriceMilli != 250 {
		t.Fatal("metered rate")
	}
	q = submitGuide(t, f.admin, q, "begin", "停止按量授权 "+f.user+" "+list[0].ID, "review")
	submitGuide(t, f.admin, q, "confirm", "", "completed")
	list, e = meteredLoad(f.db)
	settlementCheck(t, e)
	if !list[0].Stop {
		t.Fatal("stop request not recorded")
	}
}
