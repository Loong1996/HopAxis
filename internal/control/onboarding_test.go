package control

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestOnboardingIdentity(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	const path = " /onboarding/a"
	guest.call(t, "GET"+path, "", 401)
	guest.call(t, "POST"+path, "{}", 401)
	admin.call(t, "POST"+path, "{}", 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	key, _ := admin.call(t, "POST /keys", `{"name":"onboarding","scope":"write"}`, 200)
	var credential struct{ Token string }
	if json.Unmarshal(key, &credential) != nil || credential.Token == "" {
		t.Fatal("missing test API key")
	}
	scoped := guest
	scoped.token = credential.Token
	scoped.call(t, "GET"+path, "", 403)
	scoped.call(t, "POST"+path, "{}", 403)
	admin.call(t, "GET /onboarding/missing", "", 404)
	admin.call(t, "POST"+path, `{"token":"forbidden"}`, 400)
	api := func(req *onboardingReview, code int) onboardingState {
		t.Helper()
		method, body := "GET", ""
		if req != nil {
			b, _ := json.Marshal(req)
			method, body = "POST", string(b)
		}
		b, _ := admin.call(t, method+path, body, code)
		var v onboardingState
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		if req == nil && (strings.Contains(string(b), `"token"`) || strings.Contains(string(b), "CERTIFICATE")) {
			t.Fatal("secret in status")
		}
		return v
	}
	v := api(nil, 200)
	if v.Phase != "new" || v.Fingerprint != s.Fingerprint() {
		t.Fatal("unexpected initial state")
	}
	issue := onboardingReview{Action: "issue", Review: v.Review}
	first := api(&issue, 200)
	if first.Token == "" || first.Phase != "pending" || first.ExpiresAt == nil || time.Until(*first.ExpiresAt) > 10*time.Minute {
		t.Fatal("invalid initial token")
	}
	api(&issue, 409)
	api(&onboardingReview{Action: "issue", Review: first.Review}, 409)
	api(&onboardingReview{Action: "rotate", Review: first.Review}, 422)
	next := api(&onboardingReview{Action: "rotate", Review: first.Review, Revoke: true, ConfirmID: "a"}, 200)
	if next.Token == first.Token || next.Token == "" {
		t.Fatal("credential not rotated")
	}
	csr, _, _ := identity.CSR("a", "")
	req := spec.Enrollment{ID: "a", Token: first.Token, CSR: csr}
	if _, err := s.enroll(req); err == nil {
		t.Fatal("superseded token accepted")
	}
	req.Token = next.Token
	cert, err := s.enroll(req)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := parse(cert)
	if err != nil {
		t.Fatal(err)
	}
	v = api(nil, 200)
	if v.Phase != "registered" || v.Online || v.LastSeen != nil || v.NodeKey != identity.Fingerprint(peer) {
		t.Fatal("CSR mistaken for heartbeat")
	}
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"maint-v1"}, Version: "dev"}}
	if _, err = s.exchange(peer, report); err != nil {
		t.Fatal(err)
	}
	v = api(nil, 200)
	if v.Phase != "online" || !v.Online || v.LastSeen == nil {
		t.Fatal("missing heartbeat")
	}
	if err = s.queueMaintenance(maintRequest{Action: "proxy", Nodes: []string{"a"}, Proxy: "direct"}); err != nil {
		t.Fatal(err)
	}
	replace := onboardingReview{Action: "replace", Review: v.Review, ConfirmID: "ix", Revoke: true, Reuse: true}
	api(&replace, 422)
	replace.ConfirmID, replace.Reuse = "a", false
	api(&replace, 422)
	replace.Reuse, replace.Revoke = true, false
	api(&replace, 422)
	api(&onboardingReview{Action: "revoke", Review: v.Review, ConfirmID: "a"}, 422)
	if _, err = s.exchange(peer, report); err != nil {
		t.Fatal("failed review altered enrollment")
	}
	replace.Revoke = true
	fresh := api(&replace, 200)
	api(&replace, 409)
	if fresh.Token == "" || fresh.Token == next.Token || fresh.Online || fresh.LastSeen != nil || fresh.NodeKey != "" {
		t.Fatal("prior identity leaked into replacement")
	}
	if _, err = s.exchange(peer, report); err == nil {
		t.Fatal("old identity can exchange")
	}
	if _, err = s.enroll(req); err == nil {
		t.Fatal("reused old token")
	}
	queue, _ := admin.call(t, "GET /maintenance", "", 200)
	if !strings.Contains(string(queue), "revoked") {
		t.Fatal("pending maintenance survived")
	}
	revoked := api(&onboardingReview{Action: "revoke", Review: fresh.Review, Revoke: true, ConfirmID: "a"}, 200)
	if revoked.Phase != "revoked" || revoked.Token != "" {
		t.Fatal("unexpected revoke result")
	}
	api(&onboardingReview{Action: "issue", Review: revoked.Review}, 409)
	api(&onboardingReview{Action: "restore", Review: revoked.Review, ConfirmID: "a"}, 422)
	replacement := api(&onboardingReview{Action: "restore", Review: revoked.Review, ConfirmID: "a", Reuse: true}, 200)
	req.Token = fresh.Token
	if _, err = s.enroll(req); err == nil {
		t.Fatal("revoked unused token accepted")
	}
	audit, _ := admin.call(t, "GET /audit", "", 200)
	for _, key := range []string{first.Token, next.Token, fresh.Token, replacement.Token} {
		if strings.Contains(string(audit), key) || strings.Contains(string(audit), identity.Hash(key)) {
			t.Fatal("credential leaked in audit")
		}
	}
	// A fresh Node, empty data directory, real TLS pin, CSR and signed exchange.
	dir := t.TempDir()
	opts := node.Options{ID: "a", Controller: strings.TrimSuffix(admin.base, "/api/v2"), Fingerprint: replacement.Fingerprint, Version: "dev",
		TokenFile: filepath.Join(dir, "token"), ProxyFile: filepath.Join(dir, "proxy"), Driver: driver.Options{DataDir: filepath.Join(dir, "node")}}
	for path, body := range map[string]string{opts.TokenFile: replacement.Token, opts.ProxyFile: "direct"} {
		if err = os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- node.Run(ctx, opts) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for ctx.Err() == nil {
		st := api(nil, 200)
		if st.Online {
			if st.NodeKey == "" || st.NodeKey == v.NodeKey || st.Version != "dev" || st.Catalog != v.Catalog {
				t.Fatal("incorrect replacement state")
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("no authenticated heartbeat")
}

func TestOnboardingExpiry(t *testing.T) {
	s, _ := fixture(t)
	if _, err := s.db.Exec("INSERT INTO nodes(id,token,expires) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET token=excluded.token,expires=excluded.expires", "a", identity.Hash("expired"), time.Now().Unix()-1); err != nil {
		t.Fatal(err)
	}
	st, err := s.onboarding("a", nil)
	if err != nil || st.Phase != "expired" || st.Online {
		t.Fatal("expiry undetected", err)
	}
	csr, _, _ := identity.CSR("a", "")
	if _, err = s.enroll(spec.Enrollment{ID: "a", Token: "expired", CSR: csr}); err == nil {
		t.Fatal("expired token accepted")
	}
}

func TestOnboardingRestoresAssignmentOnce(t *testing.T) {
	s, c := fixture(t)
	old := join(t, s, "a")
	c.Templates = []spec.Template{{ID: "t", Paths: []spec.Path{{Entry: "a"}}, Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "t", Port: 15001, Target: "127.0.0.1:15002"}}
	job := submit(t, s, c, 1)
	if job.Status != "pending" {
		t.Fatal("expected active deployment")
	}
	st, err := s.onboarding("a", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := onboardingReview{Action: "replace", Review: st.Review, ConfirmID: "a", Reuse: true, Revoke: true}
	if _, err = s.onboarding("a", &req); err == nil {
		t.Fatal("replaced during deployment")
	}
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native"}}}
	reply, err := s.exchange(old, report)
	if err != nil || reply.Target == nil {
		t.Fatal("old identity lost its assignment", err)
	}
	target := reply.Target
	report.Applied, report.Operation = target.Generation, target.Operation
	if _, err = s.exchange(old, report); err != nil {
		t.Fatal(err)
	}
	if _, err = s.onboarding("a", &req); err == nil {
		t.Fatal("stale catalog review accepted")
	}
	st, err = s.onboarding("a", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Review = st.Review
	results := make(chan onboardingState, 2)
	for range 2 {
		go func() { out, _ := s.onboarding("a", &req); results <- out }()
	}
	a, b := <-results, <-results
	if (a.Token != "") == (b.Token != "") {
		t.Fatal("expected one successful replacement")
	}
	csr, _, _ := identity.CSR("a", "")
	cert, err := s.enroll(spec.Enrollment{ID: "a", CSR: csr, Token: a.Token + b.Token})
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := parse(cert)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.exchange(old, report); err == nil {
		t.Fatal("old certificate still accepted after replacement")
	}
	reply, err = s.exchange(replacement, spec.Report{Status: report.Status})
	if err != nil || reply.Target == nil || reply.Target.Generation != target.Generation || len(reply.Target.Listeners) != 1 || reply.Target.Listeners[0].Port != 15001 {
		t.Fatal("lost assignment during replacement", err)
	}
}
