package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginStoreHTTP(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	t.Setenv("HOPAXIS_PLUGIN_CATALOGS", "")
	t.Setenv("HOPAXIS_PLUGIN_CATALOG_SOURCE", "")
	t.Setenv("HOPAXIS_PLUGIN_CATALOG_URL", "")
	t.Setenv("HOPAXIS_PLUGIN_CATALOG_KEY", "")
	s, _ := fixture(t)
	h := s.Handler()
	request := func(path string, body []byte, token string, want int) []byte {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		req := httptest.NewRequest(method, "https://local.invalid/api/v2/"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: "session"})
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s returned %d, want %d: %s", path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	request("plugins", nil, "", 401)
	s.sessions[identity.Hash("session")] = time.Now().Add(time.Minute)
	request("keys", []byte(`{"name":"plugin-test","scope":"write"}`), "", 428)
	s.mu.Lock()
	s.rememberVerification(identity.Hash("session"))
	s.mu.Unlock()
	raw := request("keys", []byte(`{"name":"plugin-test","scope":"write"}`), "", 200)
	var key struct{ Token string }
	if err := json.Unmarshal(raw, &key); err != nil {
		t.Fatal(err)
	}
	request("plugins", nil, key.Token, 403)
	request("plugins/sources", []byte("{}"), key.Token, 403)
	request("plugins/remote/check", []byte("{}"), key.Token, 403)
	request("plugins/remote/import", []byte("{}"), key.Token, 403)
	request("plugins/remote/refresh", []byte("{}"), key.Token, 403)
	request("plugins/prepare", []byte("{}"), key.Token, 403)
	call := func(path string, v any, want int) {
		t.Helper()
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		request("plugins/"+path, b, "", want)
	}
	get := func() pluginStoreView {
		t.Helper()
		raw := request("plugins", nil, "", 200)
		var view pluginStoreView
		if e := json.Unmarshal(raw, &view); e != nil {
			t.Fatal(e)
		}
		return view
	}
	example := func(name string) plugins.Package {
		b, e := os.ReadFile("../../plugins/" + name + ".json")
		if e != nil {
			t.Fatal(e)
		}
		return plugins.Package{Source: "example", SHA256: identity.Hash(string(b)), Manifest: string(b)}
	}
	a, b := example("node-info"), example("node-info-v2")
	wrong := a
	wrong.SHA256 = b.SHA256
	call("sources", wrong, 422)
	call("sources", a, 200)
	change := func(op, sha string, want int) {
		t.Helper()
		call("manage", pluginChange{ID: "node-info", Operation: op, SHA256: sha}, want)
	}
	change("install", b.SHA256, 409)
	change("install", a.SHA256, 200)
	change("remove", a.SHA256, 409)
	change("disable", a.SHA256, 200)
	wrong = b
	wrong.Source = "different"
	call("sources", wrong, 409)
	call("sources", b, 200)
	call("sources", a, 409)
	item := get().Items[1]
	if item.Installed.SHA256 != a.SHA256 || item.SHA256 != b.SHA256 || item.Enabled {
		t.Fatal("implicit upgrade", item)
	}
	change("upgrade", b.SHA256, 200)
	if item := get().Items[1]; item.Enabled || item.Installed.Version != "1.1.0" {
		t.Fatal(item)
	}
	change("enable", b.SHA256, 200)
	change("uninstall", b.SHA256, 200)
	change("remove", b.SHA256, 200)
	view := get()
	if len(view.Items) != 1 || len(view.Events) != 8 || view.Events[0].Action != "plugin_remove" {
		t.Fatal(view)
	}
}

func TestPluginNodeExchange(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	s, _ := fixture(t)
	p := plugins.Builtin()
	peer := join(t, s, "a")
	change := func(op string) {
		t.Helper()
		if e := s.changePlugin(pluginChange{ID: "bbr", SHA256: p.SHA256, Operation: op}); e != nil {
			t.Fatal(e)
		}
	}
	change("install")
	action := pluginAction{ID: "bbr", SHA256: p.SHA256, Node: "a", Action: spec.PluginPlan, Target: &spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq"}}
	if _, e := s.queuePlugin(action); e == nil {
		t.Fatal("unnegotiated")
	}
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.PluginFeature}}}
	if reply, e := s.exchange(peer, report); e != nil || !slices.Contains(reply.Features, spec.PluginFeature) {
		t.Fatalf("plugin negotiation failed %v %v", reply.Features, e)
	}
	bad := action
	bad.Action = spec.PluginInfo
	bad.Target = nil
	if _, e := s.queuePlugin(bad); e == nil {
		t.Fatal("undeclared action")
	}
	exchange := func(node string, r *spec.PluginReceipt, ready bool) *spec.PluginReply {
		t.Helper()
		if ready && node == "a" {
			report.Plugin = r
			reply, e := s.exchange(peer, report)
			if e != nil {
				t.Fatal(e)
			}
			return reply.Plugin
		}
		var reply *spec.PluginReply
		if e := s.db.Update(func(tx *sql.Tx) error {
			var e error
			reply, e = pluginExchange(tx, node, r, ready)
			return e
		}); e != nil {
			t.Fatal(e)
		}
		return reply
	}
	queue := func() spec.PluginCommand {
		t.Helper()
		c, e := s.queuePlugin(action)
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	store := func() pluginStoreView {
		t.Helper()
		v, e := s.pluginStore()
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	c := queue()
	if _, e := s.queuePlugin(action); e == nil {
		t.Fatal("duplicate pending task")
	}
	if exchange("a", nil, false) != nil || exchange("ix", nil, true) != nil {
		t.Fatal("wrong recipient or scheduling")
	}
	if r := exchange("a", nil, true); r == nil || r.Command == nil || r.Command.ID != c.ID {
		t.Fatal(r)
	}
	ack := &spec.PluginReceipt{ID: c.ID, OS: "linux", Arch: "arm64", Current: &spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq"}, Available: []string{"cubic", "bbr"}}
	exchange("ix", ack, true)
	if len(store().Plans) != 0 {
		t.Fatal("wrong identity accepted")
	}
	invalid := *ack
	invalid.Available = []string{"cubic"}
	report.Plugin = &invalid
	if _, e := s.exchange(peer, report); e == nil || len(store().Plans) != 0 {
		t.Fatal("accepted a plan missing its requested algorithm")
	}
	for range 2 {
		if reply := exchange("a", ack, true); reply == nil || reply.Ack != c.ID || reply.Command != nil {
			t.Fatal(reply)
		}
	}
	if v := store(); len(v.Plans) != 1 || v.Plans[0].Target.Algorithm != "bbr" || v.Jobs[0].Status != "succeeded" || len(v.Events) != 3 {
		t.Fatal(v)
	}
	c = queue()
	exchange("a", &spec.PluginReceipt{ID: c.ID, Error: "不可用"}, true)
	if v := store(); len(v.Plans) != 1 || v.Jobs[0].Status != "failed" {
		t.Fatal(v)
	}
	c = queue()
	change("disable")
	if _, e := s.queuePlugin(action); e == nil {
		t.Fatal("disabled")
	}
	ack.ID = c.ID
	exchange("a", ack, true)
	if store().Jobs[0].Status != "cancelled" {
		t.Fatal("late ack")
	}
	change("enable")
	if e := s.changePlugin(pluginChange{ID: "bbr", Operation: "clear", SHA256: p.SHA256, Node: "a"}); e != nil || len(store().Plans) > 0 {
		t.Fatal("could not clear stored plan", e)
	}
	ack.ID = queue().ID
	exchange("a", ack, true)
	if len(store().Plans) != 1 {
		t.Fatal("could not restore plan")
	}
	queue()
	if _, e := s.registration("a", true); e != nil {
		t.Fatal(e)
	}
	if v := store(); len(v.Plans) != 0 || v.Jobs[0].Status != "revoked" {
		t.Fatal(v)
	}
	change("uninstall")
}
