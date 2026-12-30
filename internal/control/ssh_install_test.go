package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/sshinstall"
)

func TestSSHDisabledAndNoCredentialEcho(t *testing.T) {
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	const secret = "login-value-never-logged"
	body := `{"version":"dev","digest":"abc","authorized":true,"rows":[{"node":"a","target":"a","credentials":{"host":{"password":"` + secret + `"}}}]}`
	for _, path := range []string{"GET /ssh-installs", "GET /onboarding/unused?discovery=1"} {
		admin.call(t, path, "", 200)
	}
	admin.call(t, "GET /onboarding/unused", "", 404)
	admin.call(t, "POST /ssh-installs/preview", body, 403)
	admin.call(t, "POST /ssh-installs/preview", body, 403, func(r *http.Request) { r.Header.Set("Origin", "https://not-our-controller.invalid") })
	admin.call(t, "POST /ssh-installs/apply", `{"confirm":true,"review":"no","rows":[{"node":"a","credentials":{"host":{"password":"`+secret+`"}}}]}`, 409)
	admin.call(t, "POST /ssh-installs/preview", `{"rows":[],"command":"invalid"}`, 400)
	for _, path := range []string{"GET /ssh-installs", "GET /audit", "GET /state"} {
		b, _ := admin.call(t, path, "", 200)
		if strings.Contains(string(b), secret) {
			t.Fatal("secret was retained")
		}
	}
}

func TestSSHQueueScopeAndCancel(t *testing.T) {
	selectFixtureStore(t)
	dir := t.TempDir()
	hosts := filepath.Join(dir, "hosts.json")
	g := sshinstall.Grant{ID: "approved", Node: "a", User: "root", Host: "127.0.0.1", Port: 12345,
		Fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32)), KernelActions: "install"}
	p := sshinstall.Policy{Parallel: 1, Hosts: []sshinstall.Grant{g}}
	raw, _ := json.Marshal(p)
	if e := os.WriteFile(hosts, raw, 0600); e != nil {
		t.Fatal(e)
	}
	s, err := Open(Options{DataDir: filepath.Join(dir, "data"), SSHTargets: hosts, Version: "dev", Password: "testing-credential-2026"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	submit(t, s, spec.Catalog{Nodes: []spec.Node{{ID: "a", Address: "192.0.2.19"}}}, 0)
	guest := testConsole(t, s)
	admin := guest.login(t)
	other := guest.login(t)
	state, err := s.onboarding("a", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Occupy all network slots. These checks exercise the real mux, writer
	// and queue without ever dialing an SSH server.
	s.remote.slots <- struct{}{}
	defer func() { <-s.remote.slots }()
	check := sshReview{
		ID: identity.Random(), Version: "dev", Digest: strings.Repeat("a", 64), Fingerprint: s.fingerprint,
		Rows: []sshItem{{Node: "a", Target: g.ID, Mode: "native", KernelActions: "install", Controller: "https://control.test:9810",
			review: state.Review, proxyHash: identity.Hash("")}},
		Expires: time.Now().Add(time.Minute), scope: packageHash(p), session: identity.Hash(admin.cookie.Value)}
	s.mu.Lock()
	s.remote.checks[check.ID] = check
	s.mu.Unlock()
	const secret = "only-supplied-at-the-prompt"
	body := `{"confirm":true,"allow_local":true,"review":"` + check.ID + `","rows":[{"node":"a","credentials":{"host":{"password":"` + secret + `"}}}]}`
	const endpoint = "POST /ssh-installs/apply"
	other.call(t, endpoint, body, 409)
	admin.call(t, endpoint, strings.Replace(body, `"allow_local":true`, `"allow_local":false`, 1), 422)
	admin.call(t, endpoint, strings.Replace(body, `"node":"a"`, `"node":"ix"`, 1), 409)
	v, _ := admin.call(t, endpoint, body, 200)
	var reply struct {
		Tasks []sshTask `json:"tasks"`
	}
	if e := json.Unmarshal(v, &reply); e != nil || len(reply.Tasks) != 1 || reply.Tasks[0].Status != "queued" {
		t.Fatal("not queued")
	}
	task := reply.Tasks[0]
	replay, _ := admin.call(t, endpoint, body, 200)
	if string(v) != string(replay) {
		t.Fatal("duplicate request did not refer to the existing task")
	}
	admin.call(t, endpoint, strings.Replace(body, `"node":"a"`, `"node":"ix"`, 1), 409)
	admin.call(t, "POST /nodes/a/enroll", "{}", 409)
	admin.call(t, "POST /nodes/a/revoke", "{}", 409)
	admin.call(t, "POST /onboarding/a", `{"action":"issue","review":"`+state.Review+`"}`, 409)
	admin.call(t, "POST /plans", `{"revision":1,"catalog":{"nodes":[]}}`, 409)
	admin.call(t, "POST /ssh-installs/"+task.ID+"/cancel", `{"node":"other"}`, 404)
	admin.call(t, "POST /ssh-installs/"+task.ID+"/cancel", `{"node":"a"}`, 200)
	until := time.Now().Add(3 * time.Second)
	for {
		index, e := pendingSSH(s.db)
		if e != nil {
			t.Fatal(e)
		}
		if len(index) == 0 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("cancellation did not release reservation")
		}
		time.Sleep(5 * time.Millisecond)
	}
	records, e := loadSSHTasks(s.db)
	if e != nil || len(records) != 1 || records[0].Status != "cancelled" || len(records[0].Steps) != 3 {
		t.Fatal("cancelled work ran")
	}
	b, _ := json.Marshal(records)
	if strings.Contains(string(b), secret) {
		t.Fatal("credentials persisted")
	}
	public, _ := admin.call(t, "GET /ssh-installs", "", 200)
	for _, term := range []string{secret, "IssueHash", "HostID", "private_key"} {
		if strings.Contains(string(public), term) {
			t.Fatal("private task metadata returned")
		}
	}
	// Removing local authorization makes stale browser previews unusable.
	if e = os.Remove(hosts); e != nil {
		t.Fatal(e)
	}
	admin.call(t, endpoint, body, 409)
	admin.call(t, "GET /state", "", 200)
}

func TestSSHRecoveryAndVerifiedEnrollment(t *testing.T) {
	s, _ := fixture(t)
	const host = "approved"
	prepare := func(id string) (sshWork, string) {
		t.Helper()
		now := time.Now().UTC()
		state, err := s.onboarding(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := sshWork{id: identity.Random(), ctx: context.Background(), item: sshItem{Node: id, Target: host, Mode: "native", Controller: "https://control.test:9810", review: state.Review}}
		rec := sshStored{sshTask: sshTask{ID: w.id, Node: id, Target: host, Mode: "native", Version: "dev", Created: now}}
		rec.record("running", "enroll")
		err = s.db.Update(func(tx *sql.Tx) error {
			jobs, e := loadSSHTasks(tx)
			if e != nil {
				return e
			}
			return append(jobs, rec).save(tx)
		})
		if err != nil {
			t.Fatal(err)
		}
		secret, e := s.issueSSH(w, sshinstall.Grant{ID: host})
		if e != nil || secret == "" {
			t.Fatal(e)
		}
		if _, e := s.issueSSH(w, sshinstall.Grant{ID: host}); e == nil {
			t.Fatal("token issued twice")
		}
		return w, secret
	}
	w, token := prepare("a")
	if err := s.recoverSSH(); err != nil {
		t.Fatal(err)
	}
	state, e := s.onboarding("a", nil)
	if e != nil || state.Phase != "new" {
		t.Fatal("unused token survived restart")
	}
	keys, _ := loadSSHTasks(s.db)
	if keys.get(w.id).Status != "failed" {
		t.Fatal("interrupted task should require a new preflight")
	}
	csr, _, _ := identity.CSR("a", "")
	if _, err := s.enroll(spec.Enrollment{ID: "a", Token: token, CSR: csr}); err == nil {
		t.Fatal("withdrawn enrollment succeeded")
	}
	w, token = prepare("a")
	cert, err := s.enroll(spec.Enrollment{ID: "a", Token: token, CSR: csr})
	if err != nil {
		t.Fatal(err)
	}
	peer, e := parse(cert)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.recoverSSH(); e != nil {
		t.Fatal(e)
	}
	items, e := loadSSHTasks(s.db)
	if e != nil || items.get(w.id).Status != "verifying" {
		t.Fatal("certificate alone completed enrollment")
	}
	b, _ := json.Marshal(items)
	if strings.Contains(string(b), token) {
		t.Fatal("plaintext token persisted")
	}
	if _, e = s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Version: "dev", Drivers: []string{"native"}}}); e != nil {
		t.Fatal(e)
	}
	if e = s.recoverSSH(); e != nil {
		t.Fatal(e)
	}
	items, e = loadSSHTasks(s.db)
	if e != nil || items.get(w.id).Status != "succeeded" || items.get(w.id).NodeKey != identity.Fingerprint(peer) {
		t.Fatal("authenticated receipt not recovered")
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		// A completed task no longer blocks routine Node operations.
		idx, err := pendingSSH(tx)
		if err != nil {
			return err
		}
		if len(idx) != 0 {
			t.Fatal("reservation not released")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSSHAuthorityChanges(t *testing.T) {
	selectFixtureStore(t)
	t.Setenv("HOPAXIS_SUMS_SHA256", "")
	dir := t.TempDir()
	hostFile := filepath.Join(dir, "targets.json")
	grant := sshinstall.Grant{ID: "edge", Node: "a", Host: "192.0.2.1", Port: 22, User: "root",
		Fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32)), KernelActions: "install"}
	policy := sshinstall.Policy{Parallel: 1, Hosts: []sshinstall.Grant{grant}}
	write := func(path string, data string) {
		t.Helper()
		if e := os.WriteFile(path, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(hostFile, packageBody(t, policy))
	store := filepath.Join(dir, "releases")
	pkg := filepath.Join(store, "dev")
	if e := os.MkdirAll(pkg, 0700); e != nil {
		t.Fatal(e)
	}
	const script = "#!/bin/sh\n# HOPAXIS_MIRROR_ONLY HOPAXIS_SUMS_SHA256\n"
	var sums strings.Builder
	for name, data := range map[string]string{
		"join-node.sh": script, "install.sh": script, "hopaxis-node.service": "sample",
		"hopaxis-linux-amd64": "\x7fELF\x02\x01" + strings.Repeat("\x00", 12) + "\x3e\x00",
	} {
		write(filepath.Join(pkg, name), data)
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256([]byte(data)), name)
	}
	write(filepath.Join(pkg, "SHA256SUMS"), sums.String())
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(sums.String())))
	s, e := Open(Options{DataDir: filepath.Join(dir, "data"), SSHTargets: hostFile, ReleaseDir: store, Version: "dev", Password: "test-credential-2026"})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	_, review, e := s.sshRelease("dev", digest)
	if e != nil {
		t.Fatal(e)
	}
	w := sshWork{check: sshReview{Version: "dev", Digest: digest, scope: packageHash(policy), releaseReview: review},
		item: sshItem{Target: "edge", Node: "a", Mode: "native", KernelActions: "install", Env: sshinstall.Environment{Arch: "amd64"}}}
	verify := func(ctx context.Context, ok bool, label string) {
		t.Helper()
		if _, _, err := s.sshAuthority(ctx, w); (err == nil) != ok {
			t.Fatalf("%s expected allowed=%v, got %v", label, ok, err)
		}
	}
	verify(t.Context(), true, "original review")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	verify(ctx, false, "cancelled")
	w.item.RelaySetup = true
	verify(t.Context(), false, "persistent relay scope")
	w.item.RelaySetup = false
	w.item.Node = "other"
	verify(t.Context(), false, "different identity")
	w.item.Node = "a"
	w.item.KernelActions = "install,upgrade"
	verify(t.Context(), false, "expanded scope")
	w.item.KernelActions = "install"
	w.check.releaseReview = "expired"
	verify(t.Context(), false, "settings changed")
	w.check.releaseReview = review
	write(filepath.Join(pkg, "install.sh"), script+"# changed\n")
	verify(t.Context(), false, "installer changed")
	write(filepath.Join(pkg, "install.sh"), script)
	verify(t.Context(), true, "installer restored")
	policy.Hosts[0].KernelActions = ""
	write(hostFile, packageBody(t, policy))
	verify(t.Context(), false, "revoked grant")
}
