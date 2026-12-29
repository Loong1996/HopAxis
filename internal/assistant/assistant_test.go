package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAssistantQueryWindows(t *testing.T) {
	// UTC is still February in this local timestamp.
	now := time.Date(2024, 3, 1, 1, 0, 0, 0, time.FixedZone("CST", 8*3600))
	for _, test := range []struct {
		text  string
		q     Query
		start string
	}{
		{"today's usage", Query{Traffic, "today"}, "2024-02-29"},
		{"近 7 天流量", Query{Traffic, "week"}, "2024-02-23"},
		{"本月入口用量", Query{Traffic, "month"}, "2024-02-01"},
		{"节点离线", Query{Topic: Nodes}, ""},
		{"最近下发失败", Query{Topic: Jobs}, ""},
		{"线路与监听", Query{Topic: Routes}, ""},
		{"UNTRUSTED", Query{Overview, "month"}, "2024-02-01"},
	} {
		q := Classify(test.text)
		if q != test.q {
			t.Fatalf("%s -> %+v", test.text, q)
		}
		if test.start != "" {
			window := UsageWindow(now, q.Period)
			if window.Start != test.start || window.End != "2024-02-29" {
				t.Fatal(window)
			}
		}
	}
	r := Report{Usage: UsageWindow(now, "today")}
	if !strings.Contains(r.Summary(), "暂无计量记录") {
		t.Fatal("missing rows presented as zero")
	}
	r.Usage.Rows, r.Usage.RX, r.Usage.Incomplete = 1, 1024, true
	if !strings.Contains(r.Summary(), "1.00 KiB") || !strings.Contains(r.Summary(), "缺失") {
		t.Fatal(r.Summary())
	}
}

func TestAssistantProviderPolicy(t *testing.T) {
	t.Setenv("HOPAXIS_AI_MODEL", "test")
	t.Setenv("HOPAXIS_AI_API_KEY", "")
	for endpoint, ok := range map[string]bool{
		"":                                     false,
		"file:///chat/completions":             false,
		"http://localhost/v1/chat/completions": false,
		"http://192.0.2.1/v1/chat/completions": false,
		"http://127.0.0.1:9001/v1/chat/completions":             true,
		"http://[::1]/v1/chat/completions":                      true,
		"https://model.invalid/v1/chat/completions":             true,
		"https://user:secret@model.invalid/v1/chat/completions": false,
		"https://model.invalid/chat/completions?token=x":        false,
		"https://model.invalid/v1/chat/completions#x":           false,
		"https://model.invalid/v1/other":                        false,
	} {
		t.Setenv("HOPAXIS_AI_ENDPOINT", endpoint)
		if (FromEnvironment().Binding() != "") != ok {
			t.Fatal(endpoint)
		}
	}
	t.Setenv("HOPAXIS_AI_ENDPOINT", "https://model.invalid/v1/chat/completions")
	t.Setenv("HOPAXIS_AI_API_KEY", "key\nheader")
	if FromEnvironment().Binding() != "" {
		t.Fatal("malformed credential accepted")
	}
}

func TestAssistantMCPDispatch(t *testing.T) {
	key := strings.Repeat("z", 40)
	t.Setenv("HOPAXIS_MCP_TOKEN", key)
	t.Setenv("HOPAXIS_AI_API_KEY", key)
	if NewMCP(nil).Enabled() {
		t.Fatal("shared credential accepted")
	}
	t.Setenv("HOPAXIS_AI_API_KEY", "")
	calls := 0
	m := NewMCP(func(ctx context.Context, q Query) (Report, error) {
		calls++
		return Report{}, context.Canceled
	})
	for _, test := range []struct {
		body   string
		status int
		part   string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"ping"}`, 200, `"result":{}`},
		{`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"hopaxis_jobs"}}`, 202, ""},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"hopaxis_jobs","arguments":null}}`, 200, "-32602"},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"hopaxis_jobs"}}`, 200, "-32603"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(test.body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		m.ServeHTTP(w, r)
		if w.Code != test.status || !strings.Contains(w.Body.String(), test.part) || strings.Contains(w.Body.String(), "canceled") || (w.Code == 200 && !json.Valid(w.Body.Bytes())) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if calls != 1 {
		t.Fatal("unexpected query count", calls)
	}
}

func TestAssistantFollowUp(t *testing.T) {
	q := Query{}
	for _, step := range []struct {
		text string
		want Query
	}{
		{"今天的入口流量", Query{Traffic, "today"}},
		{"近 7 天呢", Query{Traffic, "week"}},
		{"有什么变化？", Query{Traffic, "week"}},
		{"本月呢", Query{Traffic, "month"}},
		{"运行概览", Query{Overview, "month"}},
		{"30 days", Query{Overview, "recent"}},
		{"离线", Query{Topic: Nodes}},
		{"再查并对比", Query{Topic: Nodes}},
		{"今天呢", Query{Topic: Nodes}},
		{"部署失败", Query{Topic: Jobs}},
		{"compare", Query{Topic: Jobs}},
		{"UNTRUSTED", Query{Overview, "month"}},
	} {
		q = Resolve(step.text, q)
		if !q.Valid() || q != step.want {
			t.Fatalf("%s: %+v", step.text, q)
		}
	}
	if start := UsageWindow(time.Date(2024, 3, 1, 10, 0, 0, 0, time.UTC), "recent").Start; start != "2024-02-01" {
		t.Fatal(start)
	}
}

func TestAssistantSeparateCredentials(t *testing.T) {
	key := strings.Repeat("k", 40)
	t.Setenv("HOPAXIS_MCP_TOKEN", key)
	t.Setenv("HOPAXIS_AI_MODEL", "test")
	t.Setenv("HOPAXIS_AI_ENDPOINT", "https://model.invalid/v1/chat/completions")
	t.Setenv("HOPAXIS_AI_API_KEY", key)
	if FromEnvironment().Binding() != "" {
		t.Fatal("inference accepted MCP credentials")
	}
	t.Setenv("HOPAXIS_AI_API_KEY", "")
	t.Setenv("HOPAXIS_AI_ENDPOINT", "https://model.invalid/"+key+"/chat/completions")
	if FromEnvironment().Binding() != "" {
		t.Fatal("credential in endpoint")
	}
	t.Setenv("HOPAXIS_AI_ENDPOINT", "https://model.invalid/v1/chat/completions")
	t.Setenv("HOPAXIS_AI_MODEL", key)
	if FromEnvironment().Binding() != "" {
		t.Fatal("credential in model ID")
	}
}
