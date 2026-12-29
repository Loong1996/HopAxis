package control

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

func runtimePackage(raw string) plugins.Package {
	return plugins.Package{Source: "example", Manifest: raw, SHA256: identity.Hash(raw)}
}

func pluginSample(t *testing.T, name string) plugins.Package {
	t.Helper()
	raw, e := os.ReadFile("../../plugins/" + name + ".json")
	if e != nil {
		t.Fatal(e)
	}
	return runtimePackage(string(raw))
}

func TestPluginRuntimeLifecycle(t *testing.T) {
	for _, key := range []string{"HOPAXIS_DB_DRIVER", "HOPAXIS_DB_DSN_FILE", "HOPAXIS_PLUGIN_CATALOGS", "HOPAXIS_PLUGIN_CATALOG_SOURCE", "HOPAXIS_PLUGIN_CATALOG_KEY", "HOPAXIS_PLUGIN_CATALOG_URL"} {
		if strings.HasPrefix(key, "HOPAXIS_DB_") && "Test"+os.Getenv("HOPAXIS_RUNTIME_TEST") == t.Name() {
			continue
		}
		t.Setenv(key, "")
	}
	s, _ := fixture(t)
	guest := testConsole(t, s)
	api := guest.login(t)
	raw, _ := api.call(t, "POST /keys", `{"name":"plugin-test","scope":"write"}`, 200)
	var key struct{ Token string }
	if e := json.Unmarshal(raw, &key); e != nil || key.Token == "" {
		t.Fatal(e)
	}
	token := api
	token.token = key.Token
	for _, route := range []string{"runtime", "settings", "resources"} {
		guest.call(t, "POST /plugins/"+route, "{}", 401)
		token.call(t, "POST /plugins/"+route, "{}", 403)
	}
	post := func(endpoint string, body any, want int) pluginRuntime {
		t.Helper()
		resp, _ := api.call(t, "POST /plugins/"+endpoint, pluginTestJSON(t, body), want)
		var d pluginRuntime
		if e := json.Unmarshal(resp, &d); e != nil {
			t.Fatal(e)
		}
		return d
	}
	change := func(pkg plugins.Package, op string, want int) {
		t.Helper()
		m, e := pkg.Verify()
		if e != nil {
			t.Fatal(e)
		}
		post("manage", pluginChange{ID: m.ID, Source: pkg.Source, SHA256: pkg.SHA256, Operation: op}, want)
	}
	purge := func(pkg plugins.Package, op, rev string, want int) {
		t.Helper()
		post("manage", pluginChange{ID: "handover", Source: pkg.Source, SHA256: pkg.SHA256, Operation: op, Purge: op == "uninstall", Revision: rev}, want)
	}
	one, two, dep := pluginSample(t, "handover"), pluginSample(t, "handover-v2"), pluginSample(t, "node-info")
	p := pluginTarget{"handover", one.Source, one.SHA256}
	post("sources", one, 200)
	post("runtime", p, 404)
	post("manage", pluginChange{ID: p.ID, SHA256: p.SHA256, Operation: "install"}, 409)
	change(one, "install", 200)
	post("runtime", pluginTarget{p.ID, "other", p.SHA256}, 409)
	post("runtime", pluginTarget{p.ID, p.Source, two.SHA256}, 409)
	api.call(t, "POST /plugins/runtime", `{"id":"handover","id":"other"}`, 400)
	api.call(t, "POST /plugins/settings", `{"values":{"a":true,"a":false}}`, 400)
	api.call(t, "POST /plugins/resources", `{"path":"../../kv"}`, 400)
	d := post("runtime", p, 200)
	if d.Revision == "" || len(d.Values) != 4 || len(d.Records["notes"]) != 1 || string(d.Values["minutes"]) != "30" {
		t.Fatal(d)
	}
	initial := d.Revision
	change(one, "disable", 200)
	post("runtime", p, 409)
	post("settings", pluginSettingsRequest{p, d.Revision, d.Values}, 409)
	change(one, "enable", 200)
	for _, bad := range []string{"121", "3.5", `"30"`, "true"} {
		d.Values["minutes"] = json.RawMessage(bad)
		post("settings", pluginSettingsRequest{p, d.Revision, d.Values}, 422)
	}
	d.Values["minutes"] = json.RawMessage("45")
	d.Values["team"] = json.RawMessage(`"private-team"`)
	d.Values["reviewed"] = json.RawMessage("true")
	d.Values["shift"] = json.RawMessage(`"未知"`)
	post("settings", pluginSettingsRequest{p, d.Revision, d.Values}, 422)
	d.Values["shift"] = json.RawMessage(`"晚班"`)
	d.Values["extra"] = json.RawMessage("true")
	post("settings", pluginSettingsRequest{p, d.Revision, d.Values}, 422)
	delete(d.Values, "extra")
	d = post("settings", pluginSettingsRequest{p, d.Revision, d.Values}, 200)
	post("settings", pluginSettingsRequest{p, initial, d.Values}, 409)
	record := func(resource, op, id, value string, want int) {
		t.Helper()
		req := pluginResourceRequest{pluginTarget: p, Revision: d.Revision, Resource: resource, Operation: op, Key: id}
		if value != "" {
			req.Value = &value
		}
		next := post("resources", req, want)
		if want == 200 {
			d = next
		}
	}
	record("missing", "create", "note", "ok", 422)
	record("notes", "create", "../note", "ok", 422)
	record("notes", "create", "note", "https://example.invalid/file.js", 422)
	record("notes", "create", "note", "private-note", 200)
	record("notes", "create", "note", "again", 409)
	record("notes", "update", "note", "private-edited", 200)
	record("notes", "delete", "check", "", 200)
	record("notes", "delete", "check", "", 404)
	record("notes", "delete", "note", "extra", 422)
	post("sources", two, 200)
	change(two, "upgrade", 409)
	v, e := s.pluginStore()
	if e != nil || !strings.Contains(v.Items[1].Blocked, "example/node-info") {
		t.Fatal("missing dependency hint", e, v)
	}
	post("sources", dep, 200)
	change(dep, "install", 200)
	change(one, "disable", 200)
	change(two, "upgrade", 200)
	p.SHA256 = two.SHA256
	post("runtime", p, 409)
	change(two, "enable", 200)
	post("runtime", pluginTarget{p.ID, p.Source, one.SHA256}, 409)
	d = post("runtime", p, 200)
	if string(d.Values["minutes"]) != "45" || string(d.Values["reviewed"]) != "true" || string(d.Values["contact"]) != `"值班主管"` || len(d.Records["notes"]) != 1 || d.Records["notes"][0].Value != "private-edited" {
		t.Fatal("lost data, or re-seeded existing resource", d)
	}
	change(dep, "disable", 409)
	change(dep, "uninstall", 409)
	dep2 := runtimePackage(strings.Replace(dep.Manifest, "1.0.0", "2.0.0", 1))
	post("sources", dep2, 200)
	change(dep2, "upgrade", 409)
	view, _ := api.call(t, "GET /plugins", "", 200)
	if strings.Contains(string(view), "private-") || !strings.Contains(string(view), "plugin_resource_update") || !strings.Contains(string(view), "plugin_settings") {
		t.Fatal("private data leaked or missing audit events")
	}
	change(two, "uninstall", 200)
	post("runtime", p, 404)
	change(two, "remove", 409)
	change(two, "install", 200)
	after := post("runtime", p, 200)
	if after.Revision == d.Revision || string(after.Values["team"]) != `"private-team"` || after.Records["notes"][0].Value != "private-edited" {
		t.Fatal("reinstall lost data or retained stale editor", after)
	}
	purge(two, "uninstall", d.Revision, 409)
	purge(two, "uninstall", after.Revision, 200)
	change(two, "install", 200)
	d = post("runtime", p, 200)
	if string(d.Values["team"]) != `"一组"` || d.Records["notes"][0].Key != "check" {
		t.Fatal("purge left data", d)
	}
	incompatible := runtimePackage(strings.Replace(strings.Replace(two.Manifest, "1.1.0", "1.2.0", 1), `"key":"team","label":"值班组","type":"text","default":"一组"`, `"key":"team","label":"值班组","type":"boolean","default":true`, 1))
	post("sources", incompatible, 200)
	change(incompatible, "upgrade", 409)
	if post("runtime", p, 200).Revision != d.Revision {
		t.Fatal("incompatible upgrade modified state")
	}
	purge(incompatible, "purge", d.Revision, 409)
	change(two, "uninstall", 200)
	change(incompatible, "install", 409)
	purge(incompatible, "purge", "stale", 409)
	purge(incompatible, "purge", d.Revision, 200)
	change(incompatible, "remove", 200)
	post("sources", one, 409)
	other := runtimePackage(pluginTestManifest("handover", "5.0.0"))
	other.Source = "other"
	post("sources", other, 409)
	post("sources", incompatible, 200)
	v, e = s.pluginStore()
	if e != nil || v.Items[1].DataSummary != nil || len(v.Jobs) != 0 || len(v.Plans) != 0 || v.Events[2].Action != "plugin_purge" {
		t.Fatal(e, v)
	}
}

func TestPluginRuntimeLimitsAndDependencies(t *testing.T) {
	a, b := pluginItem{Source: "example", Enabled: true}, pluginItem{Source: "example", Enabled: true}
	a.ID, a.Version = "a", "1.0.0"
	b.ID, b.Version = "b", "1.0.0"
	a.Requires = []plugins.Dependency{{Source: "example", ID: "b", MinVersion: "1.0.0"}}
	index := pluginIndex{"a": a, "b": b}
	if msg := index.check(a, "v2.1.0"); msg != "" {
		t.Fatal(msg)
	}
	b.Source = "other"
	index["b"] = b
	if index.check(a, "v2.1.0") == "" {
		t.Fatal("unbound dependency")
	}
	b.Source = "example"
	b.Requires = []plugins.Dependency{{Source: "example", ID: "a", MinVersion: "1.0.0"}}
	index["b"] = b
	if !strings.Contains(index.check(a, "v2.1.0"), "循环") {
		t.Fatal("cycle")
	}
	a.MinController = "2.2.0"
	if !strings.Contains(index.check(a, "v2.1.0"), "2.2.0") {
		t.Fatal("controller version")
	}
	a.Resources = []plugins.Resource{{Key: "notes", Limit: 1}}
	d, _ := a.migrate(pluginRuntime{})
	value := "x"
	req := pluginResourceRequest{Resource: "notes", Operation: "create", Key: "a", Value: &value}
	if e := req.apply(a, &d); e != nil {
		t.Fatal(e)
	}
	req.Key = "b"
	if e := req.apply(a, &d); e == nil {
		t.Fatal("resource overflow")
	}
	a.Resources = nil
	if _, msg := a.migrate(d); msg == "" {
		t.Fatal("silent resource loss")
	}
}
