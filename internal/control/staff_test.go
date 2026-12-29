package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/pquerna/otp/totp"
)

const staffCredentials = `{"username":"alice","password":"alice-login-test"}`

func loginStaff(t *testing.T, c webClient, body string) webClient {
	t.Helper()
	_, r := c.call(t, "POST /login", body, 200)
	c.cookie = r.Cookies()[0]
	if c.cookie.Name != cookieName || !c.cookie.HttpOnly || !c.cookie.Secure || c.cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("insecure cookie")
	}
	return c
}

func TestStaffAccess(t *testing.T) {
	_, guest := testFactorServer(t)
	guest.call(t, "GET /staff/me", "", 401)
	admin := guest.login(t)
	for _, name := range []string{"admin", "Admin", "system", "root", "admin ", "staff:bad"} {
		admin.call(t, "POST /staff", `{"username":"`+name+`","role":"observer","password":"alice-login-test"}`, 422)
	}
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	guest.call(t, "POST /login", `{"username":"unknown","password":"testing-credential-2026"}`, 401)
	for range 7 {
		guest.call(t, "POST /login", `{"username":"admin","password":"incorrect"}`, 401)
	}
	alice := loginStaff(t, guest, staffCredentials)
	// A successful login as alice must not clear the admin rate limit.
	guest.call(t, "POST /login", `{"username":"admin","password":"incorrect"}`, 401)
	guest.call(t, "POST /login", factorCredentials(""), 429)
	alice.call(t, "GET /portal/state", "", 401)
	profile, _ := alice.call(t, "GET /staff/me", "", 200)
	if !strings.Contains(string(profile), `"superuser":false`) || !strings.Contains(string(profile), `"username":"alice"`) {
		t.Fatal("staff identity")
	}
	for _, path := range []string{
		"GET /backup", "POST /backup/encrypted", "POST /handoff", "POST /keys",
		"POST /plans", "POST /nodes/a/revoke", "GET /audit", "GET /jobs/id",
		"GET /staff", "POST /staff", "POST /staff/alice/grant", "GET /admin/factor",
		"POST /admin/factor/setup", "GET /plugins", "POST /plugins/manage",
		"POST /maintenance", "GET /notifications", "POST /observe/tests",
		"GET /payments", "GET /commerce/state", "POST /commerce/accounts",
	} {
		alice.call(t, path, "", 403)
	}
	alice.call(t, "GET /observe/history?node=a", "", 200)
	alice.call(t, "GET /nodes/ix/ports?protocol=tcp", "", 200)
	raw, _ := alice.call(t, "GET /state", "", 200)
	var st struct {
		spec.State
		Staff staffProfile
	}
	if json.Unmarshal(raw, &st) != nil || st.Staff.Username != "alice" || len(st.Catalog.Nodes) == 0 || len(st.Nodes) == 0 || len(st.Jobs) > 0 || len(st.History) > 0 || st.Fingerprint != "" {
		t.Fatal("bad observer state")
	}
	fake := alice
	forged := *alice.cookie
	forged.Value = strings.Replace(forged.Value, "alice", "admin", 1)
	fake.cookie = &forged
	fake.call(t, "GET /state", "", 401)
	fake.cookie = &http.Cookie{Name: commerceCookie, Value: alice.cookie.Value}
	fake.call(t, "GET /state", "", 401)
	admin.call(t, "POST /staff/alice/grant", `{"version":1,"role":"custom","permissions":["admin"]}`, 422)
	admin.call(t, "POST /staff/alice/grant", `{"version":1,"role":"custom","permissions":["audit.read"]}`, 200)
	admin.call(t, "POST /staff/alice/disable", `{"version":1}`, 409)
	alice.call(t, "GET /state", "", 401)
	alice = loginStaff(t, guest, staffCredentials)
	alice.call(t, "GET /observe/history?node=a", "", 403)
	alice.call(t, "GET /services/a/endpoints", "", 403)
	raw, _ = alice.call(t, "GET /state", "", 200)
	var filtered spec.State
	if json.Unmarshal(raw, &filtered) != nil || len(filtered.Nodes)+len(filtered.Catalog.Nodes)+len(filtered.History)+len(filtered.Jobs) > 0 {
		t.Fatal("ungranted data")
	}
	raw, _ = alice.call(t, "GET /audit", "", 200)
	var events []struct{ Actor, Action string }
	if err := json.Unmarshal(raw, &events); err != nil {
		t.Fatal(err)
	}
	attributed := false
	for _, e := range events {
		if e.Actor == "staff:alice" && e.Action == "staff_denied" {
			attributed = true
		}
	}
	if !attributed || strings.Contains(string(raw), "alice-login-test") {
		t.Fatal("audit attribution")
	}
	alice.call(t, "POST /logout", "{}", 200)
	alice.call(t, "GET /state", "", 401)
	alice = loginStaff(t, guest, staffCredentials)
	admin.call(t, "POST /staff/alice/disable", `{"version":2}`, 200)
	alice.call(t, "GET /state", "", 401)
	guest.call(t, "POST /login", staffCredentials, 401)
	admin.call(t, "POST /staff/alice/enable", `{"version":3}`, 200)
	alice.call(t, "GET /state", "", 401)
	admin.call(t, "GET /staff", "", 200)
}

func TestStaffFactorAndRevoke(t *testing.T) {
	s, guest := testFactorServer(t)
	admin := guest.login(t)
	raw, _ := admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"auditor"}`, 200)
	var setup struct{ Secret string }
	if json.Unmarshal(raw, &setup) != nil || setup.Secret == "" {
		t.Fatal("missing secret")
	}
	guest.call(t, "POST /login", staffCredentials, 428)
	code, err := totp.GenerateCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimSuffix(staffCredentials, "}") + `,"otp":"` + code + `"}`
	alice := loginStaff(t, guest, body)
	guest.call(t, "POST /login", body, 403)
	for _, path := range []string{"GET /staff", "GET /audit", "GET /state"} {
		raw, _ = admin.call(t, path, "", 200)
		if strings.Contains(string(raw), setup.Secret) || strings.Contains(string(raw), "alice-login-test") || strings.Contains(string(raw), "$2a$") {
			t.Fatal("credential disclosure")
		}
	}
	admin.call(t, "POST /staff/alice/mfa", `{"version":1,"mfa":false}`, 200)
	alice.call(t, "GET /state", "", 401)
	alice = loginStaff(t, guest, staffCredentials)
	alice.call(t, "POST /staff/me/password", `{"current_password":"wrong","password":"new-test-password"}`, 403)
	alice.call(t, "POST /staff/me/password", `{"current_password":"alice-login-test","password":"new-test-password"}`, 200)
	alice.call(t, "GET /staff/me", "", 401)
	guest.call(t, "POST /login", staffCredentials, 401)
	alice = loginStaff(t, guest, `{"username":"alice","password":"new-test-password"}`)
	admin.call(t, "POST /staff/alice/revoke", `{"version":3}`, 200)
	alice.call(t, "GET /state", "", 401)
	admin.call(t, "POST /staff/alice/password", `{"version":4,"password":"alice-login-test"}`, 200)
	alice = loginStaff(t, guest, staffCredentials)
	users, err := readStaff(s.db)
	if err != nil {
		t.Fatal(err)
	}
	a := users["alice"]
	past := time.Now().Add(-time.Minute)
	a.Profile.Expires = &past
	users["alice"] = a
	if err := persist.Save(s.db, staffKey, users); err != nil {
		t.Fatal(err)
	}
	alice.call(t, "GET /state", "", 401)
	guest.call(t, "POST /login", staffCredentials, 401)
}
