package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAssistantToolSelection(t *testing.T) {
	t.Setenv("HOPAXIS_MCP_TOKEN", assistantTestToken)
	t.Setenv("HOPAXIS_AI_API_KEY", "")
	t.Setenv("HOPAXIS_AI_ENDPOINT", "")
	s, c := fixture(t)
	a, ix := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "t", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "native", Protocol: "both", Allow: []string{"192.0.2.1"}}}
	c.Services = []spec.Service{{ID: "s", Name: "UNTRUSTED", TemplateID: "t", Port: 10003, Target: "target.test:443"}}
	submit(t, s, c, 1)
	for _, id := range []string{"ix", "a"} {
		peer := ix
		if id == "a" {
			peer = a
		}
		x, err := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		if err != nil {
			t.Fatal(err)
		}
		st := spec.NodeStatus{ID: id, Revision: x.Revision, Drivers: []string{"native"}}
		if _, err := s.exchange(peer, spec.Report{Applied: x.Generation, Operation: x.Operation, Status: st}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE nodes SET status=json_set(CAST(status AS TEXT),'$.error','UNTRUSTED') WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	client := testConsole(t, s)
	admin := client.login(t)
	client.token = assistantTestToken
	const config = "POST /assistant/config"
	const chat = "POST /assistant/chat"
	const list = `{"jsonrpc":"2.0","method":"tools/list","id":1}`
	const health = `{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"hopaxis_health"}}`
	mcp := func(body, part string) {
		t.Helper()
		b, _ := client.call(t, "POST /mcp", body, 200)
		assistantCheckPublic(t, b)
		if !bytes.Contains(b, []byte(part)) || bytes.Contains(b, []byte("locations")) {
			t.Fatal(string(b))
		}
	}
	mcp(health, "-32602")
	for _, tools := range []string{`["hopaxis_nodes","hopaxis_nodes"]`, `["hopaxis_overview"]`, `["shell"]`} {
		admin.call(t, config, `{"mcp_tools":`+tools+`}`, 422)
	}
	admin.call(t, config, `{"mcp_tools":["hopaxis_health","hopaxis_quota"]}`, 200)
	mcp(list, "hopaxis_health")
	mcp(health, `"affected_services":1`)
	mcp(`{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"hopaxis_quota","arguments":{"node":"UNTRUSTED"}}}`, "-32602")
	mcp(`{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"hopaxis_nodes"}}`, "-32602")
	admin.call(t, config, `{"mcp_tools":[]}`, 200)
	mcp(list, `"tools":[]`)
	mcp(health, "-32602")
	b, _ := admin.call(t, chat, `{"question":"线路健康定位"}`, 200)
	assistantCheckPublic(t, b)
	var result struct {
		Locations assistantLocations
		Report    assistant.Report
	}
	if json.Unmarshal(b, &result) != nil || result.Report.Health == nil || result.Report.Health.Affected != 1 || len(result.Locations.Nodes) != 1 || len(result.Locations.Services) != 1 {
		t.Fatal(string(b))
	}
	admin.call(t, chat, `{"question":"再查","context":{"topic":"health"},"analyze":true}`, 422)
	admin.call(t, chat, `{"question":"流量额度","analyze":true}`, 422)
}

func TestAssistantQuotaPreview(t *testing.T) {
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	for _, id := range []string{"ix", "a"} {
		admin.call(t, "POST /dispatch-quota", fmt.Sprintf(`{"node":%q,"enabled":true,"quota_bytes":100,"threshold":90,"direction":"tx","cycle":"daily","reset_day":1}`, id), 200)
	}
	read := func(want assistant.QuotaCounts) {
		t.Helper()
		r, err := s.assistantQuery(t.Context(), assistant.Query{Topic: assistant.Quota})
		if err != nil || r.Quota == nil || *r.Quota != want {
			t.Fatalf("quota=%+v err=%v", r.Quota, err)
		}
	}
	read(assistant.QuotaCounts{Enabled: 2, Missing: 2})
	save := func(batchID string, txBytes uint64, gap bool) {
		t.Helper()
		if err := s.db.Update(func(tx *sql.Tx) error {
			return saveBatch(tx, "ix", spec.Batch{ID: batchID, Usage: []spec.Usage{{Day: time.Now().UTC().Format(time.DateOnly), NodeID: "ix", Role: "host", ListenerID: "wan", RX: 1000, TX: txBytes, Incomplete: gap}}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("firstbatch", 72, false)
	read(assistant.QuotaCounts{Enabled: 2, Missing: 1, Near: 1})
	save("secondbatch", 18, false)
	read(assistant.QuotaCounts{Enabled: 2, Missing: 1, Excluded: 1})
	rules, err := loadDispatch(s.db)
	if err != nil || rules["ix"].ExcludedSince != "" {
		t.Fatal("preview changed the exclusion ledger", err)
	}
	save("thirdbatch", 1, true)
	read(assistant.QuotaCounts{Enabled: 2, Missing: 1, Gap: 1})
}
