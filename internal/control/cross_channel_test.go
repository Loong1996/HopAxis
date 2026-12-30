package control

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The map, batch editor and normal console share the catalog apply route.
// Competing plugin, staff and assistant approvals must be independently bound.
func TestCrossChannelAdminApply(t *testing.T) {
	f := newStaffSite(t)
	useGuide(t, f.Server)
	f.admin.call(t, "POST /staff", opCreate, 200)
	op := loginStaff(t, f.guest, staffCredentials)
	staff := staffConfirmBody(t, op, opStart)
	var pkg plugins.Package
	for _, p := range plugins.Market() {
		if m, _ := p.Verify(); m.ID == "service-operations" {
			pkg = p
		}
	}
	target := pluginTarget{"service-operations", pkg.Source, pkg.SHA256}
	f.admin.call(t, "POST /plugins/sources", accessJSON(pkg), 200)
	f.admin.call(t, "POST /plugins/manage", accessJSON(pluginChange{ID: target.ID, Source: target.Source, SHA256: target.SHA256, Operation: "install"}), 200)
	bind := func(id string) pluginBinding {
		b, _ := f.admin.call(t, "POST /plugins/permissions", accessJSON(target), 200)
		return pluginBinding{target, pluginScope{plugins.ServiceResume, "a", id}, accessRead[pluginPermissions](t, b).Revision}
	}
	yes := true
	f.admin.call(t, "POST /plugins/permissions/change", accessJSON(pluginConsent{bind("managed"), &yes, true}), 403)
	f.admin.call(t, "POST /plugins/permissions/change", accessJSON(pluginConsent{bind("edge"), &yes, true}), 200)
	b, _ := f.admin.call(t, "POST /plugins/operations/preview", accessJSON(bind("edge")), 200)
	plugin := pluginRun{accessRead[pluginOperationReview](t, b).Review, true}
	op.call(t, "POST /plugins/operations/apply", accessJSON(plugin), 403)
	guide := submitGuide(t, f.admin, guideResponse{}, "begin", "启用线路 #edge", "review")
	confirm := guideRequest{Action: "confirm", ID: guide.ID, Revision: guide.Revision, Token: guide.Token}
	op.call(t, guidePath, accessJSON(confirm), 403)
	cur, e := current(f.db)
	settlementCheck(t, e)
	if cur.Catalog.Services[0].ID != "edge" {
		t.Fatal("fixture")
	}
	cur.Catalog.Services[0].Disabled = false
	preview := func() string {
		v, _ := f.admin.call(t, "POST /plans", accessJSON(map[string]any{"revision": cur.Revision, "catalog": cur.Catalog}), 200)
		return "/plans/" + accessRead[spec.Preview](t, v).ID + "/apply"
	}
	type request struct {
		label, path, body string
		actor             webClient
	}
	drafts := []request{
		{"map", preview(), "{}", f.admin},
		{"batch", preview(), "{}", f.admin},
		{"plugin", "/plugins/operations/apply", accessJSON(plugin), f.admin},
		{"assistant", "/assistant/steps", accessJSON(confirm), f.admin},
		{"operator", "/staff/me/operations/apply", staff, op},
	}
	handler := f.Handler()
	results := make([]int, len(drafts))
	gate := make(chan struct{})
	var parallel sync.WaitGroup
	for i, v := range drafts {
		parallel.Go(func() {
			r := httptest.NewRequest(http.MethodPost, "https://localhost/api/v2"+v.path, strings.NewReader(v.body))
			r.Header.Set("Content-Type", "application/json")
			r.AddCookie(v.actor.cookie)
			w := httptest.NewRecorder()
			<-gate
			handler.ServeHTTP(w, r)
			results[i] = w.Code
		})
	}
	close(gate)
	parallel.Wait()
	wins := 0
	for i, status := range results {
		switch status {
		case 200:
			wins++
		case 409:
		default:
			t.Fatalf("unexpected %s status %d", drafts[i].label, status)
		}
	}
	if wins != 1 {
		t.Fatal("cross-channel duplicate", results)
	}
	f.ack(t)
	for i, v := range drafts {
		if results[i] == 409 {
			v.actor.call(t, "POST "+v.path, v.body, 409)
		}
	}
	final, e := current(f.db)
	settlementCheck(t, e)
	if final.Revision != cur.Revision+1 || final.Catalog.Services[0].Disabled || final.Catalog.Services[0].Port != 22002 || final.Catalog.Services[0].Limits.MaxIPs != 2 || !final.Catalog.Services[6].Disabled {
		t.Fatal("wrong winning operation or altered unrelated service")
	}
	t.Logf("map, batch, controlled plugin, assistant and staff operator %v, revision %d, four stale retries denied", results, final.Revision)
}

func TestCrossChannelPersonalWrite(t *testing.T) {
	f := selfBatchSite(t)
	chatEnvironment(t, "telegram", false)
	useGuide(t, f.Server)
	chatPolicyOn(t, f.Server, "telegram", botChannel{Personal: true, Writes: true, Guide: true})
	bindChat(t, f.Server, "telegram", f.user, botTestUser, false)
	id := productCreate(t, f, manualSelfSource, 21000)
	ref := ruleHandle(f.user, id)
	send := func(action, expect string) botReply {
		return chatSend(t, f.Server, "telegram", botTestUser, action, expect)
	}
	bot := chatOK(t, send("/hx stop "+ref, "停用"))
	question := send("/ai stop "+ref, "确认只执行")
	button := "/" + question.Buttons[0].Data
	batch := selfCommandAt(t, f, "batch")
	batch.Batch = &selfBatch{Version: 1, Rows: []selfBatchRow{selfBatchItem(t, 1, map[string]any{"action": "stop", "id": id})}}
	batch.Preview = true
	preview := selfBatchCall(t, f.alice, batch, 200)
	if preview.Accepted != 1 || preview.Ticket == "" {
		t.Fatal("preview", preview)
	}
	batch.Preview = false
	batch.Batch.Ticket = preview.Ticket
	cmd := selfCommandAt(t, f, "update")
	cmd.ID = id
	cmd.Template = selfHandle(f.user, "t", "tpl")
	cmd.Name = "changed"
	cmd.Source = "manual"
	cmd.DestinationMode = "custom"
	cmd.TargetHost = "45.244.171.3"
	cmd.TargetPort = 8443
	cmd.Protocol = "tcp"
	cmd.Proxy = "v2"
	cmd.Port = 21000
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
	productAck(t, f)
	selfBatchCall(t, f.alice, batch, 409)
	for _, token := range []string{bot, button} {
		in, ok := parseChat(token, false)
		if !ok {
			t.Fatal("invalid test confirmation")
		}
		answer := f.privateCommand(t.Context(), "telegram", botTestUser, in)
		if !(strings.Contains(answer.Text, "变化") || strings.Contains(answer.Text, "失效")) {
			t.Fatalf("stale approval accepted: %s", answer.Text)
		}
	}
	cur, rec := selfCurrent(t, f)
	v := cur.Catalog.Services[0]
	if !rec.Owned[id] || v.Port != 21000 || v.Disabled || v.Target != "45.244.171.3:8443" || v.Self == nil || v.Self.Proxy != "v2" {
		t.Fatal("lost ownership, target or policy")
	}
	bad := cur.Catalog
	bad.Services[0].Target = "45.244.171.4:443"
	if _, e := f.preview("admin", cur.Revision, bad, nil); e == nil {
		t.Fatal("ordinary map edit overwrote customer-owned service")
	}
	if _, _, e := operationService(cur.Catalog, pluginScope{plugins.ServicePause, "a", id}); e == nil {
		t.Fatal("plugin escaped ownership grant")
	}
	deny := selfCommandAt(t, f, "create")
	deny.Name, deny.Port, deny.Template, deny.DestinationMode, deny.TargetHost, deny.TargetPort = "只读", 21001, "tpl", "custom", "45.244.171.3", 443
	deny.Managed = &selfManaged{Up: 3, Down: 5}
	inventoryPost(t, f.admin, "/selfservice", deny, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	managed := ruleHandle(f.user, cur.Catalog.Services[1].ID)
	send("/ai cancel", "取消")
	for _, who := range []string{"/hx ", "/ai "} {
		send(who+"stop "+managed, "不允许")
	}
	t.Log("portal destination update won, batch, bot, AI, plugin, generic catalog and managed-rule writes denied")
}

func TestChatRevokesExpiredWebApproval(t *testing.T) {
	s, _, admin, _ := updateFixture(t)
	chatEnvironment(t, "telegram", false)
	p := chatPolicyOn(t, s, "telegram", botChannel{Operations: true, Updates: true})
	ticket := previewUpgrade(t, admin)
	body := map[string]any{"password": "testing-credential-2026", "confirm": true, "policy": p.Version, "channel": "telegram", "ticket": ticket.Ticket, "current": "v2.2.0", "target": "v2.3.0", "revision": int64(0)}
	raw, _ := admin.call(t, "POST /bots/update", accessJSON(body), 200)
	code := accessRead[map[string]any](t, raw)["command"].(string)
	other := testConsole(t, s).login(t)
	check := func(state string) {
		b, _ := other.call(t, "GET /bots/control", "", 200)
		if !strings.Contains(string(b), fmt.Sprintf(`"status":"%s"`, state)) || strings.Contains(string(b), code) {
			t.Fatal("invalid update disclosure", state)
		}
	}
	check("waiting")
	admin.call(t, "POST /logout", "{}", 200)
	check("revoked")
	chatSend(t, s, "telegram", botTestAdmin, code, "变化")
	if s.updates.approved.Ticket != "" {
		t.Fatal("session expired yet task was approved")
	}
}

func TestAssistantReceiptRedaction(t *testing.T) {
	f := newSettlementSite(t)
	p := useGuide(t, f.Server)
	c := testConsole(t, f.Server).login(t)
	q := submitGuide(t, c, guideResponse{}, "begin", "ledger "+f.user, "review")
	q = submitGuide(t, c, q, "confirm", "", "completed")
	if q.Receipts[0] == "" {
		t.Fatal("missing receipt")
	}
	p.Version++
	p.Scopes = []string{"hosts"}
	settlementCheck(t, persist.Save(f.db, botPolicyKey, p))
	q = submitGuide(t, c, q, "status", "", "completed")
	if q.Steps[0] != "步骤权限已撤销" || q.Receipts[0] != "" {
		t.Fatal("stale receipt visible")
	}
}
