package control

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Exercise the real HTTP mux and TLS policy. Cookies are deliberately attached
// by each test so that a revoked session can be replayed after logout.
type webClient struct {
	base   string
	http   *http.Client
	cookie *http.Cookie
	token  string
}

// httptest.StartTLS installs its own certificate if Certificates is empty,
// even when a dynamic certificate provider was configured.
func testTLSConfig(t *testing.T, s *Server) *tls.Config {
	t.Helper()
	cfg := s.TLSConfig()
	if cfg.GetCertificate != nil {
		cert, err := cfg.GetCertificate(nil)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Certificates = []tls.Certificate{*cert}
	}
	return cfg
}

func testConsole(t *testing.T, s *Server) webClient {
	t.Helper()
	server := httptest.NewUnstartedServer(s.Handler())
	server.TLS = testTLSConfig(t, s)
	server.StartTLS()
	t.Cleanup(server.Close)
	root, err := s.auth.Root.Root()
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: root, MinVersion: tls.VersionTLS13}}
	t.Cleanup(tr.CloseIdleConnections)
	return webClient{base: server.URL + "/api/v2", http: &http.Client{Transport: tr, Timeout: 15 * time.Second}}
}

func (c webClient) call(t *testing.T, endpoint, body string, want int, options ...func(*http.Request)) ([]byte, *http.Response) {
	t.Helper()
	method, path, ok := strings.Cut(endpoint, " ")
	if !ok {
		t.Fatal("method required")
	}
	req, err := http.NewRequest(method, c.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, set := range options {
		set(req)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s = %d, want %d", endpoint, resp.StatusCode, want)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%s must not be cached", endpoint)
	}
	if want >= 400 {
		var problem struct{ Error string }
		if json.Unmarshal(b, &problem) != nil || problem.Error == "" {
			t.Fatalf("%s missing JSON error", endpoint)
		}
	}
	return b, resp
}

func (c webClient) login(t *testing.T) webClient {
	t.Helper()
	_, r := c.call(t, "POST /login", `{"password":"testing-credential-2026"}`, 200)
	cookies := r.Cookies()
	if len(cookies) != 1 {
		t.Fatal("expected one session cookie")
	}
	ck := cookies[0]
	if ck.Name != cookieName || !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" || ck.Domain != "" || ck.MaxAge <= 0 || ck.Value == "" {
		t.Fatal("unexpected session cookie policy")
	}
	c.cookie = ck
	return c
}

func TestHTTPSessionsAndKeyScopes(t *testing.T) {
	s, catalog := fixture(t)
	guest := testConsole(t, s)
	for _, endpoint := range []string{"GET /state", "GET /backup", "GET /audit", "POST /plans", "POST /keys", "POST /nodes/a/enroll"} {
		guest.call(t, endpoint, "", 401)
	}
	guest.call(t, "POST /login", `{"password":"incorrect"}`, 401)
	guest.call(t, "POST /login", `{}`, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	admin := guest.login(t)
	for _, body := range []string{"{", `{"revision":1}`, `{"revision":1,"catalog":{},"extra":true}`, `{"revision":1,"catalog":{}} {}`} {
		admin.call(t, "POST /plans", body, 400)
	}
	admin.call(t, "POST /keys", `{"name":"sample","scope":"admin"}`, 400)
	issue := func(scope string) (webClient, string) {
		t.Helper()
		b, _ := admin.call(t, "POST /keys", `{"name":"integration","scope":"`+scope+`"}`, 200)
		var answer struct {
			Token string
			Key   spec.APIKey
		}
		if json.Unmarshal(b, &answer) != nil || answer.Token == "" || answer.Key.ID == "" || answer.Key.Scope != scope {
			t.Fatal("missing API credential")
		}
		client := guest
		client.token = answer.Token
		return client, answer.Key.ID
	}
	reader, id := issue("read")
	writer, _ := issue("write")
	for _, client := range []webClient{reader, writer} {
		b, _ := client.call(t, "GET /state", "", 200)
		var state spec.State
		if json.Unmarshal(b, &state) != nil || state.Revision != 1 || state.Fingerprint != "" || len(state.Keys) != 0 || state.Controller != "" {
			t.Fatal("unexpected scoped state")
		}
		for _, endpoint := range []string{"GET /backup", "GET /audit", "POST /keys", "DELETE /keys/" + id, "POST /nodes/a/enroll", "POST /nodes/a/revoke", "POST /logout"} {
			client.call(t, endpoint, "", 403)
		}
	}
	for _, endpoint := range []string{"POST /plans", "POST /plans/id/apply", "POST /jobs/id/cancel", "POST /history/1/preview"} {
		reader.call(t, endpoint, "{}", 403)
	}
	// An explicit bearer credential must not inherit ambient browser privileges.
	reader.cookie = admin.cookie
	reader.call(t, "GET /backup", "", 403)
	admin.call(t, "DELETE /keys/"+id, "", 403, func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.invalid") })
	admin.call(t, "DELETE /keys/"+id, "", 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	reader.call(t, "GET /state", "", 200)
	catalog.Nodes[0].Name = "updated"
	request, err := json.Marshal(map[string]any{"revision": 1, "catalog": catalog})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := writer.call(t, "POST /plans", string(request), 200)
	var preview spec.Preview
	if json.Unmarshal(b, &preview) != nil || preview.ID == "" {
		t.Fatal("missing preview")
	}
	path := "POST /plans/" + preview.ID + "/apply"
	admin.call(t, path, "{}", 409)
	writer.call(t, path, "{", 400)
	writer.call(t, path, `{"unexpected":true}`, 400)
	writer.call(t, path, "{}", 200)
	join(t, s, "a")
	writer.call(t, "POST /plans", `{"revision":2,"catalog":{}}`, 403)
	b, _ = admin.call(t, "GET /audit", "", 200)
	if !bytes.Contains(b, []byte("create_key")) || bytes.Contains(b, []byte(reader.token)) || bytes.Contains(b, []byte(writer.token)) {
		t.Fatal("audit does not redact credentials")
	}
	b, r := admin.call(t, "GET /backup", "", 200)
	if !bytes.HasPrefix(b, []byte("SQLite format 3\x00")) || !strings.HasPrefix(r.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatal("missing SQLite backup")
	}
	admin.call(t, "DELETE /keys/"+id, "", 200)
	reader.call(t, "GET /state", "", 401)
	admin.call(t, "POST /logout", "{}", 200)
	admin.call(t, "GET /state", "", 401)
	writer.call(t, "GET /state", "", 200)
}

func TestHTTPNodeIdentityIsIndependentOfAdminSessions(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	for _, c := range []webClient{guest, admin} {
		c.call(t, "POST /node/exchange", "{}", 403)
		c.call(t, "POST /node/renew", "{}", 403)
		c.call(t, "POST /node/enroll", "{}", 403)
	}
	b, _ := admin.call(t, "POST /nodes/a/enroll", "{}", 200)
	var token struct{ Token string }
	if json.Unmarshal(b, &token) != nil || token.Token == "" {
		t.Fatal("missing enrollment token")
	}
	csr, priv, e := identity.CSR("a", "")
	if e != nil {
		t.Fatal(e)
	}
	data, e := json.Marshal(spec.Enrollment{ID: "a", CSR: csr, Token: token.Token})
	if e != nil {
		t.Fatal(e)
	}
	b, _ = guest.call(t, "POST /node/enroll", string(data), 200)
	var pair identity.Pair
	if e = json.Unmarshal(b, &pair); e != nil {
		t.Fatal(e)
	}
	pair.Key = priv
	cert, e := pair.TLS()
	if e != nil {
		t.Fatal(e)
	}
	tr := guest.http.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.Certificates = []tls.Certificate{cert}
	t.Cleanup(tr.CloseIdleConnections)
	node := webClient{base: guest.base, http: &http.Client{Transport: tr, Timeout: 15 * time.Second}}
	node.call(t, "GET /state", "", 401)
	node.call(t, "POST /node/exchange", `{"status":{"id":"ix"}}`, 400)
	report := `{"status":{"id":"a"}}`
	node.call(t, "POST /node/exchange", report, 200)
	guest.call(t, "POST /node/enroll", string(data), 403)
	admin.call(t, "POST /nodes/a/revoke", "{}", 200)
	// Reusing a verified TLS session must not let a revoked identity through.
	node.call(t, "POST /node/exchange", report, 403)
	node.call(t, "POST /node/renew", string(data), 403)
}
