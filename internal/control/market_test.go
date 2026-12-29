package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/market"
)

func marketJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func marketList(t *testing.T, c webClient) marketListing {
	t.Helper()
	raw, _ := c.call(t, "GET /market", "", 200)
	var result marketListing
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func marketManage(t *testing.T, c webClient, action string, p market.Package, want int) {
	t.Helper()
	cmd := marketCommand{ID: p.ID, Revision: marketList(t, c).Revision, Action: action, SHA256: p.SHA256}
	if action == "purge" {
		cmd.Confirm = p.ID
	}
	if action == "install" || action == "upgrade" {
		cmd.Grants = p.Permissions
	}
	c.call(t, "POST /market/manage", marketJSON(t, cmd), want)
}

func TestMarketHTTPWorkflow(t *testing.T) {
	t.Setenv("HOPAXIS_MARKET_SOURCES", "")
	opts := lightTestOptions(t)
	opts.Version = "v2.1.0"
	s, guest, admin := appTestConsole(t, opts)
	guest.call(t, "GET /market", "", 401)
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	observer := loginStaff(t, guest, staffCredentials)
	raw, _ := admin.call(t, "POST /keys", `{"name":"market-key","scope":"write"}`, 200)
	var key struct{ Token string }
	if json.Unmarshal(raw, &key) != nil || key.Token == "" {
		t.Fatal("missing test token")
	}
	token := admin
	token.token = key.Token
	d := marketList(t, admin)
	if len(d.Catalog) != 2 || d.Catalog[1].Kind != "theme" || d.Blocked[d.Catalog[1].SHA256] == "" || len(d.Modules) != 0 || len(appDefinitions) != 13 {
		t.Fatal("unexpected default market", d)
	}
	p := d.Catalog[0]
	theme := d.Catalog[1]
	appTestChange(t, admin, "enable", "themes")
	signed := map[string]any{"id": theme.ID, "revision": 1, "action": "install", "sha256": p.SHA256}
	admin.call(t, "POST /themes", marketJSON(t, signed), 409)
	signed["sha256"] = theme.SHA256
	admin.call(t, "POST /themes", marketJSON(t, signed), 200)
	installed, err := loadThemes(s.db)
	if err != nil || installed.Origins[theme.ID].SHA256 != theme.SHA256 || installed.Active != "" {
		t.Fatal("theme installation did not pin signed content", err)
	}
	path := "/market/records/" + p.ID
	for _, denied := range []webClient{token, observer} {
		denied.call(t, "GET /market", "", 403)
		denied.call(t, "GET /market/export/example", "", 403)
		denied.call(t, "POST /market/manage", "{}", 403)
		denied.call(t, "POST "+path, "{}", 403)
	}
	noGrants := marketCommand{Revision: 1, Action: "install", ID: p.ID, SHA256: p.SHA256}
	admin.call(t, "POST /market/manage", marketJSON(t, noGrants), 403)
	marketManage(t, admin, "install", p, 200)
	admin.call(t, "GET "+path, "", 404)
	admin.call(t, "POST /market/manage", marketJSON(t, noGrants), 409)
	marketManage(t, admin, "enable", p, 200)
	apps, _ := admin.call(t, "GET /apps", "", 200)
	if !bytes.Contains(apps, []byte(p.ID)) {
		t.Fatal("missing independent module shortcut")
	}
	admin.call(t, "POST "+path, `{"revision":3,"data_revision":0,"action":"create","state":"done","values":{}}`, 422)
	values := map[string]string{"title": "<em>内部信息</em>", "owner": "张三", "window": "2026-12-31", "severity": "常规", "hours": "4"}
	write := func(n int, action string, id int, state string, body map[string]string, want int) marketWorkspace {
		t.Helper()
		params := map[string]any{"revision": 3, "data_revision": n, "id": id, "action": action, "state": state, "values": body}
		data, _ := admin.call(t, "POST "+path, marketJSON(t, params), want)
		var result marketWorkspace
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	for _, bad := range []struct{ name, value string }{{"hours", "-8"}, {"hours", "1.5"}, {"window", "2026-02-31"}, {"owner", " "}, {"severity", "bad"}, {"unknown", "test"}} {
		old := values[bad.name]
		values[bad.name] = bad.value
		write(0, "create", 0, "", values, 422)
		if old != "" {
			values[bad.name] = old
		} else {
			delete(values, bad.name)
		}
	}
	if data := write(0, "create", 0, "", values, 200); len(data.Rows) != 1 || data.Rows[0].State != "pending" || data.Totals[0] != 1 {
		t.Fatal(data)
	}
	write(0, "create", 0, "", values, 409)
	write(1, "transition", 1, "done", nil, 422)
	write(1, "transition", 1, "approved", nil, 200)
	values["hours"] = "7"
	write(2, "update", 1, "", values, 200)
	final := write(3, "transition", 1, "done", nil, 200)
	if !slices.Equal(final.Totals, []int64{0, 0, 1, 7}) {
		t.Fatal(final.Totals)
	}
	write(4, "update", 1, "", values, 422)
	write(4, "transition", 1, "pending", nil, 422)
	marketManage(t, admin, "uninstall", p, 409)
	marketManage(t, admin, "purge", p, 409)
	appTestChange(t, admin, "light", "")
	admin.call(t, "GET "+path, "", 404)
	marketManage(t, admin, "uninstall", p, 200)
	marketManage(t, admin, "install", p, 200)
	marketManage(t, admin, "enable", p, 200)
	before, _ := admin.call(t, "GET "+path, "", 200)
	if !bytes.Contains(before, []byte("内部信息")) {
		t.Fatal("retention failed")
	}
	marketManage(t, admin, "disable", p, 200)
	admin.call(t, "POST /market/manage", marketJSON(t, marketCommand{Revision: marketList(t, admin).Revision, ID: p.ID, SHA256: p.SHA256, Action: "purge"}), 409)
	marketManage(t, admin, "purge", p, 200)
	rows, err := loadMarketRecords(s.db, p.ID)
	if err != nil || len(rows.Rows) != 0 || len(marketList(t, admin).Modules) != 0 {
		t.Fatal("purge failed", err)
	}
	audit, _ := admin.call(t, "GET /audit", "", 200)
	if bytes.Contains(audit, []byte("内部信息")) || !bytes.Contains(audit, []byte("market_purge")) || !bytes.Contains(audit, []byte("market_record_transition")) {
		t.Fatal("audit mismatch")
	}
}

func TestMarketOfflineDependenciesAndUpgrade(t *testing.T) {
	opts := lightTestOptions(t)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_MARKET_SOURCES", fmt.Sprintf(`[{"id":"a","key":"%x"},{"id":"b","key":"%x"}]`, pub, pub))
	s, _, admin := appTestConsole(t, opts)
	base := marketList(t, admin).Catalog[0].Manifest
	base.ID = "mod-base"
	base.Permissions = slices.Delete(slices.Clone(base.Permissions), 4, 5)
	base.Requires = []market.Dependency{{ID: "dns"}}
	addon := base
	addon.ID = "mod-addon"
	addon.Requires = []market.Dependency{{ID: base.ID, Min: "1.0.0"}}
	send := func(action, source string, n int64, want int, items ...market.Manifest) string {
		t.Helper()
		var all [][]byte
		for _, m := range items {
			all = append(all, []byte(marketJSON(t, m)))
		}
		bundle, err := market.Sign(source, n, all, key)
		if err != nil {
			t.Fatal(err)
		}
		body := map[string]any{"revision": marketList(t, admin).Revision, "source": source, "bundle": string(bundle)}
		admin.call(t, "POST /market/"+action, marketJSON(t, body), want)
		return string(bundle)
	}
	admin.call(t, "POST /market/import", `{"revision":1,"source":"a","bundle":"untrusted"}`, 422)
	admin.call(t, "POST /market/refresh", `{"revision":1,"source":"a","url":"http://invalid.test"}`, 400)
	send("check", "a", 2, 200, base, addon)
	theme := marketList(t, admin).Catalog[1].Manifest
	theme.ID = "custom-mismatch"
	zipData, err := packTheme(themePackage{ID: theme.ID, Name: "不同名称", Version: 1, Light: theme.Theme.Light, Dark: theme.Theme.Dark}, themeImages{})
	if err != nil {
		t.Fatal(err)
	}
	theme.Theme.Bundle = base64.StdEncoding.EncodeToString(zipData)
	send("import", "a", 3, 422, base, theme)
	admin.call(t, "GET /market/export/a", "", 404)
	signed := send("import", "a", 2, 200, base, addon)
	raw, _ := admin.call(t, "GET /market/export/a", "", 200)
	var out struct{ Bundle string }
	if json.Unmarshal(raw, &out) != nil || out.Bundle != signed {
		t.Fatal("offline export changed bytes")
	}
	send("import", "b", 1, 409, base)
	send("import", "a", 1, 409, base)
	send("import", "a", 2, 409, addon)
	old := base
	old.Name = "同版本替换"
	send("import", "a", 3, 409, old)
	future := base
	future.ID = "mod-future"
	future.MinHost = "2.2.0"
	send("import", "b", 1, 200, future)
	d := marketList(t, admin)
	a, b, f := d.Catalog[2], d.Catalog[3], d.Catalog[4]
	marketManage(t, admin, "install", f, 409)
	marketManage(t, admin, "install", b, 409)
	marketManage(t, admin, "install", a, 409)
	appTestChange(t, admin, "enable", "dns")
	marketManage(t, admin, "install", a, 200)
	marketManage(t, admin, "enable", a, 200)
	marketManage(t, admin, "install", b, 200)
	marketManage(t, admin, "enable", b, 200)
	marketManage(t, admin, "disable", a, 409)
	if _, err := s.changeApps(appCommand{Action: "disable", ID: "dns", Revision: s.apps.value.Load().Revision}); err == nil {
		t.Fatal("disabled required builtin")
	}
	path := "/market/records/" + base.ID
	cmd := map[string]any{"action": "create", "revision": marketList(t, admin).Revision, "data_revision": 0, "values": map[string]string{"title": "maintenance", "owner": "n", "window": "2026-12-30", "severity": "紧急", "hours": "2"}}
	admin.call(t, "POST "+path, marketJSON(t, cmd), 200)
	cmd["action"], cmd["data_revision"] = "delete", 1
	admin.call(t, "POST "+path, marketJSON(t, cmd), 403)
	cyclic := base
	cyclic.Requires = []market.Dependency{{ID: b.ID, Min: b.Version}}
	cyclic.Version = "1.1.0"
	send("import", "a", 3, 200, cyclic, addon)
	marketManage(t, admin, "upgrade", marketList(t, admin).Catalog[2], 409)
	bad := base
	bad.Version = "1.2.0"
	bad.Fields = bad.Fields[1:]
	send("import", "a", 4, 200, bad, addon)
	marketManage(t, admin, "upgrade", marketList(t, admin).Catalog[2], 409)
	base.Version = "1.3.0"
	base.Fields = append(base.Fields, market.Field{ID: "extra", Label: "备注", Type: "text"})
	send("import", "a", 5, 200, base, addon)
	marketManage(t, admin, "upgrade", marketList(t, admin).Catalog[2], 200)
	raw, _ = admin.call(t, "GET "+path, "", 200)
	if !strings.Contains(string(raw), base.Version) || !strings.Contains(string(raw), "maintenance") {
		t.Fatal("lost records or version")
	}
	send("import", "a", 6, 200, addon)
	send("import", "a", 7, 409, bad, addon)
	admin.call(t, "GET "+path, "", 200)
	appTestChange(t, admin, "light", "")
	admin.call(t, "GET "+path, "", 404)
}

func TestMarketRestartAndTrust(t *testing.T) {
	opts := lightTestOptions(t)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	trusted := fmt.Sprintf(`[{"id":"local","key":"%x"}]`, pub)
	t.Setenv("HOPAXIS_MARKET_SOURCES", trusted)
	const path = "/market/records/mod-local"
	t.Run("install", func(t *testing.T) {
		_, _, admin := appTestConsole(t, opts)
		m := marketList(t, admin).Catalog[0].Manifest
		m.ID = "mod-local"
		b, err := market.Sign("local", 1, [][]byte{[]byte(marketJSON(t, m))}, key)
		if err != nil {
			t.Fatal(err)
		}
		admin.call(t, "POST /market/import", marketJSON(t, map[string]any{"source": "local", "bundle": string(b), "revision": 1}), 200)
		p := marketList(t, admin).Catalog[2]
		marketManage(t, admin, "install", p, 200)
		marketManage(t, admin, "enable", p, 200)
		admin.call(t, "GET "+path, "", 200)
	})
	for _, tc := range []struct {
		label, config, version string
		want                   int
	}{
		{"no-key", "", "v2.1.1", 409},
		{"new-host", trusted, "v3.0.0", 409},
		{"restored", trusted, "v2.1.1", 200},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Setenv("HOPAXIS_MARKET_SOURCES", tc.config)
			opts.Version = tc.version
			_, _, admin := appTestConsole(t, opts)
			admin.call(t, "GET "+path, "", tc.want)
		})
	}
}
