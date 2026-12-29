package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

func TestPluginRemoteControl(t *testing.T) {
	for _, name := range []string{"HOPAXIS_DB_DRIVER", "HOPAXIS_DB_DSN_FILE", "HOPAXIS_PLUGIN_CATALOGS", "HOPAXIS_PLUGIN_CATALOG_URL", "HOPAXIS_PLUGIN_CATALOG_KEY", "HOPAXIS_PLUGIN_CATALOG_SOURCE"} {
		t.Setenv(name, "")
	}
	s, _ := fixture(t)
	guest := testConsole(t, s)
	guest.call(t, "GET /plugins/remote", "", 401)
	guest.call(t, "POST /plugins/remote/refresh", "{}", 401)
	admin := guest.login(t)
	status := func(api webClient) remotePluginStatus {
		raw, _ := api.call(t, "GET /plugins/remote", "", 200)
		var out remotePluginStatus
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if status(admin).Enabled {
		t.Fatal("enabled by default")
	}
	admin.call(t, "POST /plugins/remote/refresh", "{}", 409)
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(pub)
	const endpoint = "https://catalog.invalid/private-path"
	t.Setenv("HOPAXIS_PLUGIN_CATALOG_URL", endpoint)
	t.Setenv("HOPAXIS_PLUGIN_CATALOG_KEY", key)
	t.Setenv("HOPAXIS_PLUGIN_CATALOG_SOURCE", "lab")
	api := testConsole(t, s).login(t)
	if v := status(api); !v.Enabled || v.Host != "catalog.invalid" || v.Source != "lab" || v.Last != nil {
		t.Fatal(v)
	}
	api.call(t, "POST /plugins/remote/refresh", `{"url":"https://other.invalid"}`, 400)
	api.call(t, "POST /plugins/remote/refresh?source=x", "{}", 400)
	api.call(t, "POST /plugins/remote/refresh", "null", 400)
	remote, err := plugins.NewRemote(endpoint, "lab", key)
	if err != nil {
		t.Fatal(err)
	}
	manifest := func(id, version string) string {
		return fmt.Sprintf(`{"id":%q,"version":%q,"name":"节点","description":"只读","actions":["node.info"]}`, id, version)
	}
	merge := func(revision int, want int, manifests ...string) {
		t.Helper()
		var entries []map[string]string
		for _, m := range manifests {
			entries = append(entries, map[string]string{"manifest": m, "sha256": identity.Hash(m)})
		}
		payload, err := json.Marshal(map[string]any{"format": "hopaxis.plugins.v1", "source": "lab", "revision": revision, "packages": entries})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string][]byte{"payload": payload, "signature": ed25519.Sign(priv, payload)})
		if err != nil {
			t.Fatal(err)
		}
		c, err := remote.Verify(raw)
		if err != nil {
			t.Fatal(err)
		}
		n, err := s.mergeRemotePlugins(c, remote.Fingerprint())
		if want < 0 {
			if err == nil || n != 0 {
				t.Fatalf("expected rejection, got %d %v", n, err)
			}
		} else if err != nil || n != want {
			t.Fatalf("got %d changes, want %d: %v", n, want, err)
		}
	}
	store := func() pluginStoreView {
		v, err := s.pluginStore()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a, b, c := manifest("sample", "1.0.0"), manifest("sample", "1.1.0"), manifest("third", "1.0.0")
	merge(2, 1, a)
	merge(2, 0, a)
	if v := store(); len(v.Items) != 2 || v.Items[1].Installed != nil || len(v.Jobs) != 0 {
		t.Fatal(v)
	}
	change := func(op, m string) {
		if err := s.changePlugin(pluginChange{ID: "sample", SHA256: identity.Hash(m), Operation: op}); err != nil {
			t.Fatal(err)
		}
	}
	change("install", a)
	merge(1, -1, b)
	merge(2, -1, b)
	merge(3, 1, b)
	merge(4, -1, c, a)
	merge(4, -1, strings.Replace(b, "只读", "不同", 1))
	if v := store(); len(v.Items) != 2 || v.Items[1].SHA256 != identity.Hash(b) || v.Items[1].Installed.SHA256 != identity.Hash(a) || v.Events[0].Action != "plugin_remote_refresh" {
		t.Fatal(v)
	}
	if v := status(api); v.Last == nil || v.Last.Revision != 3 || len(v.Packages) != 1 {
		t.Fatal(v)
	}
	merge(4, 1, c)
	if len(store().Items) != 3 {
		t.Fatal("delta removed old package")
	}
	change("upgrade", b)
	change("uninstall", b)
	change("remove", b)
	merge(5, -1, a)
	newer := manifest("sample", "2.0.0")
	if err := s.importPlugin(plugins.Package{Source: "lab", Manifest: newer, SHA256: identity.Hash(newer)}); err == nil {
		t.Fatal("offline signature bypass")
	}
	merge(5, 1, b, c)
	other := manifest("local", "1.0.0")
	if err := s.importPlugin(plugins.Package{Source: "offline", Manifest: other, SHA256: identity.Hash(other)}); err != nil {
		t.Fatal(err)
	}
	merge(6, -1, manifest("local", "2.0.0"))
}
