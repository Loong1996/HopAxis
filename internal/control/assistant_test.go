package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
)

const assistantTestToken = "dedicated-mcp-token-for-integration-tests"
const assistantTestKey = "private-mock-auth-value"

func assistantCheckPublic(t *testing.T, b []byte) {
	t.Helper()
	for _, v := range []string{assistantTestKey, assistantTestToken, "UNTRUSTED", "10.1.0.1", "testing-credential-2026", "PRIVATE KEY", "ha_private"} {
		if bytes.Contains(b, []byte(v)) {
			t.Error("private data in response or inference request")
		}
	}
}

func TestAssistantAdminAndProvider(t *testing.T) {
	var hits atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := hits.Add(1)
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+assistantTestKey || r.Header.Get("Cookie") != "" {
			t.Error("unexpected inference request")
		}
		b, _ := io.ReadAll(r.Body)
		assistantCheckPublic(t, b)
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		if json.Unmarshal(b, &req) != nil || req.Model != "mock-v1" || len(req.Messages) != 2 || req.Messages[1].Role != "user" || !strings.Contains(req.Messages[1].Content, `"online":1`) {
			t.Error("missing sanitized facts")
		}
		switch call {
		case 1:
			fmt.Fprint(w, `{"choices":[{"message":{"content":"请核对节点心跳。"}}]}`)
		case 2:
			http.Redirect(w, r, "/redirect", http.StatusTemporaryRedirect)
		case 3:
			http.Error(w, assistantTestKey, 500)
		case 4:
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, assistantTestKey)
		default:
			t.Error("unexpected outbound request")
		}
	}))
	defer mock.Close()
	t.Setenv("HOPAXIS_AI_ENDPOINT", mock.URL+"/v1/chat/completions")
	t.Setenv("HOPAXIS_AI_MODEL", "mock-v1")
	t.Setenv("HOPAXIS_AI_API_KEY", assistantTestKey)
	t.Setenv("HOPAXIS_MCP_TOKEN", assistantTestToken)
	s, _ := fixture(t)
	join(t, s, "a")
	if _, err := s.db.Exec(`UPDATE nodes SET status=json_set(CAST(status AS TEXT),'$.error','UNTRUSTED') WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	guest := testConsole(t, s)
	admin := guest.login(t)
	const chat = "POST /assistant/chat"
	const sensitive = `{"question":"节点状态 UNTRUSTED ha_private","analyze":true}`
	const settings = "POST /assistant/config"
	guest.call(t, chat, sensitive, 401)
	guest.call(t, "GET /assistant/config", "", 401)
	admin.call(t, settings, `{"enabled":true}`, 409)
	admin.call(t, settings, `{"enabled":true,"endpoint":"http://invalid"}`, 400)
	admin.call(t, settings, `{"enabled":true}`, 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
	admin.call(t, chat, `{"question":"执行命令","command":"anything"}`, 400)
	admin.call(t, chat, `{"question":"  "}`, 422)
	admin.call(t, chat, sensitive, 409)
	for _, scope := range []string{"read", "write"} {
		data, _ := admin.call(t, "POST /keys", fmt.Sprintf(`{"name":"test","scope":%q}`, scope), 200)
		var key struct{ Token string }
		if json.Unmarshal(data, &key) != nil || key.Token == "" {
			t.Fatal("missing API token")
		}
		c := guest
		c.token = key.Token
		c.call(t, settings, `{"enabled":false}`, 403)
		c.call(t, "GET /assistant/config", "", 403)
		c.call(t, chat, sensitive, 403)
		c.call(t, "POST /mcp", `{}`, 401)
	}
	b, _ := admin.call(t, "GET /assistant/config", "", 200)
	assistantCheckPublic(t, b)
	var config struct {
		Enabled, MCP bool
		Binding      string
	}
	if json.Unmarshal(b, &config) != nil || config.Enabled || !config.MCP || config.Binding == "" {
		t.Fatal("unsafe defaults")
	}
	admin.call(t, settings, fmt.Sprintf(`{"enabled":true,"binding":%q}`, config.Binding), 200)
	b, _ = admin.call(t, chat, `{"question":"节点 UNTRUSTED ha_private"}`, 200)
	assistantCheckPublic(t, b)
	if hits.Load() != 0 || !bytes.Contains(b, []byte(`"online_with_errors":1`)) || !bytes.Contains(b, []byte("节点错误 1")) {
		t.Fatal("expected fresh local-only node query")
	}
	admin.call(t, chat, `{"question":"节点","analyze":true,"binding":"stale"}`, 409)
	for i := 1; i <= 4; i++ {
		b, _ = admin.call(t, chat, sensitive, 200)
		assistantCheckPublic(t, b)
		if hits.Load() != int32(i) || !bytes.Contains(b, []byte("summary")) {
			t.Fatal("unexpected provider behavior")
		}
		if i == 1 && !bytes.Contains(b, []byte("请核对节点心跳")) || i > 1 && !bytes.Contains(b, []byte("warning")) {
			t.Fatal("missing model response or fallback")
		}
	}
	t.Setenv("HOPAXIS_AI_MODEL", "mock-v2")
	changed := testConsole(t, s)
	changed.cookie = admin.cookie
	changed.call(t, chat, sensitive, 409)
	admin.call(t, settings, `{"enabled":false}`, 200)
	admin.call(t, chat, sensitive, 409)
	if hits.Load() != 4 {
		t.Fatal("provider contacted after disabling or changing model")
	}
	var stored string
	if err := s.db.QueryRow("SELECT CAST(v AS TEXT) FROM kv WHERE k=?", assistantBindingKey).Scan(&stored); err != nil || stored != `""` {
		t.Fatal("unexpected provider state")
	}
}

func TestAssistantMCP(t *testing.T) {
	t.Setenv("HOPAXIS_AI_ENDPOINT", "")
	t.Setenv("HOPAXIS_AI_API_KEY", "")
	t.Setenv("HOPAXIS_MCP_TOKEN", "")
	s, _ := fixture(t)
	const post = "POST /mcp"
	const init = `{"jsonrpc":"2.0","id":"client-1","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	testConsole(t, s).call(t, post, init, 404)
	t.Setenv("HOPAXIS_MCP_TOKEN", assistantTestToken)
	guest := testConsole(t, s)
	guest.call(t, post, init, 401)
	admin := guest.login(t)
	admin.call(t, post, init, 401)
	mcp := guest
	mcp.token = "incorrect"
	mcp.call(t, post, init, 401)
	mcp.token = assistantTestToken
	mcp.call(t, "GET /assistant/config", "", 401)
	mcp.call(t, "GET /state", "", 401)
	mcp.call(t, post, init, 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
	mcp.call(t, post, init, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	mcp.call(t, post, init, 400, func(r *http.Request) { r.Header.Set("MCP-Protocol-Version", "bogus") })
	mcp.call(t, post, strings.Repeat("x", 65537), 413)
	mcp.call(t, "GET /mcp", "", 405)
	b, _ := mcp.call(t, post, init, 200)
	if !bytes.Contains(b, []byte(`"protocolVersion":"2025-06-18"`)) || !bytes.Contains(b, []byte(`"id":"client-1"`)) {
		t.Fatal(string(b))
	}
	b, _ = mcp.call(t, post, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202)
	if len(b) > 0 {
		t.Fatal("notification produced output")
	}
	b, _ = mcp.call(t, post, `{"jsonrpc":"2.0","method":"tools/list","id":0}`, 200)
	if bytes.Count(b, []byte(`"readOnlyHint":true`)) != 5 {
		t.Fatal(string(b))
	}
	for body, code := range map[string]string{
		"{":  "-32700",
		"[]": "-32600",
		`{"jsonrpc":"2.0","method":"tools/call","id":null}`:                                                                      "-32600",
		`{"jsonrpc":"2.0","method":"execute","id":42}`:                                                                           "-32601",
		`{"jsonrpc":"2.0","method":"tools/call","id":42,"params":{"name":"shell"}}`:                                              "-32602",
		`{"jsonrpc":"2.0","method":"tools/call","id":42,"params":{"name":"hopaxis_nodes","arguments":{"sql":"UNTRUSTED"}}}`:      "-32602",
		`{"jsonrpc":"2.0","method":"tools/call","id":42,"params":{"name":"hopaxis_traffic","arguments":{"period":"UNTRUSTED"}}}`: "-32602",
	} {
		b, _ = mcp.call(t, post, body, 200)
		assistantCheckPublic(t, b)
		if !bytes.Contains(b, []byte(code)) {
			t.Fatal(string(b))
		}
	}
	if _, err := s.db.Exec(`INSERT INTO usage VALUES
		(date('now'),'a','entry','UNTRUSTED','id',122,99,1),
		(date('now'),'a','transit','UNTRUSTED','id',100,100,0),
		(date('now','-40 days'),'a','entry','UNTRUSTED','id',88,77,0)`); err != nil {
		t.Fatal(err)
	}
	changes := func() int64 {
		var n int64
		if err := s.db.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := changes()
	for _, topic := range []string{"overview", "nodes", "routes", "traffic", "jobs"} {
		args := "{}"
		if topic == "traffic" {
			args = `{"period":"today"}`
		}
		b, _ = mcp.call(t, post, fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"hopaxis_%s","arguments":%s}}`, topic, args), 200)
		assistantCheckPublic(t, b)
		var resp struct {
			Result struct{ StructuredContent assistant.Report }
		}
		if json.Unmarshal(b, &resp) != nil || resp.Result.StructuredContent.Revision != 1 {
			t.Fatal(string(b))
		}
		v := resp.Result.StructuredContent
		switch topic {
		case "overview":
			if v.Nodes == nil || v.Usage == nil || v.Routes == nil || v.Jobs == nil {
				t.Fatal("incomplete overview")
			}
		case "nodes":
			if v.Nodes == nil || v.Nodes.Unenrolled != 2 || v.Usage != nil {
				t.Fatal("unexpected node count")
			}
		case "routes":
			if v.Routes == nil || v.Nodes != nil {
				t.Fatal("unexpected route summary")
			}
		case "traffic":
			if v.Usage == nil || v.Usage.RX != 122 || v.Usage.TX != 99 || !v.Usage.Incomplete || v.Usage.Start != v.Usage.End {
				t.Fatal("incorrect metering scope")
			}
		case "jobs":
			if v.Jobs == nil || v.Jobs.Succeeded != 1 {
				t.Fatal("incorrect job count")
			}
		}
	}
	if changes() != before {
		t.Fatal("MCP mutated controller")
	}
}

func TestAssistantConversation(t *testing.T) {
	t.Setenv("HOPAXIS_AI_ENDPOINT", "")
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	const chat = "POST /assistant/chat"
	for _, body := range []string{
		`{"question":"再查","context":{"topic":"nodes","period":"week"}}`,
		`{"question":"今天","context":{"topic":"shell"}}`,
		`{"question":"再查","context":{"topic":"traffic","period":"UNTRUSTED"}}`,
	} {
		admin.call(t, chat, body, 422)
	}
	admin.call(t, chat, `{"question":"再查","context":{"topic":"jobs","command":"execute"}}`, 400)
	if _, err := s.db.Exec(`INSERT INTO usage VALUES
        (date('now','-10 days'),'a','entry','UNTRUSTED','id',9007199254740993,99,1),
        (date('now'),'a','transit','UNTRUSTED','id',1,2,0)`); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Context assistant.Query
		Report  assistant.Report
		Checks  []assistant.Check
		Bytes   map[string]string
	}
	b, _ := admin.call(t, chat, `{"question":"7 天呢","context":{"topic":"traffic","period":"today"}}`, 200)
	assistantCheckPublic(t, b)
	if json.Unmarshal(b, &result) != nil || result.Context.Period != "week" || result.Report.Usage.Rows != 0 || len(result.Checks) != 1 || result.Bytes != nil {
		t.Fatal(string(b))
	}
	q, _ := json.Marshal(result.Context)
	b, _ = admin.call(t, chat, fmt.Sprintf(`{"question":"近30天呢","context":%s}`, q), 200)
	assistantCheckPublic(t, b)
	if json.Unmarshal(b, &result) != nil || result.Context.Topic != assistant.Traffic || result.Context.Period != "recent" || result.Report.Usage.Rows != 1 || result.Bytes["rx"] != "9007199254740993" || len(result.Checks) != 1 || result.Checks[0].Page != "activity" {
		t.Fatal(string(b))
	}
}
