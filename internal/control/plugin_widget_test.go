package control

import (
	"encoding/json"
	"net/http"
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
