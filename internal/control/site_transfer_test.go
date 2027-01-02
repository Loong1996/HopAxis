package control

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func sessionHeader(r *http.Request) { r.Header.Set("X-HopAxis-Approval", "session") }

func TestFixedVerificationAndExpiry(t *testing.T) {
	h, _ := panelFixture(t)
	h.base.UnattendedSetup = true
	p := servePanel(t, h)
	a, b := p.guest.login(t), p.guest.login(t)
	key := identity.Hash(a.cookie.Value)
	p.s.mu.Lock()
	deadline := p.s.verified[key]
	p.s.mu.Unlock()
	if delta := time.Until(deadline); delta > 10*time.Minute || delta < 9*time.Minute {
		t.Fatal("login deadline")
	}
	a.call(t, "POST /admin/factor/setup", "{}", 200, sessionHeader)
	p.s.mu.Lock()
	if !p.s.verified[key].Equal(deadline) {
		p.s.mu.Unlock()
		t.Fatal("sliding deadline")
	}
	p.s.verified[key] = time.Now().Add(-time.Second)
	p.s.verified[identity.Hash(b.cookie.Value)] = time.Time{}
	p.s.mu.Unlock()
	_, res := a.call(t, "POST /admin/factor/setup", "{}", 428, sessionHeader)
	if res.Header.Get("X-HopAxis-Verify") != "required" {
		t.Fatal("missing challenge")
	}
	a.call(t, "POST /admin/verify", `{"password":"wrong"}`, 403, sessionHeader)
	a.call(t, "POST /admin/verify", databaseJSON(map[string]string{"password": adminTestPass}), 200, sessionHeader)
	a.call(t, "POST /admin/factor/setup", "{}", 200, sessionHeader)
	b.call(t, "POST /admin/factor/setup", "{}", 428, sessionHeader)
	a.call(t, "POST /logout", "{}", 200)
	a.call(t, "POST /admin/verify", databaseJSON(map[string]string{"password": adminTestPass}), 401, sessionHeader)
}

func TestSiteImportRequiresEmptyPanelAndIsolation(t *testing.T) {
	h, _ := panelFixture(t)
	h.base.UnattendedSetup = true
	h.base.Version = "v2.17.0"
	source := servePanel(t, h)
	a := source.guest.login(t)
	original := source.s.Fingerprint()
	if err := os.WriteFile(source.s.listenerFile(), []byte(`{"version":2,"tcp":{"enabled":false,"address":"0.0.0.0:9891"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := source.s.archiveDB(); err != nil {
		t.Fatal(err)
	}
	raw, _ := a.call(t, "POST /database/test", `{"action":"package","include_audit":true}`, 200)
	var preview struct{ Ticket string }
	json.Unmarshal(raw, &preview)
	apply := map[string]any{"ticket": preview.Ticket, "action": "package", "confirm": true, "passphrase": switchSecret}
	a.call(t, "POST /database/apply", databaseJSON(apply), 200, sessionHeader)
	var job databaseJob
	for n := 0; n < 300; n++ {
		raw, _ = a.call(t, "GET /database/job", "", 200)
		json.Unmarshal(raw, &job)
		if job.Phase == "ready" || job.Phase == "failed" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if job.Phase != "ready" {
		t.Fatal(job)
	}
	body, _ := a.call(t, "GET /database/download/"+job.ID, "", 200)
	test := databaseJSON(map[string]any{"action": "import", "target": "sqlite", "sha256": job.SHA256, "pin": original})
	a.call(t, "POST /database/test", test, 409)
	source.stop()
	nh, _ := panelFixture(t)
	nh.base.Version = h.base.Version
	target := servePanel(t, nh)
	b := target.guest.login(t)
	raw, _ = b.call(t, "POST /database/test", test, 200)
	json.Unmarshal(raw, &preview)
	upload := func(r *http.Request) {
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-HopAxis-Ticket", preview.Ticket)
	}
	b.call(t, "POST /database/upload", "broken", 422, upload)
	b.call(t, "POST /database/upload", string(body), 200, upload)
	apply["action"], apply["target"], apply["ticket"] = "import", "sqlite", preview.Ticket
	b.call(t, "POST /database/apply", databaseJSON(apply), 409, sessionHeader)
	review := map[string]string{"ticket": preview.Ticket, "passphrase": "incorrect-passphrase"}
	b.call(t, "POST /database/review", databaseJSON(review), 422, sessionHeader)
	review["passphrase"] = switchSecret
	b.call(t, "POST /database/review", databaseJSON(review), 200, sessionHeader)
	b.call(t, "POST /database/apply", databaseJSON(apply), 409, sessionHeader)
	apply["isolated"] = true
	b.call(t, "POST /database/apply", databaseJSON(apply), 200, sessionHeader)
	select {
	case <-target.s.DatabaseRestart():
	case <-time.After(30 * time.Second):
		raw, _ = b.call(t, "GET /database/job", "", 200)
		t.Fatal(string(raw))
	}
	target = target.reopen(t)
	if target.s.Fingerprint() != original || target.s.startup.Required {
		t.Fatal("original identity was not activated")
	}
	target.guest.login(t)
	for _, name := range []string{"node-listeners.json", "security/audit.db"} {
		if _, e := os.Stat(filepath.Join(nh.base.DataDir, name)); e != nil {
			t.Fatal(e)
		}
	}
}
