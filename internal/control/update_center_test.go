package control

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func updateFixture(t *testing.T) (*Server, webClient, webClient, updatecenter.Status) {
	t.Helper()
	o := Options{DataDir: t.TempDir(), Version: "v2.2.0", Password: "testing-credential-2026", UpdateDir: t.TempDir(), UpdateBridge: t.TempDir()}
	if err := os.Mkdir(filepath.Join(o.UpdateDir, "v2.3.0"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(o.UpdateDir, "v2.3.0", "SHA256SUMS"), []byte("offline index fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	h := updatecenter.Status{Role: "controller", Mode: "docker", Phase: updatecenter.Idle, Version: o.Version, Updated: time.Now().UTC(), Previous: "v2.1.0", Generation: identity.Random()}
	out, _ := json.Marshal(h)
	if err := os.WriteFile(filepath.Join(o.UpdateBridge, "status.json"), out, 0600); err != nil {
		t.Fatal(err)
	}
	s, e := Open(o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	guest := testConsole(t, s)
	return s, guest, guest.login(t), h
}
func setTestHost(t *testing.T, s *Server, h updatecenter.Status, at time.Time) {
	t.Helper()
	h.Updated = at.UTC()
	if err := os.WriteFile(filepath.Join(s.options.UpdateBridge, "status.json"), []byte(requestJSON(t, h)), 0600); err != nil {
		t.Fatal(err)
	}
}

func requestJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func previewUpgrade(t *testing.T, c webClient) updateIntent {
	t.Helper()
	b, _ := c.call(t, "POST /updates/preview", `{"action":"upgrade","version":"v2.3.0","current":"v2.2.0","revision":0}`, 200)
	var p updateIntent
	if json.Unmarshal(b, &p) != nil || p.Ticket == "" || p.Current != "v2.2.0" || p.Target != "v2.3.0" {
		t.Fatalf("preview %s", b)
	}
	return p
}
func TestUpdateCenterAuthority(t *testing.T) {
	s, guest, admin, h := updateFixture(t)
	guest.call(t, "GET /updates", "", 401)
	for _, scope := range []string{"read", "write"} {
		raw, _ := admin.call(t, "POST /keys", `{"name":"api","scope":"`+scope+`"}`, 200)
		var answer struct{ Token string }
		if json.Unmarshal(raw, &answer) != nil || answer.Token == "" {
			t.Fatal("missing token")
		}
		client := guest
		client.token = answer.Token
		client.cookie = admin.cookie
		for _, path := range []string{"GET /updates", "POST /updates/settings", "POST /updates/check", "POST /updates/apply", "POST /updates/preview"} {
			client.call(t, path, "", 403)
		}
	}
	admin.call(t, "POST /updates/check", "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.invalid") })
	admin.call(t, "POST /updates/check", `{"url":"https://elsewhere.invalid"}`, 400)
	response, _ := admin.call(t, "POST /updates/check", "{}", 200)
	if !strings.Contains(string(response), `"available":true`) || strings.Contains(string(response), h.Generation) {
		t.Fatal("metadata or private fields incorrect")
	}
	admin.call(t, "POST /updates/check", "{}", 429)
	admin.call(t, "POST /updates/settings", `{"automatic":true,"revision":1}`, 200)
	admin.call(t, "POST /updates/settings", `{"automatic":false,"revision":1}`, 409)
	for _, v := range []string{"v2.3.0-beta", "v3.0.0", "v2.1.0", "v2.2.0", "v2.0.08", "latest"} {
		admin.call(t, "POST /updates/preview", `{"action":"upgrade","current":"v2.2.0","revision":0,"version":"`+v+`"}`, 422)
	}
	admin.call(t, "POST /updates/preview", `{"action":"rollback","current":"v2.2.0","revision":0,"version":"v2.0.0"}`, 409)
	p := previewUpgrade(t, admin)
	form := map[string]any{"ticket": p.Ticket, "password": "testing-credential-2026", "confirm": true}
	guest.login(t).call(t, "POST /updates/apply", requestJSON(t, form), 409)
	form["password"] = "wrong"
	admin.call(t, "POST /updates/apply", requestJSON(t, form), 403)
	form["password"] = "testing-credential-2026"
	form["confirm"] = false
	admin.call(t, "POST /updates/apply", requestJSON(t, form), 422)
	if _, err := os.Stat(filepath.Join(s.options.UpdateBridge, "request.json")); !os.IsNotExist(err) {
		t.Fatal("unauthorized update")
	}
	form["confirm"] = true
	// The real worker updates its heartbeat every eight seconds. Verify
	// that losing that heartbeat fails closed, then simulate its next beat.
	setTestHost(t, s, h, time.Now().Add(-time.Minute))
	admin.call(t, "POST /updates/apply", requestJSON(t, form), 409)
	setTestHost(t, s, h, time.Now())
	admin.call(t, "POST /updates/apply", requestJSON(t, form), 200)
	admin.call(t, "POST /updates/apply", requestJSON(t, form), 409)
	raw, e := os.ReadFile(filepath.Join(s.options.UpdateBridge, "request.json"))
	if e != nil || strings.Contains(string(raw), "testing-credential") || !strings.Contains(string(raw), p.Ticket) {
		t.Fatal("request contents")
	}
}
func TestUpdateCenterBackupFence(t *testing.T) {
	s, _, c, h := updateFixture(t)
	p := previewUpgrade(t, c)
	c.call(t, "POST /updates/apply", requestJSON(t, map[string]any{"ticket": p.Ticket, "password": "testing-credential-2026", "confirm": true}), 200)
	h.Updated = time.Now().UTC()
	h.Phase = updatecenter.Prepare
	h.Challenge = identity.Random()
	h.Task = &updatecenter.Request{Role: "controller", ID: p.Ticket, Generation: h.Generation, Action: p.Action, Target: p.Target, From: p.Current}
	if _, err := s.prepareRestart(t.Context(), h); err == nil || s.updates.draining {
		t.Fatal("stale host challenge accepted")
	}
	raw, _ := json.Marshal(h)
	if e := os.WriteFile(filepath.Join(s.options.UpdateBridge, "status.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	backup, err := s.prepareRestart(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.options.DataDir, "update-backups", backup)
	if fi, e := os.Stat(path); e != nil || fi.Size() == 0 || fi.Mode().Perm()&0077 != 0 {
		t.Fatal("unexpected backup permissions")
	}
	if s.db.External() {
		if !strings.HasSuffix(backup, ".age") {
			t.Fatal("not encrypted")
		}
	} else if err = Restore(path, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	c.call(t, "GET /state", "", 503)
	c.call(t, "GET /updates", "", 200)
	c.call(t, "POST /updates/check", "{}", 503)
}
func TestUpdateCenterFactorAndStaleRevision(t *testing.T) {
	s, _, c, _ := updateFixture(t)
	p := previewUpgrade(t, c)
	recovery := identity.Random()
	err := s.db.Update(func(tx *sql.Tx) error {
		return persist.Save(tx, adminFactorKey, adminFactor{Mode: "enabled", Secret: "ABCDE", LastStep: 1, Recovery: []string{identity.Hash(recovery)}})
	})
	if err != nil {
		t.Fatal(err)
	}
	form := map[string]any{"ticket": p.Ticket, "password": "testing-credential-2026", "confirm": true}
	c.call(t, "POST /updates/apply", requestJSON(t, form), 403)
	form["otp"] = recovery
	cur, err := current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	submit(t, s, cur.Catalog, cur.Revision)
	c.call(t, "POST /updates/apply", requestJSON(t, form), 409)
	fac, err := readAdminFactor(s.db)
	if err != nil || len(fac.Recovery) != 1 {
		t.Fatal("stale approval consumed a recovery code")
	}
}
func TestUpdateCenterMobileMetadata(t *testing.T) {
	t.Setenv("HOPAXIS_MIRROR_ONLY", "")
	t.Setenv("HOPAXIS_UPDATE_INDEX", "")
	s, _ := fixture(t)
	g := testConsole(t, s)
	raw, _ := g.call(t, "GET /public/mobile", "", 200)
	if strings.TrimSpace(string(raw)) != "{}" {
		t.Fatal("unpublished release in mobile app")
	}
	s.updateBadge(updateSettings{Release: updatecenter.Release{Version: "v2.9.8", Android: true, Notes: "private notes"}})
	raw, _ = g.call(t, "GET /public/mobile", "", 200)
	if !strings.Contains(string(raw), `"android":"v2.9.8"`) || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "ios") || !strings.Contains(string(raw), "https://github.com/Loong1996/HopAxis/releases/tag/v2.9.8") {
		t.Fatal(string(raw))
	}
}

func TestUpdateIndexPolicyChange(t *testing.T) {
	t.Setenv("HOPAXIS_UPDATE_INDEX", "")
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	s, _ := fixture(t)
	stale := updateSettings{Auto: true, Revision: 7, Checked: time.Now(), Source: "prior-index", Release: updatecenter.Release{Version: "v2.9.8", Android: true, IOS: true, Notes: "prior host"}}
	if err := persist.Save(s.db, updatePreferencesKey, stale); err != nil {
		t.Fatal(err)
	}
	settings, err := s.visibleUpdateSettings()
	if err != nil || !settings.Auto || settings.Revision != 7 || !settings.Checked.IsZero() || settings.Release.Version != "" {
		t.Fatal("stale index retained", settings, err)
	}
	s.updateBadge(stale)
	guest := testConsole(t, s)
	data, _ := guest.call(t, "GET /public/mobile", "", 200)
	if strings.TrimSpace(string(data)) != "{}" {
		t.Fatal("advertised mobile assets outside official mode")
	}
	admin := guest.login(t)
	admin.call(t, "POST /updates/check", "{}", 422)
	admin.call(t, "POST /updates/settings", `{"revision":7,"automatic":true}`, 422)
	body, _ := admin.call(t, "POST /updates/settings", `{"revision":7,"automatic":false}`, 200)
	if strings.Contains(string(body), "prior") || strings.Contains(string(body), "v2.9.8") {
		t.Fatal("returned settings from wrong update source")
	}
}

func TestUpdateCenterFirstCheckPolicy(t *testing.T) {
	for _, tt := range []struct {
		name, version, allow, strict string
		enabled                      bool
	}{
		{"online", "v2.6.3", "1", "", true},
		{"explicit-off", "v2.6.3", "0", "", false},
		{"old", "v2.6.3", "", "", false},
		{"no-upstream", "v2.6.3", "1", "1", false},
		{"dev", "dev", "1", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearPackageSettings(t)
			t.Setenv("HOPAXIS_AUTO_CHECK", tt.allow)
			t.Setenv("HOPAXIS_MIRROR_ONLY", tt.strict)
			o := Options{DataDir: t.TempDir(), Version: tt.version, Password: "testing-credential-2026"}
			start := func() *Server {
				t.Helper()
				s, err := Open(o)
				if err != nil {
					t.Fatal(err)
				}
				s.stop()
				s.workers.Wait()
				return s
			}
			s := start()
			cfg, err := s.visibleUpdateSettings()
			if err != nil || cfg.Auto != tt.enabled || !cfg.Checked.IsZero() || cfg.Revision != 1 {
				t.Fatal(cfg, err)
			}
			if tt.enabled {
				admin := testConsole(t, s).login(t)
				admin.call(t, "POST /updates/settings", `{"revision":1,"automatic":false}`, 200)
			}
			s.Close()
			t.Setenv("HOPAXIS_AUTO_CHECK", "1")
			t.Setenv("HOPAXIS_MIRROR_ONLY", "")
			o.Version = "v2.7.0"
			s = start()
			defer s.Close()
			if cfg, err = s.visibleUpdateSettings(); err != nil || cfg.Auto {
				t.Fatal("re-enabled check when reopening an existing database", cfg, err)
			}
		})
	}
}

func TestReleaseIndicatorAndUnifiedApproval(t *testing.T) {
	s, _, admin, h := updateFixture(t)
	cfg := updateSettings{Checked: time.Now(), Release: updatecenter.Release{Version: h.Version}}
	check := func(want string) {
		t.Helper()
		s.updateBadge(cfg)
		if got := s.releaseState(cfg); got != want {
			t.Fatalf("badge %s, want %s", got, want)
		}
		_, resp := admin.call(t, "GET /state", "", 200)
		if got := resp.Header.Get("X-HopAxis-Release"); got != want {
			t.Fatalf("state header %q, want %q", got, want)
		}
	}
	check("current")
	cfg.Release.Version = "v2.3.0"
	cfg.Release.Notes = "正文提到重要功能更新"
	check("available")
	cfg.Release.Notes = "# v2.3.0\n\n## 重要功能更新\n"
	check("important")
	cfg.LastError = "offline"
	check("unknown")
	ports := updatecenter.PortState{Generation: h.Generation, Panel: 9800, Supervisor: h.Version, SyncHost: true}
	if e := os.WriteFile(filepath.Join(s.options.UpdateBridge, "ports.json"), []byte(requestJSON(t, ports)), 0600); e != nil {
		t.Fatal(e)
	}
	raw, _ := admin.call(t, "POST /updates/preview", `{"action":"upgrade","version":"v2.3.0","current":"v2.2.0","revision":0}`, 200)
	var intent updateIntent
	if e := json.Unmarshal(raw, &intent); e != nil || !intent.SyncHost {
		t.Fatal(e, string(raw))
	}
	prepare := recoveryPrepare(t, s, admin, h, intent.Ticket)
	if !prepare.Task.SyncHost || !s.updates.approved.SyncHost {
		t.Fatal("host sync missing from approved task")
	}
}
