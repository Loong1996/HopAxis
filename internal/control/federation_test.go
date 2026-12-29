package control

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/federation"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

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
