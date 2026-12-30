package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/crypto/bcrypt"
)

const accessPassword = "customer-qa-password"

type accessMessage struct{ channel, to, code string }
type accessSite struct {
	*Server
	guest, admin webClient
	delivered    chan accessMessage
	config       accountPolicy
}

func accessJSON(v any) string {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return string(b)
}
func accessRead[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
func accessFixture(t *testing.T) *accessSite {
	t.Helper()
	for _, v := range os.Environ() {
		if key, _, _ := strings.Cut(v, "="); strings.HasPrefix(key, "HOPAXIS_") && !integrationDBKey(t, key) {
			t.Setenv(key, "")
		}
	}
	s, _ := fixture(t)
	guest := testConsole(t, s)
	h := &accessSite{Server: s, guest: guest, admin: guest.login(t), delivered: make(chan accessMessage, 60)}
	if err := persist.Save(s.db, "commerce-config", commerceSettings{Registration: true}); err != nil {
		t.Fatal(err)
	}
	h.config, _ = accessPolicy(s.db)
	s.portalAuth.send = func(_ context.Context, channel, to, msg string) error {
		if strings.Contains(to, "delivery-failed") {
			return errors.New("do not log protocol secrets")
		}
		code := regexp.MustCompile(`[0-9]{8}`).FindString(msg)
		h.delivered <- accessMessage{channel, to, code}
		return nil
	}
	return h
}
func (h *accessSite) save(t *testing.T) {
	t.Helper()
	raw, _ := h.admin.call(t, "POST /commerce/access", accessJSON(map[string]any{"policy": h.config, "signout": true}), 200)
	h.config = accessRead[accountPolicy](t, raw)
}
func (h *accessSite) customer(t *testing.T, email string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(accessPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var user string
	if err = h.db.Update(func(tx *sql.Tx) error { var e error; user, e = commerceCreate(tx, email, hash, ""); return e }); err != nil {
		t.Fatal(err)
	}
	return user
}
func (h *accessSite) loginCustomer(t *testing.T, email string) webClient {
	t.Helper()
	_, res := h.guest.call(t, "POST /portal/login", accessJSON(commerceLogin{Email: email, Password: accessPassword}), 200)
	c := h.guest
	c.cookie = res.Cookies()[0]
	return c
}
func (h *accessSite) waitCode(t *testing.T) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		h.portalAuth.mu.Lock()
		done := h.portalAuth.sending == 0
		h.portalAuth.mu.Unlock()
		if done {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("verification delivery did not finish")
}
func (h *accessSite) resetLimit(key string) {
	h.portalAuth.mu.Lock()
	defer h.portalAuth.mu.Unlock()
	delete(h.portalAuth.attempts, key)
}
func (h *accessSite) sendCode(t *testing.T, c webClient, req securityCodeRequest, want bool) (emailChallenge, *http.Cookie) {
	t.Helper()
	raw, res := c.call(t, "POST /portal/security/code", accessJSON(req), 200)
	state := accessRead[emailChallenge](t, raw)
	if len(state.VerificationID) < 20 || state.VerificationCode != "" {
		t.Fatal("code disclosed or missing receipt")
	}
	h.waitCode(t)
	if want {
		select {
		case m := <-h.delivered:
			if len(m.code) != 8 || bytes.Contains(raw, []byte(m.code)) || m.channel != req.Channel ||
				(req.Channel == "email" && m.to != strings.ToLower(req.Email)) {
				t.Fatal("invalid private delivery")
			}
			state.VerificationCode = m.code
		default:
			t.Fatal("no test delivery")
		}
	} else if len(h.delivered) != 0 {
		t.Fatal("delivered a code to an ineligible address")
	}
	for _, cookie := range res.Cookies() {
		if cookie.Name == portalBrowserCookie {
			return state, cookie
		}
	}
	if c.cookie != nil && c.cookie.Name == portalBrowserCookie {
		return state, c.cookie
	}
	t.Fatal("missing browser proof")
	return state, nil
}
func (h *accessSite) mutateProof(key string, edit func(*portalProof)) {
	h.portalAuth.mu.Lock()
	defer h.portalAuth.mu.Unlock()
	proof := h.portalAuth.proofs[key]
	edit(&proof)
	h.portalAuth.proofs[key] = proof
}
func accessConcurrent(t *testing.T, c webClient, path, body string, n int) []int {
	t.Helper()
	status := make([]int, n)
	var group sync.WaitGroup
	for i := range n {
		group.Go(func() {
			req, e := http.NewRequest("POST", c.base+path, strings.NewReader(body))
			if e != nil {
				t.Error(e)
				return
			}
			req.Header.Set("Content-Type", "application/json")
			if c.cookie != nil {
				req.AddCookie(c.cookie)
			}
			r, e := c.http.Do(req)
			if e != nil {
				t.Errorf("concurrent request failed: %v", e)
				return
			}
			defer r.Body.Close()
			status[i] = r.StatusCode
		})
	}
	group.Wait()
	slices.Sort(status)
	return status
}

func TestPortalRegistrationProof(t *testing.T) {
	h := accessFixture(t)
	h.config.Domains = []string{"Example.Test"}
	h.config.RequireEmail = true
	h.config.Attempts = 2
	h.save(t)
	if h.config.Domains[0] != "example.test" {
		t.Fatal("not normalized")
	}
	h.guest.call(t, "GET /commerce/access", "", 401)
	h.admin.call(t, "POST /commerce/access/mail-test", `{"email":"delivery-failed@example.test"}`, 502)
	h.admin.call(t, "POST /commerce/access/mail-test", `{"email":"test@example.test"}`, 200)
	if m := <-h.delivered; m.code != "" {
		t.Fatal("mail test has authentication value")
	}
	for _, email := range []string{"test@notexample.test", "test@ex.example.test", "test@example.test.example", "alice@test.invalid"} {
		h.guest.call(t, "POST /portal/security/code", accessJSON(securityCodeRequest{Purpose: "register", Email: email}), 422)
	}
	h.config.Subdomains = true
	h.save(t)
	req := securityCodeRequest{Purpose: "register", Email: "New@DEMO.Example.Test", Channel: "email"}
	in := commerceLogin{Email: req.Email, Password: accessPassword}
	h.guest.call(t, "POST /portal/register", accessJSON(in), 403)
	first, cookie := h.sendCode(t, h.guest, req, true)
	browser := h.guest
	browser.cookie = cookie
	browser.call(t, "POST /portal/security/code", accessJSON(req), 429)
	key := securityCodeKey("register", strings.ToLower(req.Email))
	h.resetLimit("resend/" + key)
	second, _ := h.sendCode(t, browser, req, true)
	in.emailChallenge = first
	browser.call(t, "POST /portal/register", accessJSON(in), 403)
	in.emailChallenge = second
	h.guest.call(t, "POST /portal/register", accessJSON(in), 403)
	in.VerificationCode = "wrong"
	for range 2 {
		browser.call(t, "POST /portal/register", accessJSON(in), 403)
	}
	in.emailChallenge = second
	browser.call(t, "POST /portal/register", accessJSON(in), 403)
	h.resetLimit("resend/" + key)
	in.emailChallenge, _ = h.sendCode(t, browser, req, true)
	h.mutateProof(key, func(p *portalProof) { p.Expires = time.Now().Unix() - 1 })
	browser.call(t, "POST /portal/register", accessJSON(in), 403)
	h.resetLimit("resend/" + key)
	in.emailChallenge, _ = h.sendCode(t, browser, req, true)
	if got := accessConcurrent(t, browser, "/portal/register", accessJSON(in), 2); !slices.Equal(got, []int{200, 403}) {
		t.Fatal(got)
	}
	buyer := h.loginCustomer(t, req.Email)
	raw, _ := buyer.call(t, "GET /portal/state", "", 200)
	if !bytes.Contains(raw, []byte(`"email_verified":true`)) {
		t.Fatal("email not verified")
	}
	h.resetLimit("resend/" + key)
	h.sendCode(t, browser, req, false)
	req.Email = "delivery-failed@example.test"
	h.sendCode(t, browser, req, false)
	if e := persist.Save(h.db, "commerce-config", commerceSettings{}); e != nil {
		t.Fatal(e)
	}
	browser.call(t, "POST /portal/security/code", accessJSON(req), 403)
	buyer.call(t, "GET /portal/state", "", 200)
}

func TestPortalPolicyChallenges(t *testing.T) {
	h := accessFixture(t)
	h.config.Captcha = "image"
	h.config.LoginThreshold = 1
	h.config.RegisterChallenge = true
	h.save(t)
	h.customer(t, "person@example.test")
	login := commerceLogin{Email: "person@example.test", Password: "wrong-password"}
	h.guest.call(t, "POST /portal/login", accessJSON(login), 401)
	login.Password = accessPassword
	h.guest.call(t, "POST /portal/login", accessJSON(login), 403)
	issue := func(purpose string) (webClient, portalChallenge) {
		raw, res := h.guest.call(t, "POST /portal/challenge", accessJSON(map[string]string{"purpose": purpose}), 200)
		id := accessRead[struct{ ID string }](t, raw).ID
		c := h.guest
		c.cookie = res.Cookies()[0]
		if h.config.Captcha == "image" {
			raw, _ = c.call(t, "GET /portal/challenge/image/"+id, "", 200)
			if _, e := png.Decode(bytes.NewReader(raw)); e != nil {
				t.Fatal(e)
			}
			// Inject a known test proof in memory, never infer the answer
			// from the challenge and never add a production bypass.
			h.mutateProof("captcha/"+id, func(f *portalProof) { f.Digest = identity.Hash(id + "/04226") })
		}
		return c, portalChallenge{Challenge: id, Answer: "04226"}
	}
	for _, variant := range []string{"purpose", "wrong", "expired", "other", "ok"} {
		purpose := "login"
		if variant == "purpose" {
			purpose = "register"
		}
		c, q := issue(purpose)
		if variant == "wrong" {
			q.Answer = "bad"
		}
		if variant == "expired" {
			h.mutateProof("captcha/"+q.Challenge, func(f *portalProof) { f.Expires = 0 })
		}
		if variant == "other" {
			c = h.guest
		}
		login.portalChallenge = q
		want := 403
		if variant == "ok" {
			want = 200
		}
		c.call(t, "POST /portal/login", accessJSON(login), want)
		if variant == "ok" {
			h.portalAuth.allow("fail/"+identity.Hash("127.0.0.1"), 1, time.Minute)
			c.call(t, "POST /portal/login", accessJSON(login), 403)
		}
	}
	h.portalAuth.verify = func(ctx context.Context, scope, answer string) error {
		if !strings.HasPrefix(scope, "register.") || answer != "cap-token" {
			return problem(403, "wrong scope")
		}
		return nil
	}
	h.config.Captcha = "cap"
	h.save(t)
	c, q := issue("register")
	q.Answer = "cap-token"
	login = commerceLogin{Email: "cap@example.test", Password: accessPassword, portalChallenge: q}
	c.call(t, "POST /portal/register", accessJSON(login), 200)
	c.call(t, "POST /portal/register", accessJSON(login), 403)
	c, q = issue("register")
	h.portalAuth.verify = func(context.Context, string, string) error { return problem(503, "offline") }
	login.portalChallenge = q
	// The existing ten-per-minute endpoint limit continues to apply.
	c.call(t, "POST /portal/register", accessJSON(login), 429)
	h.mu.Lock()
	delete(h.attempts, "portal/127.0.0.1")
	h.mu.Unlock()
	c.call(t, "POST /portal/register", accessJSON(login), 503)
}

func TestPortalCapProtocol(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var in map[string]string
		if r.URL.Path != "/site/siteverify" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&in) != nil || in["secret"] != "cap-private-fixture" {
			t.Error("invalid provider request")
		}
		switch in["response"] {
		case "valid":
			fmt.Fprintf(w, `{"success":true,"action":%q}`, in["action"])
		case "mismatch":
			io.WriteString(w, `{"success":true,"action":"wrong"}`)
		case "offline":
			w.WriteHeader(503)
		default:
			io.WriteString(w, `{"success":false}`)
		}
	}))
	defer server.Close()
	cfg := capSite{Endpoint: server.URL + "/site/", Secret: "cap-private-fixture"}
	for _, response := range []string{"valid", "wrong", "mismatch", "offline"} {
		err := checkCap(t.Context(), server.Client(), cfg, "register.123", response)
		if (err == nil) != (response == "valid") {
			t.Fatalf("unexpected result %s: %v", response, err)
		}
	}
	if requests.Load() != 4 {
		t.Fatal(requests.Load())
	}
	file := filepath.Join(t.TempDir(), "cap.json")
	t.Setenv("HOPAXIS_CAP_FILE", file)
	if err := os.WriteFile(file, []byte(accessJSON(cfg)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCapSite(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readCapSite(); err == nil {
		t.Fatal("accepted insecure configuration")
	}
}
