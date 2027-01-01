package control

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func settingsTestOptions(t *testing.T) Options {
	t.Helper()
	opts := lightTestOptions(t)
	opts.Profile, opts.Version = "full", "v2.12.0"
	for _, key := range []string{"AUTO_CHECK", "MIRRORS", "UPDATE_INDEX", "CAP_FILE", "DNS_FILE", "NODE_PACKAGE_SOURCES", "THEME_LINKS", "COMMISSION_KEY_FILE", "SUMS_VERSION", "SUMS_SHA256"} {
		t.Setenv("HOPAXIS_"+key, "")
	}
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	return opts
}

func settingsBody(t *testing.T, rev int64, rows ...settingRow) string {
	t.Helper()
	body := map[string]any{"password": adminTestPass, "confirm": true, "revision": rev}
	if len(rows) == 0 {
		body["reset"] = true
	} else {
		items := []any{}
		for _, r := range rows {
			items = append(items, map[string]any{"values": r})
		}
		body["rows"] = items
	}
	b, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func TestConsoleSettingsIsolationAndRestart(t *testing.T) {
	opts := settingsTestOptions(t)
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			_ = s.Close()
		}
	}()
	guest := testConsole(t, s)
	admin := guest.login(t)
	const api = " /console-settings/captcha"
	const secret = "synthetic-only-6f4973877"
	const endpoint = "https://captcha.example.org/demo/"
	command := settingsBody(t, 0, settingRow{"endpoint": endpoint, "secret": secret})
	guest.call(t, "GET /console-settings", "", 401)
	guest.call(t, "POST"+api, command, 401)
	admin.call(t, "POST"+api, strings.Replace(command, adminTestPass, "wrong", 1), 403)
	admin.call(t, "POST"+api, strings.Replace(command, "captcha.example.org", "127.0.0.1", 1), 422)
	admin.call(t, "POST"+api, settingsBody(t, 0, settingRow{"file": "/tmp/ignored"}), 422)
	posted, _ := admin.call(t, "POST"+api, command, 200)
	admin.call(t, "POST"+api, command, 409)
	form, _ := admin.call(t, "GET"+api, "", 200)
	items, _ := admin.call(t, "GET /console-settings", "", 200)
	for _, b := range [][]byte{form, items, posted} {
		if bytes.Contains(b, []byte(secret)) || bytes.Contains(b, []byte(adminTestPass)) {
			t.Fatal("cleartext response")
		}
	}
	var v settingForm
	if json.Unmarshal(form, &v) != nil || v.Configured != 1 || v.Rows[0]["secret"] != "" || !v.Kept[0]["secret"] || v.Rows[0]["endpoint"] != endpoint {
		t.Fatal("invalid masked form")
	}
	var encrypted settingsBook
	if err := persist.Load(s.db, consoleSettingsKey, &encrypted); err != nil {
		t.Fatal(err)
	}
	if blob := encrypted.Sections["captcha"]; blob == "" || strings.Contains(blob, secret) || strings.Contains(blob, endpoint) {
		t.Fatal("expected only sealed data")
	}
	if c, e := s.capSettings(); e != nil || !c.webConfigured || c.Secret != secret {
		t.Fatal("runtime not updated")
	}
	other, _, _ := appTestConsole(t, settingsTestOptions(t))
	if other.setting("captcha").Revision != 0 {
		t.Fatal("configuration escaped to another controller")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if c, e := s.capSettings(); e != nil || !c.webConfigured || c.Endpoint != endpoint || c.Secret != secret {
		t.Fatal("cold start lost stored credential")
	}
	admin = testConsole(t, s).login(t)
	keep := botSectionBody(v.Revision, settingRow{"endpoint": endpoint}, "secret")
	admin.call(t, "POST"+api, strings.Replace(keep, "captcha.example.org", "other.example.org", 1), 422)
	admin.call(t, "POST"+api, keep, 200)
	if c, _ := s.capSettings(); c.Secret != secret {
		t.Fatal("secret lost")
	}
	admin.call(t, "POST"+api, settingsBody(t, s.setting("captcha").Revision), 200)
	if _, e := s.capSettings(); e == nil {
		t.Fatal("removed config remained active")
	}
}

func TestConsoleSettingsWebhookPinAndMask(t *testing.T) {
	s, _, admin := appTestConsole(t, settingsTestOptions(t))
	const endpoint = "https://dns.example.org/delegated/hidden-path"
	const auth = "synthetic-private-header"
	const path = " /console-settings/dns-webhooks"
	row := settingRow{"name": "update", "endpoint": endpoint, "token": auth, "method": "PATCH", "headers": "X-Site: local-only"}
	body := settingsBody(t, 0, row)
	for _, bad := range []string{"http://dns.example.org/", "https://user@dns.example.org/", "https://[::1]/", "https://127.0.0.1/", "https://host.example.org/?token=hidden"} {
		admin.call(t, "POST"+path, strings.Replace(body, endpoint, bad, 1), 422)
	}
	admin.call(t, "POST"+path, strings.Replace(body, "X-Site", "X-Forwarded-Host", 1), 422)
	admin.call(t, "POST"+path, settingsBody(t, 0, row, row), 422)
	admin.call(t, "POST"+path, body, 200)
	d, _ := admin.call(t, "GET /dns", "", 200)
	f, _ := admin.call(t, "GET"+path, "", 200)
	for _, raw := range [][]byte{d, f} {
		for _, value := range []string{endpoint, auth, "local-only"} {
			if bytes.Contains(raw, []byte(value)) {
				t.Fatal("exposed webhook data")
			}
		}
	}
	rev := s.setting("dns-webhooks").Revision
	keep := botSectionBody(rev, settingRow{"name": "update", "method": "POST"}, "headers", "token", "endpoint")
	admin.call(t, "POST"+path, keep, 200)
	profiles, _, err := s.dnsProfiles(s.db)
	v := profiles["webhook/update"]
	if err != nil || v.Secret != endpoint || v.Key != auth || v.Method != "POST" {
		t.Fatal("webhook not reloaded")
	}
	move := botSectionBody(s.setting("dns-webhooks").Revision, settingRow{"name": "update", "endpoint": "https://new.example.org/"}, "token")
	admin.call(t, "POST"+path, move, 422)
	admin.call(t, "POST /dns/profiles", `{"confirm":true,"name":"copy","credential":{"provider":"webhook"},"webhook_base":"webhook/update"}`, 422)
}

func TestConsoleSettingsIndexAndMirrorPolicy(t *testing.T) {
	s, _, admin := appTestConsole(t, settingsTestOptions(t))
	if s.indexMode() != "manual" {
		t.Fatal("host lock missing")
	}
	const path = "POST /console-settings/updates-source"
	const index = "https://packages.example.org/latest.json"
	config := settingsBody(t, 0, settingRow{"url": index})
	admin.call(t, path, settingsBody(t, 0, settingRow{}), 409)
	admin.call(t, path, strings.Replace(config, index, "https://api.github.com/releases", 1), 409)
	s.updates.checking.Lock()
	admin.call(t, path, config, 409)
	s.updates.checking.Unlock()
	previous := s.indexID()
	admin.call(t, path, config, 200)
	if s.indexMode() != "index" || s.releaseIndex().URL != index || s.releaseIndex().Transport == http.DefaultTransport || s.indexID() == previous {
		t.Fatal("source not scoped")
	}
	cfg, e := s.visibleUpdateSettings()
	if e != nil || cfg.Auto || !cfg.Checked.IsZero() || cfg.Release.Version != "" {
		t.Fatal("saving index must not auto-check")
	}
	admin.call(t, path, settingsBody(t, s.setting("updates-source").Revision), 200)
	if s.indexMode() != "manual" || s.indexID() != previous {
		t.Fatal("host boundary lost on reset")
	}
	m := settingRow{"url": "https://example.org/hopaxis"}
	const mirrors = "POST /console-settings/package-mirrors"
	admin.call(t, mirrors, settingsBody(t, 0, m, m), 422)
	admin.call(t, mirrors, settingsBody(t, 0, settingRow{"url": m["url"], "ca": "invalid certificate"}), 422)
	s.nodePackages.mu.Lock()
	s.nodePackages.auto = &upgradeFlight{}
	s.nodePackages.mu.Unlock()
	admin.call(t, mirrors, settingsBody(t, 0, m), 409)
	s.nodePackages.mu.Lock()
	s.nodePackages.auto = nil
	s.nodePackages.mu.Unlock()
	admin = testConsole(t, s).login(t)
	admin.call(t, mirrors, settingsBody(t, 0, m), 200)
	view := s.packageView()
	if view.Capabilities["official"] || !slices.ContainsFunc(view.Sources, func(s packageSource) bool { return s.URL == m["url"] }) {
		t.Fatal("mirror approval changed host lock")
	}
	if len(view.Settings.Mirrors) > 0 {
		t.Fatal("grant must not start an automatic download")
	}
}

func TestConsoleSettingsRejectConcurrentEdit(t *testing.T) {
	s, _, admin := appTestConsole(t, settingsTestOptions(t))
	payload := settingsBody(t, 0, settingRow{"endpoint": "https://captcha.example.org/key/", "secret": "synthetic-credential"})
	var wg sync.WaitGroup
	status := make(chan int, 2)
	for range 2 {
		wg.Go(func() {
			req, e := http.NewRequestWithContext(context.Background(), "POST", admin.base+"/console-settings/captcha", strings.NewReader(payload))
			if e != nil {
				t.Error(e)
				return
			}
			req.AddCookie(admin.cookie)
			req.Header.Set("Content-Type", "application/json")
			resp, e := admin.http.Do(req)
			if e != nil {
				t.Error(e)
				return
			}
			_ = resp.Body.Close()
			status <- resp.StatusCode
		})
	}
	wg.Wait()
	close(status)
	codes := []int{}
	for code := range status {
		codes = append(codes, code)
	}
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409}) || s.setting("captcha").Revision != 1 {
		t.Fatalf("write conflict %v", codes)
	}
}

func TestConsoleSettingsBadgeCleared(t *testing.T) {
	s, _, admin := appTestConsole(t, settingsTestOptions(t))
	s.updateBadge(updateSettings{Release: updatecenter.Release{Version: "v2.12.1"}})
	if n := s.updates.notice.Load(); n == nil || *n == "" {
		t.Fatal("expected previous badge")
	}
	admin.call(t, "POST /console-settings/updates-source", settingsBody(t, 0, settingRow{"url": "https://mirror.example.org/index.json"}), 200)
	if n := s.updates.notice.Load(); n == nil || *n != "" {
		t.Fatal("stale release after source switch")
	}
}
