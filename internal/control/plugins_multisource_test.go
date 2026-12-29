package control

import (
	"crypto/ed25519"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

func pluginTestJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func pluginTestBundle(t *testing.T, key ed25519.PrivateKey, source string, revision int, manifests ...string) string {
	t.Helper()
	var entries []map[string]string
	for _, m := range manifests {
		entries = append(entries, map[string]string{"manifest": m, "sha256": identity.Hash(m)})
	}
	payload := []byte(pluginTestJSON(t, map[string]any{"format": "hopaxis.plugins.v1", "source": source, "revision": revision, "packages": entries}))
	return pluginTestJSON(t, map[string][]byte{"payload": payload, "signature": ed25519.Sign(key, payload)})
}

func pluginTestManifest(id, v string) string {
	return fmt.Sprintf(`{"id":%q,"version":%q,"name":"平台检查","description":"只读","actions":["node.info"]}`, id, v)
}

func TestPluginMultipleSignedSources(t *testing.T) {
	if os.Getenv("HOPAXIS_RUNTIME_TEST") != "PluginMultipleSignedSources" {
		t.Setenv("HOPAXIS_DB_DRIVER", "")
		t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	}
	for _, key := range []string{"HOPAXIS_PLUGIN_CATALOG_URL", "HOPAXIS_PLUGIN_CATALOG_SOURCE", "HOPAXIS_PLUGIN_CATALOG_KEY"} {
		t.Setenv(key, "")
	}
	aPub, a, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	bPub, b, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`[{"source":"cn","key":"%x","url":"https://127.0.0.1:1/private/catalog.json"},{"source":"local","key":"%x"}]`, aPub, bPub)
	t.Setenv("HOPAXIS_PLUGIN_CATALOGS", cfg)
	s, _ := fixture(t)
	guest := testConsole(t, s)
	const check = "POST /plugins/remote/check"
	const commit = "POST /plugins/remote/import"
	const refresh = "POST /plugins/remote/refresh"
	for _, route := range []string{check, commit} {
		guest.call(t, route, "{}", 401)
	}
	api := guest.login(t)
	status := func() remotePluginStatus {
		t.Helper()
		raw, _ := api.call(t, "GET /plugins/remote", "", 200)
		var v remotePluginStatus
		if err := json.Unmarshal(raw, &v); err != nil || strings.Contains(string(raw), "/private") || strings.Contains(string(raw), hex.EncodeToString(aPub)) {
			t.Fatal("invalid status or exposed configuration", err)
		}
		return v
	}
	store := func() pluginStoreView {
		t.Helper()
		raw, _ := api.call(t, "GET /plugins", "", 200)
		var v pluginStoreView
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	post := func(route, source, bundle string, want int) catalogResult {
		t.Helper()
		raw, _ := api.call(t, route, pluginTestJSON(t, map[string]string{"source": source, "bundle": bundle}), want)
		var v catalogResult
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	plain := func(source, manifest string, want int) {
		t.Helper()
		api.call(t, "POST /plugins/sources", pluginTestJSON(t, plugins.Package{Source: source, Manifest: manifest, SHA256: identity.Hash(manifest)}), want)
	}
	change := func(source, op, manifest string, want int) {
		t.Helper()
		api.call(t, "POST /plugins/manage", pluginTestJSON(t, pluginChange{ID: "platform", Source: source, Operation: op, SHA256: identity.Hash(manifest)}), want)
	}
	if v := status(); !v.Enabled || len(v.Sources) != 2 || v.Source != "" || v.Sources[0].Source != "cn" || v.Sources[0].Host != "127.0.0.1:1" || v.Sources[1].Host != "" {
		t.Fatal(v)
	}
	api.call(t, refresh, "{}", 409)
	api.call(t, refresh, `{"source":"missing"}`, 409)
	api.call(t, refresh, `{"source":"local"}`, 409)
	api.call(t, refresh, `{"source":"cn","url":"https://127.0.0.1:1"}`, 400)
	api.call(t, commit, `{"source":"cn","key":"override"}`, 400)
	api.call(t, check+"?source=cn", "{}", 400)

	first, second, other := pluginTestManifest("platform", "1.0.0"), pluginTestManifest("platform", "1.1.0"), pluginTestManifest("other", "1.0.0")
	one := pluginTestBundle(t, a, "cn", 7, first)
	two := pluginTestBundle(t, a, "cn", 8, second)
	plain("cn", first, 409)
	post(commit, "missing", one, 409)
	post(commit, "local", one, 422)
	post(commit, "cn", pluginTestBundle(t, b, "cn", 7, first), 422)
	post(commit, "cn", pluginTestBundle(t, a, "cn", 7, strings.Replace(first, "node.info", "bbr.apply", 1)), 422)
	post(commit, "cn", pluginTestBundle(t, a, "cn", 7, strings.Replace(first, "platform", "bbr", 1)), 422)
	post(check, "cn", strings.Repeat("x", (2<<20)+1), 422)
	if r := post(check, "cn", one, 200); r.Revision != 7 || r.Changed != 1 || len(r.Items) != 1 || r.Items[0].Change != "add" || r.Items[0].ID != "platform" || r.Fingerprint != status().Sources[0].Fingerprint {
		t.Fatal(r)
	}
	if v := store(); len(v.Items) != 1 || len(v.Events) != 0 || status().Sources[0].Last != nil || len(status().Packages) != 0 {
		t.Fatal("preview or rejection changed the database", v)
	}
	post(commit, "cn", one, 200)
	change("local", "install", first, 409)
	change("cn", "install", first, 200)
	if r := post(check, "cn", two, 200); r.Items[0].Change != "update" {
		t.Fatal(r)
	}
	// A different source cannot claim the same ID, even if the bytes are
	// identical or the version is newer. Its independent head must not move.
	for _, m := range []string{first, second} {
		post(commit, "local", pluginTestBundle(t, b, "local", 1, other, m), 409)
	}
	if v := status(); v.Sources[1].Last != nil || len(v.Packages) != 1 || len(store().Items) != 2 {
		t.Fatal("partial cross-source import", v)
	}
	post(commit, "local", pluginTestBundle(t, b, "local", 1, other), 200)
	if r := post(commit, "cn", one, 200); r.Unchanged != 1 || r.Changed != 0 {
		t.Fatal(r)
	}
	// Advance via the online merge path after preview. Stale confirmation
	// may not revive an older revision or replace equal-version bytes.
	remote, err := plugins.NewRemote("https://127.0.0.1:1/private/catalog.json", "cn", hex.EncodeToString(aPub))
	if err != nil {
		t.Fatal(err)
	}
	c, err := remote.Verify([]byte(pluginTestBundle(t, a, "cn", 9, second)))
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.mergeRemotePlugins(c, remote.Fingerprint()); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	post(commit, "cn", two, 409)
	post(check, "cn", pluginTestBundle(t, a, "cn", 9, first), 409)
	post(commit, "cn", pluginTestBundle(t, a, "cn", 10, strings.Replace(second, "只读", "不同", 1)), 409)
	if v := store(); len(v.Items) != 3 || v.Items[2].SHA256 != identity.Hash(second) || v.Items[2].Installed.SHA256 != identity.Hash(first) || len(v.Jobs) != 0 {
		t.Fatal(v)
	}
	if v := status(); v.Sources[0].Last.Revision != 9 || v.Sources[0].Last.Offline || !v.Sources[1].Last.Offline || v.Packages["platform"].Fingerprint != remote.Fingerprint() {
		t.Fatal(v)
	}
	change("cn", "upgrade", second, 200)
	change("cn", "uninstall", second, 200)
	change("cn", "remove", second, 200)
	post(commit, "local", pluginTestBundle(t, b, "local", 2, second), 409)
	post(commit, "cn", pluginTestBundle(t, a, "cn", 10, first), 409)
	plain("unsigned", second, 409)

	// Removing configuration does not forget a publisher, and rotating its
	// key keeps the original revision and package-version history.
	t.Setenv("HOPAXIS_PLUGIN_CATALOGS", "")
	api = testConsole(t, s).login(t)
	if v := status(); v.Enabled || len(v.Packages) != 2 {
		t.Fatal(v)
	}
	plain("cn", pluginTestManifest("new", "1.0.0"), 409)
	post(commit, "cn", two, 409)
	t.Setenv("HOPAXIS_PLUGIN_CATALOGS", fmt.Sprintf(`[{"source":"cn","key":"%x"}]`, bPub))
	api = testConsole(t, s).login(t)
	if v := status(); v.Last.Revision != 9 || v.Last.Fingerprint == v.Fingerprint {
		t.Fatal(v)
	}
	post(commit, "cn", two, 422)
	post(commit, "cn", pluginTestBundle(t, b, "cn", 8, second), 409)
	post(commit, "cn", pluginTestBundle(t, b, "cn", 10, second), 200)
	if v := store(); len(v.Items) != 3 || v.Items[2].Installed != nil || v.Events[0].Action != "plugin_signed_import" {
		t.Fatal(v)
	}
}

func TestPluginCatalogBatchCapacity(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	s, _ := fixture(t)
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := plugins.NewRemote("https://127.0.0.1/catalog.json", "lab", hex.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}
	catalog := func(revision int, manifests ...string) plugins.Catalog {
		t.Helper()
		c, err := remote.Verify([]byte(pluginTestBundle(t, priv, "lab", revision, manifests...)))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	legacy := pluginTestManifest("platform", "1.0.0")
	if err := s.importPlugin(plugins.Package{Source: "lab", Manifest: legacy, SHA256: identity.Hash(legacy)}); err != nil {
		t.Fatal(err)
	}
	batch := []string{legacy}
	for i := range 99 {
		batch = append(batch, pluginTestManifest(fmt.Sprintf("test-%d", i), "1.0.0"))
	}
	if _, err := s.mergeRemotePlugins(catalog(1, batch[1:]...), remote.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	// No new slots are needed for the first signed copy of the same
	// offline item and an in-place update at the 100-entry limit.
	batch[1] = pluginTestManifest("test-0", "2.0.0")
	if n, err := s.mergeRemotePlugins(catalog(2, batch...), remote.Fingerprint()); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	over := catalog(3, pluginTestManifest("platform", "2.0.0"), pluginTestManifest("overflow", "1.0.0"))
	for _, mode := range []string{pluginCatalogPreview, pluginCatalogImport, pluginCatalogRefresh} {
		if _, err := s.processCatalog(over, remote.Fingerprint(), mode); err == nil {
			t.Fatal("exceeded store limit", mode)
		}
	}
	state, err := loadRemotePlugins(s.db)
	if err != nil || len(state.Packages) != 100 || state.Heads["lab"].Revision != 2 || state.Packages["platform"].SHA256 != identity.Hash(legacy) {
		t.Fatal("over-capacity batch changed trust records", err)
	}
	view, err := s.pluginStore()
	if err != nil || len(view.Items) != 101 || view.Items[1].Version != "1.0.0" {
		t.Fatal("over-capacity batch changed store", err)
	}
}

func TestPluginCatalogRefreshSelection(t *testing.T) {
	for _, name := range []string{"HOPAXIS_DB_DRIVER", "HOPAXIS_DB_DSN_FILE", "HOPAXIS_PLUGIN_CATALOG_URL", "HOPAXIS_PLUGIN_CATALOG_SOURCE", "HOPAXIS_PLUGIN_CATALOG_KEY"} {
		t.Setenv(name, "")
	}
	// Stop at ClientHello. This tests which host the admin route actually
	// contacts without changing any trust roots or talking to an external site.
	host := func(calls *atomic.Int32) string {
		srv := httptest.NewUnstartedServer(http.NotFoundHandler())
		srv.Config.ErrorLog = log.New(io.Discard, "", 0)
		srv.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			calls.Add(1)
			return nil, errors.New("test TLS rejection")
		}}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return srv.URL
	}
	var a, b atomic.Int32
	key, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_PLUGIN_CATALOGS", fmt.Sprintf(`[{"source":"a","key":"%x","url":%q},{"source":"b","key":"%x","url":%q}]`, key, host(&a), key, host(&b)))
	s, _ := fixture(t)
	catalogs := configuredPluginCatalogs()
	if catalogs.err != nil {
		t.Fatal(catalogs.err)
	}
	mux := http.NewServeMux()
	s.pluginRemoteRoutes(mux, catalogs)
	s.sessions[identity.Hash("session")] = time.Now().Add(time.Minute)
	refresh := func(body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "https://local.invalid/api/v2/plugins/remote/refresh", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: cookieName, Value: "session"})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s = %d want %d: %s", body, w.Code, want, w.Body.String())
		}
	}
	refresh("{}", 409)
	refresh(`{"source":"unknown"}`, 409)
	catalogs.byID["a"].refreshing.Lock()
	refresh(`{"source":"a"}`, 409)
	refresh(`{"source":"b"}`, 502)
	catalogs.byID["a"].refreshing.Unlock()
	if a.Load() != 0 || b.Load() != 1 {
		t.Fatal("unexpected fetches", a.Load(), b.Load())
	}
	refresh(`{"source":"a"}`, 502)
	if a.Load() != 1 || b.Load() != 1 {
		t.Fatal("unexpected retry or fallback", a.Load(), b.Load())
	}
	if state, err := loadRemotePlugins(s.db); err != nil || len(state.Heads) != 0 || len(state.Packages) != 0 {
		t.Fatal(state, err)
	}
}
