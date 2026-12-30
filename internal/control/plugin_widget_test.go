package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

func TestWidgetTrustFrameAndRevocation(t *testing.T) {
	h := accessFixture(t)
	s, web, admin := h.Server, h.guest, h.admin
	uid := h.customer(t, "widget@example.test")
	customer := h.loginCustomer(t, "widget@example.test")
	h.config.Support = true
	h.save(t)
	if s.widgetRevision(nil, "portal") != "" {
		t.Fatal("unexpected widget revision before installation")
	}
	web.call(t, "GET /public/widgets?surface=portal", "", 401)
	admin.call(t, "GET /public/widgets?surface=portal", "", 401)
	var pkg plugins.Package
	for _, p := range plugins.Market() {
		if m, e := p.Verify(); e == nil && m.ID == crispID {
			pkg = p
		}
	}
	call := func(w webClient, path string, v any, code int, out any) {
		t.Helper()
		data, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := w.call(t, "POST /plugins/"+path, string(data), code)
		if out != nil {
			if e = json.Unmarshal(raw, out); e != nil {
				t.Fatal(e)
			}
		}
	}
	target := pluginTarget{ID: crispID, Source: pkg.Source, SHA256: pkg.SHA256}
	call(admin, "sources", pkg, 200, nil)
	call(admin, "manage", pluginChange{ID: crispID, Source: pkg.Source, SHA256: pkg.SHA256, Operation: "install"}, 200, nil)
	var b pluginBinding
	update := func() {
		var trust pluginPermissions
		call(admin, "permissions", target, 200, &trust)
		b = pluginBinding{target, pluginScope{Action: plugins.CrispWidget}, trust.Revision}
	}
	grant := func(on bool) {
		t.Helper()
		call(admin, "permissions/change", pluginConsent{b, &on, true}, 200, nil)
		update()
	}
	state := func() []widgetLaunch {
		t.Helper()
		raw, _ := customer.call(t, "GET /public/widgets?surface=portal", "", 200)
		if strings.Contains(string(raw), "website") || strings.Contains(string(raw), "license") {
			t.Fatal("private details in public launcher")
		}
		var actions []widgetLaunch
		if e := json.Unmarshal(raw, &actions); e != nil {
			t.Fatal(e)
		}
		return actions
	}
	if len(state()) != 0 {
		t.Fatal("automatic activation")
	}
	update()
	call(web, "widgets/status", b, 401, nil)
	call(admin, "widgets/status", b, 403, nil)
	grant(true)
	if len(state()) != 0 {
		t.Fatal("grant enabled widget")
	}
	var x widgetStatus
	call(admin, "widgets/status", b, 200, &x)
	cmd := widgetCommand{pluginBinding: b, Expected: x.Revision, Settings: x.Settings, Confirm: true}
	cmd.Settings.Enabled, cmd.Settings.Portal = true, true
	cmd.Settings.Website = "00000000-4444-5555-8888-123456789012"
	call(admin, "widgets/save", cmd, 422, nil)
	cmd.Disclosed = true
	cmd.Settings.Website = "https://example.invalid/secret"
	call(admin, "widgets/save", cmd, 422, nil)
	cmd.Settings.Website = "00000000-4444-5555-8888-123456789012"
	call(admin, "widgets/save", cmd, 200, &x)
	call(admin, "widgets/save", cmd, 409, nil)
	widgets := state()
	if len(widgets) != 1 || widgets[0].Kind != "crisp" {
		t.Fatal(widgets)
	}
	frame := "GET /components/frame?surface=portal&kind=crisp&v=" + widgets[0].Revision
	direct := web
	direct.base = strings.TrimSuffix(direct.base, "/api/v2")
	body, headers := direct.call(t, frame, "", 200)
	if strings.Contains(string(body), cmd.Settings.Website) || !strings.Contains(string(body), "data-commitment=") {
		t.Fatal("credentialless shell must have only a verification digest")
	}
	query := "GET /public/widgets/content?surface=portal&kind=crisp&v=" + widgets[0].Revision
	web.call(t, query, "", 401)
	admin.call(t, query, "", 401)
	raw, resource := customer.call(t, query, "", 200)
	if !strings.Contains(string(raw), cmd.Settings.Website) || resource.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatal("missing authorized configuration")
	}
	if s.widgetRevision(nil, "portal") == "" || s.widgetRevision(nil, "public") != "" {
		t.Fatal("audience mismatch")
	}
	stateRaw, _ := customer.call(t, "GET /portal/state", "", 200)
	if !strings.Contains(string(stateRaw), s.widgetRevision(nil, "portal")) {
		t.Fatal("personal state lacks active hint")
	}
	entryRaw, _ := admin.call(t, "POST /commerce/support", accessJSON(map[string]any{"account": uid, "actions": []string{}, "reason": "test support isolation", "revision": h.config.Revision}), 200)
	supportRaw, res := admin.call(t, "POST /portal/support/enter", accessJSON(map[string]string{"entry": accessRead[struct{ Entry string }](t, entryRaw).Entry}), 200)
	tab := accessRead[struct{ Tab string }](t, supportRaw).Tab
	with := func(req *http.Request) { req.AddCookie(res.Cookies()[0]); req.Header.Set(supportHeader, tab) }
	supportState, _ := admin.call(t, "GET /portal/state", "", 200, with)
	if strings.Contains(string(supportState), "widgets_revision") {
		t.Fatal("support can launch widgets")
	}
	admin.call(t, "GET /public/widgets?surface=portal", "", 403, with)
	admin.call(t, query, "", 403, with)
	customer.call(t, "POST /portal/logout", "{}", 200)
	customer.call(t, query, "", 401)
	customer.call(t, "GET /public/widgets?surface=portal", "", 401)
	customer = h.loginCustomer(t, "widget@example.test")
	csp := headers.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "allow-same-origin") || strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "https://*") || headers.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("sandbox policy", csp)
	}
	grant(false)
	if len(state()) != 0 || s.widgetRevision(nil, "portal") != "" {
		t.Fatal("revoked widget exposed")
	}
	denied, e := direct.http.Get(direct.base + strings.TrimPrefix(frame, "GET "))
	if e != nil {
		t.Fatal(e)
	}
	denied.Body.Close()
	if denied.StatusCode != 404 || denied.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("revoked frame accessible")
	}
	grant(true)
	if len(state()) != 0 {
		t.Fatal("regrant resurrected configuration")
	}
}

// The portal must not fail open to the demo if a local source is replaced.
// The operator must explicitly publish either source under the current grant.
func TestWidgetLiveSources(t *testing.T) {
	h := accessFixture(t)
	h.customer(t, "local-art@example.test")
	viewer := h.loginCustomer(t, "local-art@example.test")
	var pkg plugins.Package
	for _, p := range plugins.Market() {
		if m, e := p.Verify(); e == nil && m.ID == liveID {
			pkg = p
		}
	}
	target := pluginTarget{ID: liveID, Source: pkg.Source, SHA256: pkg.SHA256}
	post := func(path string, v any, code int) []byte {
		t.Helper()
		raw, _ := h.admin.call(t, "POST /plugins/"+path, accessJSON(v), code)
		return raw
	}
	post("sources", pkg, 200)
	post("manage", pluginChange{ID: liveID, Source: pkg.Source, SHA256: pkg.SHA256, Operation: "install"}, 200)
	readBinding := func() pluginBinding {
		trust := accessRead[pluginPermissions](t, post("permissions", target, 200))
		return pluginBinding{target, pluginScope{Action: plugins.LiveWidget}, trust.Revision}
	}
	allow := true
	post("permissions/change", pluginConsent{readBinding(), &allow, true}, 200)
	b := readBinding()
	dir := t.TempDir()
	var buf bytes.Buffer
	if e := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 4, 6))); e != nil {
		t.Fatal(e)
	}
	art := plugins.LiveBundle{Format: "hopaxis.live2d.v2", License: "Sample attribution", Looks: []plugins.LiveLook{
		{Character: "Local", Costume: "Cyan", Model: "one.png", Assets: []plugins.LiveAsset{{Name: "one.png", Data: buf.Bytes()}}},
	}}
	data := accessJSON(art)
	path := filepath.Join(dir, "assets.json")
	if e := os.WriteFile(path, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	t.Setenv("HOPAXIS_LIVE2D_BUNDLE", path)
	t.Setenv("HOPAXIS_LIVE2D_SHA256", pin)
	status := func() widgetStatus { return accessRead[widgetStatus](t, post("widgets/status", b, 200)) }
	initial := status()
	if initial.Settings.Enabled || initial.Settings.Mobile != "hide" || initial.Digest != pin || len(initial.Looks) != 1 || initial.Looks[0].Costume != "Cyan" {
		t.Fatal(initial)
	}
	cmd := widgetCommand{pluginBinding: b, Expected: initial.Revision, Settings: initial.Settings, Confirm: true, Disclosed: true}
	cmd.Settings.Enabled = true
	cmd.Settings.Portal = true
	cmd.Settings.Source = "https://example.invalid"
	post("widgets/save", cmd, 422)
	cmd.Settings.Source = "local"
	post("widgets/save", cmd, 409)
	cmd.BundlePin = pin
	cmd.Settings.Look = 1
	post("widgets/save", cmd, 409)
	cmd.Settings.Look = 0
	cmd.RuntimePin = pin
	post("widgets/save", cmd, 409)
	cmd.RuntimePin = ""
	post("widgets/save", cmd, 200)
	list := func() []widgetLaunch {
		raw, _ := viewer.call(t, "GET /public/widgets?surface=portal", "", 200)
		if bytes.Contains(raw, []byte(pin)) || bytes.Contains(raw, []byte("Cyan")) || bytes.Contains(raw, []byte("Sample attribution")) {
			t.Fatal("leaked library")
		}
		return accessRead[[]widgetLaunch](t, raw)
	}
	options := func(launch widgetLaunch) frameOptions {
		query := "?surface=portal&kind=live2d&v=" + launch.Revision
		raw, _ := viewer.call(t, "GET /public/widgets/content"+query, "", 200)
		h.guest.call(t, "GET /public/widgets/content"+query, "", 401)
		shell := h.guest
		shell.base = strings.TrimSuffix(shell.base, "/api/v2")
		body, res := shell.call(t, "GET /components/frame"+query, "", 200)
		csp := res.Header.Get("Content-Security-Policy")
		scripts := strings.Split(strings.Split(csp, "script-src ")[1], ";")[0]
		if strings.Contains(csp, "crisp.chat") || strings.Contains(csp, "allow-same-origin") || strings.Contains(scripts, "blob:") || strings.Contains(scripts, "eval") || bytes.Contains(body, []byte(pin)) {
			t.Fatal("unsafe renderer policy", csp)
		}
		return accessRead[frameOptions](t, raw)
	}
	active := list()
	if len(active) != 1 || active[0].Demo || options(active[0]).Bundle == nil {
		t.Fatal(active)
	}
	// Simulate a cold start with a missing or changed pin.
	h.widgetAssets = widgetAssets{}
	t.Setenv("HOPAXIS_LIVE2D_SHA256", strings.Repeat("0", 64))
	lost := status()
	if !lost.Unavailable || !lost.Changed || lost.Settings.Enabled || len(list()) != 0 {
		t.Fatal(lost)
	}
	cmd.Expected = lost.Revision
	post("widgets/save", cmd, 409)
	cmd.BundlePin = ""
	cmd.Settings.Source = "demo"
	post("widgets/save", cmd, 200)
	demo := list()
	if len(demo) != 1 || !demo[0].Demo {
		t.Fatal(demo)
	}
	if cfg := options(demo[0]); !cfg.Demo || cfg.Bundle != nil || cfg.Runtime != nil {
		t.Fatal("demo must contain no imported bytes")
	}
	allow = false
	post("permissions/change", pluginConsent{b, &allow, true}, 200)
	if len(list()) != 0 {
		t.Fatal("revoked demo")
	}
}
