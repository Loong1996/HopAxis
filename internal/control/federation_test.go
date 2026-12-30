package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/federation"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

func TestCustomerGoogleChallenge(t *testing.T) {
	h := accessFixture(t)
	file := filepath.Join(t.TempDir(), "oidc.json")
	settlementCheck(t, os.WriteFile(file, []byte(`{"origin":"https://portal.test","google":{"client_id":"synthetic","client_secret":"synthetic"}}`), 0600))
	providers, e := federation.Load(file)
	settlementCheck(t, e)
	login := loginServices{providers: providers}
	mux := http.NewServeMux()
	login.routes(h.Server, mux)
	// Only the authorization URL is inspected. No client follows it.
	browser := identity.Random()
	challenge := identity.Random()
	answer := strings.Repeat("x", 8192)
	start := func(status int) *httptest.ResponseRecorder {
		t.Helper()
		in := loginRequest{Provider: "google", Signup: true, portalChallenge: portalChallenge{Challenge: challenge, Answer: answer}}
		r := httptest.NewRequest("POST", "https://portal.test"+federation.Path+"start", strings.NewReader(accessJSON(in)))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: portalBrowserCookie, Value: browser})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("got %d, want %d", w.Code, status)
		}
		return w
	}
	start(403)
	h.config.GoogleRegistration = true
	h.config.RegisterChallenge = true
	h.config.Captcha = "cap"
	settlementCheck(t, persist.Save(h.db, accessPolicyKey, h.config))
	start(403)
	h.portalAuth.verify = func(_ context.Context, binding, proof string) error {
		if binding != "register.synthetic" || proof != answer {
			t.Fatal("wrong challenge")
		}
		return nil
	}
	settlementCheck(t, h.portalAuth.issue("captcha/"+challenge, portalProof{Browser: identity.Hash(browser), Purpose: "register", Channel: "cap", Version: h.config.Revision, Binding: "register.synthetic", Expires: time.Now().Unix() + 60}))
	w := start(200)
	u, err := url.Parse(accessRead[struct{ URL string }](t, w.Body.Bytes()).URL)
	settlementCheck(t, err)
	if u.Host != "accounts.google.com" || u.Query().Get("scope") != "openid email" || u.Query().Get("code_challenge_method") != "S256" {
		t.Fatal("wrong registration scope")
	}
	start(403)
	f, ok := login.pending.take(u.Query().Get("state"), true)
	if !ok || !f.Signup || f.Policy != h.config.Revision {
		t.Fatal("registration policy not bound")
	}
	f.Subject = "synthetic-first"
	f.Email = "new@example.test"
	h.config.Revision++
	settlementCheck(t, persist.Save(h.db, accessPolicyKey, h.config))
	if err = h.finishGoogleSignup(httptest.NewRecorder(), f, loginRequest{Signup: true, Password: accessPassword}); err == nil {
		t.Fatal("accepted stale challenge policy")
	}
}

func TestPortalFactorsAndAccountBinding(t *testing.T) {
	t.Setenv("HOPAXIS_FEDERATION_FILE", "")
	s, _ := fixture(t)
	guest := testConsole(t, s)
	pass := "local-test-password"
	hash, e := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.MinCost)
	if e != nil {
		t.Fatal(e)
	}
	var user string
	if e = s.db.Update(func(tx *sql.Tx) error {
		var err error
		user, err = commerceCreate(tx, "account@local.test", hash, "")
		return err
	}); e != nil {
		t.Fatal(e)
	}
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	credentials := commerceLogin{Email: "account@local.test", Password: pass}
	login := func() webClient {
		_, res := guest.call(t, "POST /portal/login", encode(credentials), 200)
		client := guest
		client.cookie = res.Cookies()[0]
		return client
	}
	client := login()
	previous := login()
	denied := guest
	denied.cookie = client.cookie
	denied.call(t, "GET /state", "", 401)
	guest.call(t, "POST /portal/federation/setup", "{}", 401)
	guest.call(t, "POST /portal/federation/start", `{"provider":"google"}`, 404)
	req := loginRequest{Password: pass}
	raw, _ := client.call(t, "POST /portal/federation/setup", encode(req), 200)
	var setup struct{ Secret string }
	if json.Unmarshal(raw, &setup) != nil || setup.Secret == "" {
		t.Fatal("missing setup key")
	}
	req.Code, e = totp.GenerateCode(setup.Secret, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	raw, _ = client.call(t, "POST /portal/federation/enable", encode(req), 200)
	var codes struct{ Recovery []string }
	if json.Unmarshal(raw, &codes) != nil || len(codes.Recovery) != 8 {
		t.Fatal("missing recovery codes")
	}
	previous.call(t, "GET /portal/state", "", 401)
	guest.call(t, "POST /portal/login", encode(credentials), 403)
	credentials.Code = req.Code
	guest.call(t, "POST /portal/login", encode(credentials), 403)
	credentials.Code = codes.Recovery[0]
	client = login()
	guest.call(t, "POST /portal/login", encode(credentials), 403)
	if e = s.commerceSession(httptest.NewRecorder(), user); e == nil {
		t.Fatal("factor bypass")
	}
	// Simulate the final, already verified OIDC handoff. Provider signature
	// validation is exercised separately with a local issuer and JWKS server.
	s.mu.Lock()
	delete(s.attempts, "portal-otp/"+user)
	s.mu.Unlock()
	l := loginServices{providers: map[string]*federation.Provider{"google": {Origin: "https://portal.test", ID: "google"}}}
	bind := externalFlow{Account: user, Session: identity.Hash(client.cookie.Value), Subject: "opaque-subject", Provider: "google", Expires: time.Now().Add(time.Minute)}
	handoff := func(f externalFlow, ck *http.Cookie) *http.Request {
		key := identity.Random()
		if !l.pending.put(key, f) {
			t.Fatal("store")
		}
		r := httptest.NewRequest("POST", "https://portal.test"+federation.Path+"finish", nil)
		if ck != nil {
			r.AddCookie(ck)
		}
		r.AddCookie(&http.Cookie{Name: flowCookie, Value: key})
		return r
	}
	link := loginRequest{Link: true, Password: pass, Code: codes.Recovery[1]}
	finish := func(r *http.Request, req loginRequest) error { return l.finish(s, httptest.NewRecorder(), r, req) }
	if finish(handoff(bind, nil), link) == nil {
		t.Fatal("bound without portal session")
	}
	r := handoff(bind, client.cookie)
	if e = finish(r, link); e != nil {
		t.Fatal(e)
	}
	if finish(r, link) == nil {
		t.Fatal("handoff replay")
	}
	loginFlow := bind
	loginFlow.Account = ""
	loginFlow.Session = ""
	if finish(handoff(loginFlow, nil), loginRequest{}) == nil {
		t.Fatal("OIDC skipped TOTP")
	}
	if e = finish(handoff(loginFlow, nil), loginRequest{Code: codes.Recovery[2]}); e != nil {
		t.Fatal(e)
	}
	loginFlow.Subject = "unknown"
	if finish(handoff(loginFlow, nil), loginRequest{Code: codes.Recovery[3]}) == nil {
		t.Fatal("unlinked subject accepted")
	}
	loginFlow.Subject = bind.Subject
	if _, e = s.db.Exec("UPDATE commerce_accounts SET enabled=0 WHERE id=?", user); e != nil {
		t.Fatal(e)
	}
	if finish(handoff(loginFlow, nil), loginRequest{Code: codes.Recovery[3]}) == nil {
		t.Fatal("disabled account accepted")
	}
	client.call(t, "GET /portal/state", "", 401)
}

func TestFederationInvalidCallback(t *testing.T) {
	l := loginServices{providers: map[string]*federation.Provider{"telegram": {Origin: "https://portal.test", ID: "telegram"}}}
	for _, tt := range []struct {
		provider, browser string
		expired           bool
	}{
		{"google", "correct", false}, {"telegram", "other", false}, {"telegram", "correct", true},
	} {
		expiry := time.Now().Add(time.Minute)
		if tt.expired {
			expiry = time.Now().Add(-time.Second)
		}
		l.pending.put("state", externalFlow{Provider: tt.provider, Browser: identity.Hash("correct"), Expires: expiry})
		r := httptest.NewRequest("GET", "https://portal.test/api/v2/portal/federation/callback/telegram?state=state&code=local", nil)
		r.SetPathValue("provider", "telegram")
		r.AddCookie(&http.Cookie{Name: flowCookie, Value: tt.browser})
		if l.callback(httptest.NewRecorder(), r) {
			t.Fatal("unexpected callback")
		}
	}
}
