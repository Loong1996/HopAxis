package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	aiPreview = "POST /assistant/plans/preview"
	aiHistory = "GET /assistant/plans"
	aiStart   = `{"revision":2,"question":"启用线路 #edge"}`
)

func aiReadPreview(t *testing.T, c webClient, endpoint, body string) assistantReview {
	t.Helper()
	raw, _ := c.call(t, endpoint, body, 200)
	var p assistantReview
	if json.Unmarshal(raw, &p) != nil || p.ID == "" || p.Ticket == "" || len(p.Changes) == 0 || !time.Now().Before(p.Expires) || p.Before == "" || p.After == "" {
		t.Fatal("incomplete preview", string(raw))
	}
	for _, field := range []string{"RestartToken", "restart_token", "Session", "Digest", "Review", "listener_ids", "question", "catalog", "PRIVATE KEY"} {
		if bytes.Contains(raw, []byte(field)) {
			t.Fatal("unexpected preview field", field)
		}
	}
	return p
}
func aiAction(p assistantReview, action string) string {
	return "POST /assistant/plans/" + p.ID + "/" + action
}
func aiConfirm(p assistantReview) string {
	return fmt.Sprintf(`{"ticket":%q,"confirm":true}`, p.Ticket)
}

func TestAssistantPlanLifecycle(t *testing.T) {
	f := newStaffSite(t)
	cur, err := current(f.db)
	if err != nil {
		t.Fatal(err)
	}
	c := cur.Catalog
	c.Destinations = []spec.Destination{{ID: "dest", Name: "东京", Target: "backup.test:443"}}
	c.Services[0].Name = "香港 01"
	c.Services[0].DownMbps = 80
	c.Services[0].Limits.QuotaBytes = 9007199254740991
	submit(t, f.Server, c, cur.Revision)
	steps := []struct{ q, action string }{
		{"请启用线路「香港 01」", "start"},
		{"线路 #edge 上行限速改为 35 Mbps", "rate"},
		{"把线路 #edge 的落地改为 东京", "destination"},
		{"将线路 #edge 的入口端口设为 22005", "port"},
		{"重启线路 #edge", "restart"},
		{"停用线路 #edge", "stop"},
		{"线路 #edge 取消限速", "rate"},
		{"新建线路 新站 模板 #direct 落地 #dest 入口端口 22007", "create"},
	}
	for _, step := range steps {
		before, err := current(f.db)
		if err != nil {
			t.Fatal(err)
		}
		p := aiReadPreview(t, f.admin, aiPreview, fmt.Sprintf(`{"revision":%d,"question":%q}`, before.Revision, step.q))
		if p.Action != step.action || p.Revision != before.Revision || p.Template == "" || len(p.Allow) != 1 || len(p.Targets) != 1 {
			t.Fatal("wrong impact", p)
		}
		if p.Action == "destination" && (p.PreviousTarget != "private.test:443" || p.Targets[0] != "backup.test:443") {
			t.Fatal(p)
		}
		if p.Action == "rate" && !p.Disabled && (p.UpMbps != 35 || p.DownMbps != 80 || p.Port != 22002) {
			t.Fatal("incorrect projected limits", p)
		}
		if d, e := active(f.db); e != nil || d.Job.ID != "" {
			t.Fatal("unexpected deployment", e)
		}
		f.admin.call(t, "POST /plans/"+p.ID+"/apply", "{}", 409)
		raw, _ := f.admin.call(t, aiAction(p, "apply"), aiConfirm(p), 200)
		var reply struct{ Job spec.Job }
		if json.Unmarshal(raw, &reply) != nil || reply.Job.Actor != assistantActor || reply.Job.ID == "" {
			t.Fatal(string(raw))
		}
		f.admin.call(t, aiAction(p, "apply"), aiConfirm(p), 409)
		f.admin.call(t, aiAction(p, "resume"), "{}", 409)
		f.admin.call(t, aiAction(p, "discard"), "{}", 409)
		if reply.Job.Status == "pending" {
			if len(p.Nodes) != 1 || len(p.Entries) != 1 {
				t.Fatal(p)
			}
			f.ack(t)
		} else if reply.Job.Status != "succeeded" || !p.Disabled || len(p.Nodes) > 0 {
			t.Fatal("unexpected immediate commit", reply)
		}
		after, err := current(f.db)
		if err != nil || after.Revision != reply.Job.Revision || !reflect.DeepEqual(staffOtherPlan(before.Plan, p.ServiceID), staffOtherPlan(after.Plan, p.ServiceID)) {
			t.Fatal("changed another service", err)
		}
		want := before.Catalog
		first := &want.Services[0]
		switch p.Action {
		case "start", "stop":
			first.Disabled = p.Action == "stop"
		case "rate":
			first.UpMbps = 35
			if first.Disabled {
				first.UpMbps, first.DownMbps = 0, 0
			}
		case "restart":
			first.RestartToken = after.Catalog.Services[0].RestartToken
			if first.RestartToken == "" {
				t.Fatal("missing restart")
			}
		case "port":
			first.Port = 22005
		case "destination":
			first.Target, first.DestinationID = "backup.test:443", "dest"
		case "create":
			want.Services = append(want.Services, spec.Service{ID: p.ServiceID, Name: "新站", TemplateID: "direct", DestinationID: "dest", Port: 22007, Target: "backup.test:443"})
		}
		if !reflect.DeepEqual(after.Catalog, want) {
			t.Fatalf("unexpected %s catalog: %+v", p.Action, after.Catalog.Services)
		}
		history, _ := f.admin.call(t, aiHistory, "", 200)
		var items []assistantSummary
		if json.Unmarshal(history, &items) != nil || len(items) == 0 || items[0].Status != "succeeded" || items[0].JobID != reply.Job.ID || bytes.Contains(history, []byte(p.Ticket)) {
			t.Fatal(string(history))
		}
	}
	logs, _ := f.admin.call(t, "GET /audit", "", 200)
	for _, part := range []string{"assistant_preview", "assistant_apply", "assistant:admin", "service=edge"} {
		if !bytes.Contains(logs, []byte(part)) {
			t.Fatal("missing audit", part)
		}
	}
}

func TestAssistantPlanAuthority(t *testing.T) {
	f := newStaffSite(t)
	f.admin.call(t, "POST /staff", opCreate, 200)
	staff := loginStaff(t, f.guest, staffCredentials)
	raw, _ := f.admin.call(t, "POST /keys", `{"name":"test","scope":"write"}`, 200)
	var key struct{ Token string }
	if json.Unmarshal(raw, &key) != nil || key.Token == "" {
		t.Fatal("missing test key")
	}
	writer := f.admin
	writer.token = key.Token
	f.guest.call(t, aiPreview, aiStart, 401)
	f.admin.call(t, aiPreview, aiStart, 403, func(r *http.Request) { r.Header.Set("Origin", "https://untrusted.invalid") })
	f.admin.call(t, aiPreview, `{"revision":2,"question":"启用线路 #edge","catalog":{}}`, 400)
	f.admin.call(t, aiPreview, `{"revision":1,"question":"启用线路 #edge"}`, 409)
	f.admin.call(t, aiPreview, `{"revision":2,"question":"启用线路 #unknown"}`, 422)
	f.admin.call(t, aiPreview, strings.Replace(aiStart, "#edge", "#conflict", 1), 422)
	for _, id := range []string{"cs-old", "ss-old", "metered-old", "managed", "other"} {
		f.admin.call(t, aiPreview, strings.Replace(aiStart, "#edge", "#"+id, 1), 409)
	}
	f.admin.call(t, aiPreview, strings.Replace(aiStart, "启用", "重启", 1), 409)
	p := aiReadPreview(t, f.admin, aiPreview, aiStart)
	for _, client := range []webClient{staff, writer} {
		client.call(t, aiHistory, "", 403)
		client.call(t, aiPreview, aiStart, 403)
		client.call(t, aiAction(p, "apply"), aiConfirm(p), 403)
		client.call(t, aiAction(p, "resume"), "{}", 403)
		client.call(t, aiAction(p, "discard"), "{}", 403)
	}
	other := f.guest.login(t)
	other.call(t, aiAction(p, "apply"), aiConfirm(p), 409)
	f.admin.call(t, aiAction(p, "apply"), strings.Replace(aiConfirm(p), "true", "false", 1), 422)
	f.admin.call(t, aiAction(p, "apply"), strings.Replace(aiConfirm(p), p.Ticket, "bad", 1), 409)
	f.admin.call(t, aiAction(p, "apply"), strings.TrimSuffix(aiConfirm(p), "}")+`,"action":"stop"}`, 400)
	if err := persist.Save(f.db, targetPolicyKey, targetPolicy{Version: 1, Targets: []string{"private.test:443"}}); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, aiAction(p, "apply"), aiConfirm(p), 409)
	f.admin.call(t, aiAction(p, "resume"), "{}", 409)
	if err := persist.Save(f.db, targetPolicyKey, targetPolicy{Version: 2, Targets: []string{}}); err != nil {
		t.Fatal(err)
	}
	legacy := f.report
	legacy.Status.Drivers = []string{"native"}
	if _, err := f.exchange(f.peer, legacy); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, aiAction(p, "apply"), aiConfirm(p), 409)
	f.admin.call(t, aiPreview, aiStart, 409)
	if _, err := f.exchange(f.peer, f.report); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, aiAction(p, "discard"), "{}", 200)
	f.admin.call(t, aiAction(p, "apply"), aiConfirm(p), 409)
	f.admin.call(t, aiAction(p, "resume"), "{}", 409)
	if d, e := active(f.db); e != nil || d.Job.ID != "" {
		t.Fatal("unauthorized deployment", e)
	}
}

func TestAssistantPlanRecovery(t *testing.T) {
	f := newStaffSite(t)
	old := aiReadPreview(t, f.admin, aiPreview, aiStart)
	p := aiReadPreview(t, f.admin, aiPreview, aiStart)
	list, err := loadAssistantDrafts(f.db)
	if err != nil || len(list) != 2 {
		t.Fatal("missing durable history", err)
	}
	list[0].Expires = time.Now().Add(-time.Minute)
	if err = persist.Save(f.db, assistantPlansKey, list); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list)
	if bytes.Contains(raw, []byte(p.Ticket)) || bytes.Contains(raw, []byte("启用线路 #edge")) || bytes.Contains(raw, []byte(f.admin.cookie.Value)) {
		t.Fatal("plaintext in KV")
	}
	f.admin.call(t, aiAction(p, "apply"), aiConfirm(p), 409)
	// Reopen the controller with no in-memory previews or sessions.
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	guest := testConsole(t, s)
	stale := guest
	stale.cookie = f.admin.cookie
	stale.call(t, aiAction(p, "resume"), "{}", 401)
	a := guest.login(t)
	// After restart a stale heartbeat cannot authorize a change. Reconnect
	// the Node, preserving its original applied generation, before resuming.
	a.call(t, aiAction(p, "resume"), "{}", 409)
	if reply, e := s.exchange(f.peer, f.report); e != nil || reply.Target != nil {
		t.Fatal("failed to re-establish current assignment", e)
	}
	resumed := aiReadPreview(t, a, aiAction(p, "resume"), "{}")
	again := aiReadPreview(t, a, aiAction(p, "resume"), "{}")
	if again.ID != p.ID || again.Ticket == p.Ticket || resumed.Ticket == again.Ticket {
		t.Fatal("ticket was not rotated")
	}
	a.call(t, aiAction(p, "apply"), aiConfirm(resumed), 409)
	a.call(t, aiAction(p, "apply"), aiConfirm(again), 200)
	a.call(t, aiAction(old, "apply"), aiConfirm(old), 409)
	a.call(t, aiAction(old, "resume"), "{}", 409)
	f.Server = s
	f.ack(t)
	a.call(t, aiAction(old, "resume"), "{}", 409)
	raw, _ = a.call(t, aiHistory, "", 200)
	if !bytes.Contains(raw, []byte("stale")) || !bytes.Contains(raw, []byte("succeeded")) || bytes.Contains(raw, []byte("ticket")) {
		t.Fatal(string(raw))
	}
}

func TestAssistantPlanConcurrentConfirm(t *testing.T) {
	f := newStaffSite(t)
	p := aiReadPreview(t, f.admin, aiPreview, aiStart)
	handler := f.Handler()
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			req := httptest.NewRequest("POST", "https://localhost/api/v2/assistant/plans/"+p.ID+"/apply", strings.NewReader(aiConfirm(p)))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(f.admin.cookie)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			switch w.Code {
			case 200:
				wins.Add(1)
			case 409:
			default:
				t.Errorf("unexpected response: %d %s", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal("concurrent approvals", wins.Load())
	}
	f.ack(t)
	f.admin.call(t, aiAction(p, "apply"), aiConfirm(p), 409)
}

func TestAssistantPlanScopeAndRetention(t *testing.T) {
	f := newStaffSite(t)
	cur, err := current(f.db)
	if err != nil {
		t.Fatal(err)
	}
	c := cur.Catalog
	c.Services[2].Name = "edge"
	c.Destinations = []spec.Destination{
		{ID: "d1", Name: "东京", Target: "one.test:443"},
		{ID: "d2", Name: "东京", Target: "two.test:443"},
	}
	submit(t, f.Server, c, cur.Revision)
	for _, q := range []string{"启用线路 edge", "线路 #edge 落地改为 东京", "新建线路 test 模板 #direct 落地 东京 入口端口 自动"} {
		f.admin.call(t, aiPreview, fmt.Sprintf(`{"revision":3,"question":%q}`, q), 422)
	}
	body := strings.Replace(aiStart, `"revision":2`, `"revision":3`, 1)
	first := aiReadPreview(t, f.admin, aiPreview, body)
	list, err := loadAssistantDrafts(f.db)
	if err != nil || len(list) != 1 {
		t.Fatal("invalid history", err)
	}
	list[0].Summary.Created = time.Now().Add(-assistantDraftTTL)
	if err = persist.Save(f.db, assistantPlansKey, list); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, aiAction(first, "resume"), "{}", 409)
	f.admin.call(t, aiAction(first, "apply"), aiConfirm(first), 409)
	oldest := aiReadPreview(t, f.admin, aiPreview, body)
	for range assistantHistoryLimit {
		aiReadPreview(t, f.admin, aiPreview, body)
	}
	list, err = loadAssistantDrafts(f.db)
	if err != nil || len(list) != assistantHistoryLimit || list.find(oldest.ID) != nil {
		t.Fatal("history retention", err)
	}
	f.admin.call(t, aiAction(oldest, "apply"), aiConfirm(oldest), 409)
	last := aiReadPreview(t, f.admin, aiPreview, body)
	c.Services[0].Name = "replacement"
	submit(t, f.Server, c, 3)
	f.admin.call(t, aiAction(last, "apply"), aiConfirm(last), 409)
	f.admin.call(t, aiAction(last, "resume"), "{}", 409)
}

func TestAssistantPlanModelBoundary(t *testing.T) {
	var hits atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"启用线路 #edge"}}]}`)
	}))
	defer mock.Close()
	t.Setenv("HOPAXIS_AI_ENDPOINT", mock.URL+"/v1/chat/completions")
	t.Setenv("HOPAXIS_AI_API_KEY", "")
	t.Setenv("HOPAXIS_AI_MODEL", "mock-v1")
	t.Setenv("HOPAXIS_MCP_TOKEN", assistantTestToken)
	f := newStaffSite(t)
	raw, _ := f.admin.call(t, "GET /assistant/config", "", 200)
	var cfg struct{ Binding string }
	if json.Unmarshal(raw, &cfg) != nil || cfg.Binding == "" {
		t.Fatal("mock binding missing")
	}
	f.admin.call(t, "POST /assistant/config", fmt.Sprintf(`{"enabled":true,"binding":%q}`, cfg.Binding), 200)
	raw, _ = f.admin.call(t, "POST /assistant/chat", `{"question":"启用线路 #edge","analyze":true}`, 200)
	if !bytes.Contains(raw, []byte("启用线路 #edge")) {
		t.Fatal(string(raw))
	}
	mcp := f.guest
	mcp.token = assistantTestToken
	mcp.call(t, aiPreview, aiStart, 401)
	raw, _ = mcp.call(t, "POST /mcp", `{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"hopaxis_apply","arguments":{"question":"启用线路 #edge"}}}`, 200)
	if !bytes.Contains(raw, []byte("-32602")) {
		t.Fatal(string(raw))
	}
	raw, _ = f.admin.call(t, aiHistory, "", 200)
	if strings.TrimSpace(string(raw)) != "[]" {
		t.Fatal("model or MCP created plan")
	}
	aiReadPreview(t, f.admin, aiPreview, aiStart)
	if hits.Load() != 1 {
		t.Fatal("unexpected external request")
	}
}
