package control

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/market"
	"github.com/Loong1996/HopAxis/v2/internal/market/archive"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

func TestMarketSourceRegistrationArchives(t *testing.T) {
	opts := lightTestOptions(t)
	pub, key, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOPAXIS_MARKET_SOURCES", "")
	t.Setenv("HOPAXIS_MARKET_REGISTRY", fmt.Sprintf(`[
  {"kind":"market","id":"a","key":"%x"},{"kind":"market","id":"b","key":"%x","url":"https://example.invalid/private.json"},
  {"kind":"plugins","id":"repo","key":"%x","github":"https://github.com/Org/Repo","ref":"main","path":"plugins.json"},
  {"kind":"plugins","id":"local","key":"%x"}]`, pub, pub, pub, pub))
	_, guest, admin := appTestConsole(t, opts)
	getPlugins := func() remotePluginStatus {
		b, _ := admin.call(t, "GET /plugins/remote", "", 200)
		var status remotePluginStatus
		if e := json.Unmarshal(b, &status); e != nil || strings.Contains(string(b), fmt.Sprintf("%x", pub)) {
			t.Fatal(e)
		}
		return status
	}
	c := getPlugins()
	d := marketList(t, admin)
	if len(c.Sources) != 0 || len(c.Candidates) != 2 || len(d.Candidates) != 2 || len(d.Sources) != 1 {
		t.Fatal(c, d)
	}
	guest.call(t, "POST /market/sources", "{}", 401)
	guest.call(t, "POST /plugins/remote/sources", "{}", 401)
	post := func(route string, value any, code int) []byte {
		t.Helper()
		raw, _ := admin.call(t, "POST "+route, marketJSON(t, value), code)
		return raw
	}
	post("/plugins/remote/inspect", map[string]any{"source": "repo", "url": "https://example.invalid"}, 400)
	post("/market/sources", map[string]any{"revision": 1, "action": "add", "pins": []string{"x"}, "url": "https://example.invalid"}, 400)
	post("/plugins/remote/inspect", map[string]any{"source": "repo"}, 409)
	for _, x := range []struct {
		route   string
		rev     int64
		options []market.Candidate
	}{{"/plugins/remote/sources", c.Revision, c.Candidates}, {"/market/sources", d.Revision, d.Candidates}} {
		req := sourceSelection{Revision: x.rev, Action: "add", Pins: []string{x.options[0].Pin, x.options[0].Pin}}
		post(x.route, req, 409)
		req.Pins[1] = "untrusted"
		post(x.route, req, 409)
		req.Pins[1] = x.options[1].Pin
		post(x.route, req, 200)
		post(x.route, req, 409)
	}
	c = getPlugins()
	d = marketList(t, admin)
	if len(c.Sources) != 2 || c.Sources[0].Host != "raw.githubusercontent.com" || len(d.Sources) != 3 {
		t.Fatal(c, d)
	}
	// A registered publisher cannot be overwritten by a hash-only import.
	manifest := pluginTestManifest("platform", "1.0.0")
	post("/plugins/sources", plugins.Package{Source: "repo", SHA256: identity.Hash(manifest), Manifest: manifest}, 409)
	bundle := pluginTestBundle(t, key, "repo", 2, manifest)
	pack := func(format, name, body string) []byte {
		b, e := archive.Pack(format, map[string][]byte{name: []byte(body)})
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	for _, format := range []string{"zip", "tgz"} {
		req := map[string]any{"source": "repo", "archive": pack(format, "plugins.json", bundle)}
		post("/plugins/remote/check", req, 200)
		post("/plugins/remote/import", req, 200)
		req["archive"] = pack(format, "plugins.json", pluginTestBundle(t, key, "repo", 1, manifest))
		post("/plugins/remote/import", req, 409)
		req["archive"] = pack(format, "plugins.json", bundle+"!")
		post("/plugins/remote/import", req, 422)
		pkg := d.Catalog[0].Manifest
		pkg.ID = "mod-team"
		pkg.Requires = []market.Dependency{{ID: "dns"}}
		signed, e := market.Sign("a", 1, [][]byte{[]byte(marketJSON(t, pkg))}, key)
		if e != nil {
			t.Fatal(e)
		}
		input := map[string]any{"source": "a", "archive": pack(format, "market.json", string(signed)), "revision": marketList(t, admin).Revision}
		post("/market/check", input, 200)
		post("/market/import", input, 200)
		for _, x := range []struct{ route, id, name, content string }{{"/market/download", "a", "market.json", string(signed)}, {"/plugins/remote/download", "repo", "plugins.json", bundle}} {
			var file marketFile
			b := post(x.route, marketDownload{Format: format, Sources: []string{x.id}}, 200)
			if json.Unmarshal(b, &file) != nil || identity.Hash(string(file.Data)) != file.Digest {
				t.Fatal("download hash mismatch")
			}
			raw, e := archive.Open(file.Data, x.name, 2<<20)
			if e != nil || string(raw) != x.content {
				t.Fatal("signed bytes changed", e)
			}
		}
	}
	var file marketFile
	download := post("/market/download", marketDownload{Format: "zip", Sources: []string{"a", "example"}}, 200)
	if json.Unmarshal(download, &file) != nil {
		t.Fatal("download")
	}
	reader, e := zip.NewReader(bytes.NewReader(file.Data), int64(len(file.Data)))
	if e != nil || len(reader.File) != 2 {
		t.Fatal(e)
	}
	req := pluginChange{ID: "platform", Source: "repo", SHA256: identity.Hash(manifest), Operation: "install"}
	post("/plugins/manage", req, 200)
	remove := sourceSelection{Revision: c.Revision, Action: "remove", Pins: []string{c.Candidates[0].Pin}}
	post("/plugins/remote/sources", remove, 409)
	req.Operation = "disable"
	post("/plugins/manage", req, 200)
	post("/plugins/remote/sources", remove, 200)
	req.Operation = "enable"
	post("/plugins/manage", req, 409)
	post("/plugins/remote/download", marketDownload{Format: "zip", Sources: []string{"repo"}}, 409)
	post("/plugins/remote/import", map[string]string{"source": "repo", "bundle": bundle}, 409)
	manual := pluginTestManifest("other", "1.0.0")
	upload := map[string]any{"source": "custom", "sha256": identity.Hash(manual), "archive": pack("tgz", "plugin.json", manual+" ")}
	post("/plugins/sources", upload, 422)
	upload["archive"] = pack("zip", "plugin.json", manual)
	post("/plugins/sources", upload, 200)
	appTestChange(t, admin, "enable", "dns")
	d = marketList(t, admin)
	m := d.Catalog[2]
	marketManage(t, admin, "install", m, 200)
	marketManage(t, admin, "enable", m, 200)
	raw, _ := admin.call(t, "GET /apps", "", 200)
	var view struct {
		Dependents map[string][]string `json:"dependents"`
	}
	if json.Unmarshal(raw, &view) != nil || len(view.Dependents["dns"]) != 1 || !strings.Contains(view.Dependents["dns"][0], m.ID) {
		t.Fatal("dependency not shown")
	}
	post("/market/sources", sourceSelection{Revision: marketList(t, admin).Revision, Action: "remove", Pins: []string{d.Candidates[0].Pin}}, 409)
	marketManage(t, admin, "disable", m, 200)
	post("/market/sources", sourceSelection{Revision: marketList(t, admin).Revision, Action: "remove", Pins: []string{d.Candidates[0].Pin}}, 200)
	marketManage(t, admin, "enable", m, 409)
}
