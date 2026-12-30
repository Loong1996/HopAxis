package control

import (
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

// Stop before any bytes of HTTP data leave the client. This tests the full
// authority chain without adding a test root to the controller's trust store.
func TestPluginCatalogOperationPinned(t *testing.T) {
	opts := lightTestOptions(t)
	pub, key, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	var requests atomic.Int32
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		requests.Add(1)
		return nil, errors.New("isolated test TLS rejection")
	}}
	srv.StartTLS()
	defer srv.Close()
	config := func(path string) {
		t.Setenv("HOPAXIS_PLUGIN_CATALOGS", fmt.Sprintf(`[{"source":"pinned","url":%q,"key":"%x"}]`, srv.URL+path, pub))
	}
	config("/catalog")
	s, _, admin := appTestConsole(t, opts)
	post := func(route string, body any, code int) {
		t.Helper()
		admin.call(t, "POST /plugins/"+route, pluginTestJSON(t, body), code)
	}
	manifest := `{"id":"self-check","version":"1.0.0","name":"检查自身版本","description":"只读","actions":[],"operations":[{"action":"catalog.check","access":"read"}]}`
	post("remote/import", map[string]string{"source": "pinned", "bundle": pluginTestBundle(t, key, "pinned", 1, manifest)}, 200)
	p := pluginTarget{"self-check", "pinned", identity.Hash(manifest)}
	post("manage", pluginChange{ID: p.ID, Source: p.Source, SHA256: p.SHA256, Operation: "install"}, 200)
	binding := func() pluginBinding {
		state, e := s.pluginPermissions(p)
		if e != nil || state.RepositoryHost == "" || state.RepositoryPin == "" {
			t.Fatal(e, state)
		}
		return pluginBinding{p, pluginScope{Action: plugins.CatalogCheck}, state.Revision}
	}
	post("operations/read", binding(), 403)
	yes := true
	b := binding()
	b.Node = "other"
	post("permissions/change", pluginConsent{b, &yes, true}, 422)
	post("permissions/change", pluginConsent{binding(), &yes, true}, 200)
	post("operations/read", map[string]any{"url": srv.URL + "/target"}, 400)
	if requests.Load() != 0 {
		t.Fatal("fetched without explicit request")
	}
	b = binding()
	post("operations/read", b, 502)
	if requests.Load() != 1 {
		t.Fatal("unexpected retries", requests.Load())
	}
	config("/changed")
	post("operations/read", b, 403)
	if requests.Load() != 1 {
		t.Fatal("changed URL inherited grant")
	}
}

func TestPluginSignerRotationCannotClaimInstalledSnapshot(t *testing.T) {
	opts := lightTestOptions(t)
	first, oldKey, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	second, newKey, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	selectKey := func(pub ed25519.PublicKey) {
		t.Setenv("HOPAXIS_PLUGIN_CATALOGS", fmt.Sprintf(`[{"source":"team","key":"%x"}]`, pub))
	}
	selectKey(first)
	s, _, admin := appTestConsole(t, opts)
	old := pluginTestManifest("platform", "1.0.0")
	incoming := pluginTestManifest("platform", "2.0.0")
	importSigned := func(api webClient, seq int, priv ed25519.PrivateKey, raw string) {
		api.call(t, "POST /plugins/remote/import", pluginTestJSON(t, map[string]string{"source": "team", "bundle": pluginTestBundle(t, priv, "team", seq, raw)}), 200)
	}
	importSigned(admin, 1, oldKey, old)
	target := pluginTarget{"platform", "team", identity.Hash(old)}
	admin.call(t, "POST /plugins/manage", pluginTestJSON(t, pluginChange{ID: target.ID, Source: target.Source, Operation: "install", SHA256: target.SHA256}), 200)
	admin.call(t, "POST /plugins/runtime", pluginTestJSON(t, target), 200)
	selectKey(second)
	admin = testConsole(t, s).login(t)
	importSigned(admin, 2, newKey, incoming)
	admin.call(t, "POST /plugins/runtime", pluginTestJSON(t, target), 409)
	target.SHA256 = identity.Hash(incoming)
	admin.call(t, "POST /plugins/manage", pluginTestJSON(t, pluginChange{ID: target.ID, Source: target.Source, Operation: "upgrade", SHA256: target.SHA256}), 200)
	admin.call(t, "POST /plugins/runtime", pluginTestJSON(t, target), 200)
}
