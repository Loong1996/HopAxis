package control

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const webAccessRoute = "POST /console-settings/panel-access"
const extraTrustRoute = "POST /console-settings/panel-ca"

func TestPanelWebAccessTrialAndColdStart(t *testing.T) {
	h, port := panelFixture(t)
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", "")
	t.Setenv("HOPAXIS_PANEL_PORTS", "")
	p := servePanel(t, h)
	admin := p.guest.login(t)
	origin := "https://127.0.0.1:" + strconv.Itoa(port)
	plain := panelChange{Origin: origin, Port: port, Mode: "self"}
	admin.call(t, "POST /panel/preview", databaseJSON(plain), 422)
	p.guest.call(t, webAccessRoute, "{}", 401)
	raw, _ := admin.call(t, webAccessRoute, primarySettingsBody(0, settingRow{"origins": origin + "/", "ports": strconv.Itoa(port)}), 200)
	var ack struct{ Revision int64 }
	if json.Unmarshal(raw, &ack) != nil || ack.Revision == 0 {
		t.Fatal("missing grant version")
	}
	if p.port == port || p.host.trial != nil {
		t.Fatal("save changed listener")
	}
	info, _ := admin.call(t, "GET /panel/status", "", 200)
	if !strings.Contains(string(info), origin) {
		t.Fatal("missing new origin")
	}
	v := previewPanel(t, admin, plain)
	stagePanel(t, admin, v)
	p = p.reopen(t)
	if p.port != port || p.trial == nil {
		t.Fatal("new port not served")
	}
	decidePanel(t, p, true)
	p = p.reopen(t)
	if p.port != port || p.s.options.Advertise != origin || p.trial != nil || p.binding.Grant == "" {
		t.Fatal("grant not committed")
	}
	admin = p.guest.login(t)
	admin.call(t, webAccessRoute, primarySettingsBody(ack.Revision), 409)
	p.stop()
	next, e := NewPanelHost(h.base, h.addr)
	settlementCheck(t, e)
	t.Cleanup(next.Close)
	p = servePanel(t, next)
	if p.port != port || p.s.options.Advertise != origin {
		t.Fatal("cold restart lost new listener")
	}
	p.stop()
	t.Setenv("HOPAXIS_PANEL_PORTS", "9801")
	if _, e := NewPanelHost(h.base, h.addr); e == nil {
		t.Fatal("local restrictions bypassed")
	}
	t.Setenv("HOPAXIS_PANEL_PORTS", "")
	b := next.saved
	b.Origin = "https://new.invalid"
	body, _ := json.Marshal(b)
	settlementCheck(t, os.WriteFile(filepath.Join(h.base.DataDir, "panel-https.json"), body, 0600))
	invalid, e := NewPanelHost(h.base, h.addr)
	settlementCheck(t, e)
	if s, l, _, e := invalid.Open(); e == nil {
		l.Close()
		s.Close()
		t.Fatal("unapproved binding accepted")
	}
}

func TestPanelWebAccessLimitsAndPrivateCA(t *testing.T) {
	h, _ := panelFixture(t)
	p := servePanel(t, h)
	admin := p.guest.login(t)
	for _, bad := range []settingRow{
		{"origins": "https://other.example.org"}, {"ports": "30000"}, {"ports": "80"},
		{"ports": "9800,9800"}, {"origins": "https://u:p@server.test"},
		{"origins": "https://example.org/admin"}, {"origins": "http://127.0.0.1:9800"},
	} {
		status := 422
		if bad["origins"] == "https://other.example.org" || bad["ports"] == "30000" {
			status = 409
		}
		admin.call(t, webAccessRoute, primarySettingsBody(0, bad), status)
	}
	root, e := identity.Authority("internal issuer")
	settlementCheck(t, e)
	pair, e := root.PanelServer("test", "localhost")
	settlementCheck(t, e)
	if _, e = p.s.panelImport(pair, "localhost"); e == nil {
		t.Fatal("unknown issuer accepted")
	}
	for _, pem := range []string{root.Key, pair.Cert, root.Cert + root.Key, "/tmp/thing.crt"} {
		admin.call(t, extraTrustRoute, primarySettingsBody(0, settingRow{"pem": pem}), 422)
	}
	saved, _ := admin.call(t, extraTrustRoute, primarySettingsBody(0, settingRow{"pem": root.Cert}), 200)
	if strings.Contains(string(saved), "CERTIFICATE") {
		t.Fatal("unredacted material")
	}
	if _, e = p.s.panelImport(pair, "localhost"); e != nil {
		t.Fatal("approved CA not honored", e)
	}
	if _, e = p.s.panelImport(pair, "wrong.test"); e == nil {
		t.Fatal("accepted wrong SAN")
	}
	t.Setenv("HOPAXIS_PANEL_CA_FILE", filepath.Join(t.TempDir(), "absent"))
	if _, e = p.s.panelImport(pair, "localhost"); e == nil {
		t.Fatal("local CA ignored")
	}
}

func TestPanelWebOriginInUseAndStalePreview(t *testing.T) {
	h, port := panelFixture(t)
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", "")
	p := servePanel(t, h)
	admin := p.guest.login(t)
	origin := "https://panel.example.org"
	raw, _ := admin.call(t, webAccessRoute, primarySettingsBody(0, settingRow{"origins": origin}), 200)
	var result struct{ Revision int64 }
	settlementCheck(t, json.Unmarshal(raw, &result))
	submit(t, p.s, spec.Catalog{Nodes: []spec.Node{{ID: "worker", Address: "127.0.0.1"}}}, 0)
	review := previewPanel(t, admin, panelChange{Origin: origin, Port: port, Mode: "self"})
	var assignment managementAssignment
	assignment.Config.Direct = origin
	settlementCheck(t, persist.Save(p.s.db, managementConfigKey+"worker", assignment))
	admin.call(t, webAccessRoute, primarySettingsBody(result.Revision), 409)
	assignment.Config.Direct = ""
	settlementCheck(t, persist.Save(p.s.db, managementConfigKey+"worker", assignment))
	admin.call(t, webAccessRoute, primarySettingsBody(result.Revision), 200)
	admin.call(t, "POST /panel/apply", databaseJSON(map[string]any{"password": adminTestPass, "confirm": true, "ticket": review.Ticket}), 409)
	if p.stopped.Load() || h.trial != nil {
		t.Fatal("stale review changed service")
	}
}
