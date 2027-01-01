package assistant

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestManagedModelDestinations(t *testing.T) {
	for _, v := range []struct {
		input string
		local bool
		want  string
	}{
		{"https://example.test", false, "https://example.test/v1/chat/completions"},
		{"https://example.test/custom/v1/", false, "https://example.test/custom/v1/chat/completions"},
		{"http://[::1]:8100/v1/chat/completions", true, "http://[::1]:8100/v1/chat/completions"},
		{"https://127.0.0.1:8055", true, "https://127.0.0.1:8055/v1/chat/completions"},
	} {
		if got, ok := ModelEndpoint("", v.input, v.local); !ok || got != v.want {
			t.Fatalf("%s → %q", v.input, got)
		}
	}
	if _, ok := ModelEndpoint("openai", "", false); !ok {
		t.Fatal("preset")
	}
	if _, ok := ModelEndpoint("openai", "https://custom.test", false); ok {
		t.Fatal("ambiguous preset")
	}
	for _, input := range []string{"http://model.example.com", "https://a:b@example.com", "https://example.test?token=test", "https://example.test#redirect", "https://example.test/abc/../v1", "https://example.test/%2fsecret", "https://[::ffff:127.0.0.1]", "http://127.0.0.1:80", "https://10.1.1.1", "http://localhost:8080", "https://169.254.169.254", "https://192.0.2.1", "https://[fc00::1]", "https://[fe80::2]", "https://127.1", "https://2130706433", "https://0.0.0.0", "https://example.test:4443", "https://example.test:", "https://example.test/.."} {
		for _, local := range []bool{false, true} {
			if _, ok := ModelEndpoint("", input, local); ok {
				t.Error(input, local)
			}
		}
	}
	if _, ok := ModelEndpoint("", "http://127.0.0.1:8100", false); ok {
		t.Fatal("missing local consent")
	}
	for _, ip := range []string{"127.0.0.1", "::1", "10.0.1.1", "::ffff:10.1.1.1", "192.0.2.1", "100.64.0.1", "169.254.169.254", "2001:db8::1", "2002::1", "64:ff9b::7f00:1"} {
		if modelPublic(netip.MustParseAddr(ip)) {
			t.Error(ip)
		}
	}
}
func TestManagedModelPrivateBoundary(t *testing.T) {
	t.Setenv("HOPAXIS_AI_API_KEY", "legacy-private-secret")
	t.Setenv("HOPAXIS_MCP_TOKEN", "independent-secret")
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("keyless authorization header")
		}
		if r.Method == "GET" {
			fmt.Fprint(w, `{"data":[{"id":"legacy-private-secret"},{"id":"other-credential"},{"id":"independent-secret"},{"id":"model"}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"max_tokens":8`) || !strings.Contains(string(b), `"content":"OK"`) {
			t.Error("probe size")
		}
		http.Redirect(w, r, "/unexpected", 307)
	}))
	defer s.Close()
	endpoint, _ := ModelEndpoint("", s.URL, true)
	g := Generation{Model: "model", Temperature: 0.6, MaxTokens: 512}
	provider := func(key string) Provider {
		return NewManaged("web-a", "revision", "name", endpoint, key, g, true, []string{"other-credential"})
	}
	for _, key := range []string{"legacy-private-secret", "independent-secret", "a b", "hamcp_abcdefgh"} {
		if provider(key).Binding() != "" {
			t.Error("accepted invalid key")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("implicit request")
	}
	p := provider("")
	models, e := p.Models(t.Context())
	if e != nil || len(models) != 1 || models[0] != "model" {
		t.Fatal("filtering", e)
	}
	if e = p.Probe(t.Context()); e == nil || calls.Load() != 2 {
		t.Fatal("redirect was followed")
	}
}
