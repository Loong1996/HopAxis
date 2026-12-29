package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

const adminTestPass = "testing-credential-2026"

func factorCredentials(code string) string {
	b, _ := json.Marshal(map[string]string{"password": adminTestPass, "otp": code})
	return string(b)
}

func testFactorServer(t *testing.T) (*Server, webClient) {
	t.Helper()
	s, _ := fixture(t)
	// Keep the repetitive HTTP negative cases inexpensive under -race.
	hash, err := bcrypt.GenerateFromPassword([]byte(adminTestPass), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	s.auth.PasswordHash = hash
	return s, testConsole(t, s)
}

func TestAdminFactorLifecycle(t *testing.T) {
	s, guest := testFactorServer(t)
	guest.call(t, "GET /admin/factor", "", 401)
	admin := guest.login(t)
	other := guest.login(t)
	key, _ := other.call(t, "POST /keys", `{"name":"test","scope":"write"}`, 200)
	var cred struct{ Token string }
	if json.Unmarshal(key, &cred) != nil || cred.Token == "" {
		t.Fatal("missing API key")
	}
	writer := other
	writer.token = cred.Token
	writer.call(t, "GET /admin/factor", "", 403)
	writer.call(t, "POST /admin/factor/setup", factorCredentials(""), 403)
	other.call(t, "POST /admin/factor/setup", `{"password":"wrong"}`, 403)
	raw, _ := admin.call(t, "POST /admin/factor/setup", factorCredentials(""), 200)
	var setup struct{ Secret, Ticket string }
	if json.Unmarshal(raw, &setup) != nil || setup.Ticket == "" || setup.Secret == "" {
		t.Fatal("setup failed")
	}
	f, e := readAdminFactor(s.db)
	if e != nil || f.Mode != "disabled" || f.Secret != "" {
		t.Fatal("persisted unverified credential", e)
	}
	otp, e := totp.GenerateCode(setup.Secret, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	req := `{"otp":"` + otp + `","ticket":"` + setup.Ticket + `"}`
	other.call(t, "POST /admin/factor/enable", req, 403)
	admin.call(t, "POST /admin/factor/enable", strings.Replace(req, otp, "wrong", 1), 403)
	raw, _ = admin.call(t, "POST /admin/factor/enable", req, 200)
	var codes struct{ Recovery []string }
	if json.Unmarshal(raw, &codes) != nil || len(codes.Recovery) != 8 {
		t.Fatal("invalid backup codes")
	}
	other.call(t, "GET /state", "", 401)
	admin.call(t, "POST /admin/factor/enable", req, 409)
	for _, path := range []string{"GET /state", "GET /audit", "GET /admin/factor"} {
		raw, _ = admin.call(t, path, "", 200)
		for _, secret := range append(codes.Recovery, setup.Secret, setup.Ticket, identity.Hash(codes.Recovery[0])) {
			if strings.Contains(string(raw), secret) {
				t.Fatal("secret disclosure", path)
			}
		}
	}
	f, e = readAdminFactor(s.db)
	if e != nil || len(f.Recovery) != 8 || f.Recovery[0] != identity.Hash(codes.Recovery[0]) {
		t.Fatal("recovery hashes invalid")
	}
	guest.call(t, "POST /login", `{"password":"wrong"}`, 401)
	for _, x := range []struct {
		status int
		proof  string
	}{{428, ""}, {403, otp}, {403, "bad"}} {
		_, resp := guest.call(t, "POST /login", factorCredentials(x.proof), x.status)
		if len(resp.Cookies()) != 0 {
			t.Fatal("session issued on failure")
		}
	}
	_, resp := guest.call(t, "POST /login", factorCredentials(codes.Recovery[0]), 200)
	recovery := guest
	recovery.cookie = resp.Cookies()[0]
	guest.call(t, "POST /login", factorCredentials(codes.Recovery[0]), 403)
	recovery.call(t, "POST /admin/factor/disable", factorCredentials(codes.Recovery[0]), 403)
	recovery.call(t, "POST /admin/factor/disable", strings.Replace(factorCredentials(codes.Recovery[1]), adminTestPass, "bad", 1), 403)
	raw, _ = recovery.call(t, "POST /admin/factor/rotate", factorCredentials(codes.Recovery[1]), 200)
	var next struct{ Recovery []string }
	if json.Unmarshal(raw, &next) != nil || len(next.Recovery) != 8 {
		t.Fatal("rotation failed")
	}
	admin.call(t, "GET /state", "", 401)
	guest.call(t, "POST /login", factorCredentials(codes.Recovery[2]), 403)
	_, newSession := guest.call(t, "POST /login", factorCredentials(next.Recovery[0]), 200)
	sibling := guest
	sibling.cookie = newSession.Cookies()[0]
	recovery.call(t, "POST /admin/factor/disable", factorCredentials(next.Recovery[1]), 200)
	sibling.call(t, "GET /state", "", 401)
	recovery.call(t, "GET /admin/factor", "", 200)
	f, e = readAdminFactor(s.db)
	if e != nil || f.Mode != "disabled" || len(f.Recovery) != 0 || f.Secret != "" {
		t.Fatal("disable did not erase factor")
	}
	guest.login(t)
}

func TestAdminFactorConcurrentLogin(t *testing.T) {
	s, _ := testFactorServer(t)
	secret, e := totp.Generate(totp.GenerateOpts{Issuer: "HopAxis", AccountName: "admin"})
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	f := adminFactor{Mode: "enabled", Secret: secret.Secret(), LastStep: now.Unix()/30 - 1}
	codes := f.issueCodes()
	if err := persist.Save(s.db, adminFactorKey, f); err != nil {
		t.Fatal(err)
	}
	otp, e := totp.GenerateCode(f.Secret, now)
	if e != nil {
		t.Fatal(e)
	}
	handler := s.Handler()
	for _, proof := range []string{otp, codes[0]} {
		results := make(chan int, 2)
		for range 2 {
			go func() {
				w := httptest.NewRecorder()
				r := httptest.NewRequest(http.MethodPost, "https://localhost/api/v2/login", strings.NewReader(factorCredentials(proof)))
				r.Header.Set("Content-Type", "application/json")
				handler.ServeHTTP(w, r)
				results <- w.Code
			}()
		}
		a, b := <-results, <-results
		if min(a, b) != 200 || max(a, b) != 403 {
			t.Fatalf("racing logins %d %d", a, b)
		}
	}
	got, err := readAdminFactor(s.db)
	if err != nil || got.LastStep != now.Unix()/30 || len(got.Recovery) != 7 {
		t.Fatal("lost proof consumption", err)
	}
	if err := persist.Save(s.db, adminFactorKey, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if s.confirmAdminLogin("loopback", "") == nil {
		t.Fatal("malformed factor bypassed login")
	}
}

func TestAdminFactorExpiredOrReplacedSetup(t *testing.T) {
	s, guest := testFactorServer(t)
	admin := guest.login(t)
	var setup flowStore
	session := identity.Hash(admin.cookie.Value)
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "HopAxis", AccountName: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	otp, err := totp.GenerateCode(key.Secret(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ticket := identity.Random()
	body, _ := json.Marshal(map[string]string{"otp": otp, "ticket": ticket})
	for _, flow := range []externalFlow{
		{Nonce: key.Secret(), Verifier: identity.Hash(ticket), Expires: time.Now().Add(-time.Minute)},
		{Nonce: key.Secret(), Verifier: identity.Hash(identity.Random()), Expires: time.Now().Add(time.Minute)},
	} {
		setup.put(session, flow)
		r := httptest.NewRequest(http.MethodPost, "https://localhost/api/v2/admin/factor/enable", strings.NewReader(string(body)))
		r.AddCookie(admin.cookie)
		if _, e := s.manageAdminFactor(&setup, r, "enable"); e == nil {
			t.Fatal("invalid setup accepted")
		}
		if f, e := readAdminFactor(s.db); e != nil || f.Mode != "disabled" {
			t.Fatal("invalid setup affected login")
		}
	}
	guest.login(t)
}
