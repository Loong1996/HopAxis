package control

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestControlledPluginPermissionsAndDelivery(t *testing.T) {
	s, c := fixture(t)
	edge := join(t, s, "a")
	join(t, s, "ix")
	guest := testConsole(t, s)
	admin := guest.login(t)
	other := guest.login(t)
	call := func(w webClient, path string, req any, want int, dst any) {
		t.Helper()
		raw, e := json.Marshal(req)
		if e != nil {
			t.Fatal(e)
		}
		body, _ := w.call(t, "POST /plugins/"+path, string(raw), want)
		if dst != nil {
			if err := json.Unmarshal(body, dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	guest.call(t, "GET /plugins/market", "", 401)
	admin.call(t, "GET /plugins/market", "", 200)
	var sample plugins.Package
	for _, p := range plugins.Market() {
		if m, _ := p.Verify(); m.ID == "service-operations" {
			sample = p
		}
	}
	if sample.Source == "" {
		t.Fatal("packaged plugin missing")
	}
	call(admin, "sources", sample, 200, nil)
	req := pluginChange{ID: "service-operations", Source: sample.Source, SHA256: sample.SHA256, Operation: "install"}
	call(admin, "manage", req, 200, nil)
	target := pluginTarget{req.ID, req.Source, req.SHA256}
	var view pluginPermissions
	reload := func() { t.Helper(); call(admin, "permissions", target, 200, &view) }
	reload()
	if len(view.Granted) != 0 || view.Revision == "" || len(view.Declarations) < 6 {
		t.Fatal("implicit trust", view)
	}
	bind := func(action, host, service string) pluginBinding {
		return pluginBinding{target, pluginScope{action, host, service}, view.Revision}
	}
	grant := func(action, host, service string, on bool) {
		t.Helper()
		x := pluginConsent{bind(action, host, service), &on, true}
		call(admin, "permissions/change", x, 200, nil)
		call(admin, "permissions/change", x, 409, nil)
		reload()
	}
	agent := func() pluginBinding { return bind(plugins.NodeInformation, "a", "") }
	call(admin, "operations/preview", agent(), 403, nil)
	call(admin, "actions", pluginAction{ID: req.ID, Source: req.Source, SHA256: req.SHA256, Node: "a", Action: spec.PluginInfo}, 409, nil)
	call(guest, "permissions", target, 401, nil)
	st := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "test", Drivers: []string{"native", spec.RestartFeature, spec.PluginFeature}}}
	exchange := func() spec.Reply {
		t.Helper()
		r, e := s.exchange(edge, st)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	exchange()
	grant(plugins.HostStatus, "a", "", true)
	grant(plugins.NodeInformation, "a", "", true)
	call(admin, "operations/read", bind(plugins.HostStatus, "ix", ""), 403, nil)
	call(admin, "operations/preview", bind(plugins.NodeInformation, "ix", ""), 403, nil)
	var summary map[string]any
	call(admin, "operations/read", bind(plugins.HostStatus, "a", ""), 200, &summary)
	if len(summary) != 4 || summary["online"] != true {
		t.Fatal("unexpected read", summary)
	}
	var preview pluginOperationReview
	call(admin, "operations/preview", agent(), 200, &preview)
	s.mu.Lock()
	expired := s.plans[preview.Review]
	expired.expires = time.Now().Add(-time.Minute)
	s.plans[preview.Review] = expired
	s.mu.Unlock()
	call(admin, "operations/apply", pluginRun{preview.Review, true}, 409, nil)
	call(admin, "operations/preview", agent(), 200, &preview)
	call(other, "operations/apply", pluginRun{preview.Review, true}, 409, nil)
	call(admin, "operations/apply", pluginRun{preview.Review, false}, 422, nil)
	grant(plugins.NodeInformation, "a", "", false)
	call(admin, "operations/apply", pluginRun{preview.Review, true}, 409, nil)
	grant(plugins.NodeInformation, "a", "", true)
	call(admin, "operations/preview", agent(), 200, &preview)
	call(admin, "operations/apply", pluginRun{preview.Review, true}, 200, nil)
	call(admin, "operations/apply", pluginRun{preview.Review, true}, 409, nil)
	if cmd := exchange().Plugin; cmd == nil || cmd.Command == nil || cmd.Command.Action != spec.PluginInfo {
		t.Fatal("no controlled Node task")
	}
	grant(plugins.NodeInformation, "a", "", false)
	if cmd := exchange().Plugin; cmd != nil && cmd.Command != nil {
		t.Fatal("revoked task redelivered")
	}

	c.Templates = []spec.Template{{ID: "tpl", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "line", Name: "managed", TemplateID: "tpl", Target: "127.0.0.1:24440", Port: 24441}}
	submit(t, s, c, 1)
	ack := func() {
		t.Helper()
		a := exchange().Target
		if a == nil {
			t.Fatal("missing service assignment")
		}
		st.Applied, st.Operation, st.Status.Revision = a.Generation, a.Operation, a.Revision
		if exchange().Target != nil {
			t.Fatal("repeated acknowledged assignment")
		}
	}
	ack()
	grant(plugins.ServicePause, "a", "line", true)
	grant(plugins.ServiceResume, "a", "line", true)
	call(admin, "operations/preview", bind(plugins.ServicePause, "a", "line"), 200, &preview)
	grant(plugins.ServicePause, "a", "line", false)
	call(admin, "operations/apply", pluginRun{preview.Review, true}, 409, nil)
	grant(plugins.ServicePause, "a", "line", true)
	for _, action := range []string{plugins.ServicePause, plugins.ServiceResume} {
		call(admin, "operations/preview", bind(action, "a", "line"), 200, &preview)
		call(admin, "operations/apply", pluginRun{preview.Review, true}, 200, nil)
		ack()
		cur, e := current(s.db)
		if e != nil || cur.Catalog.Services[0].Disabled != (action == plugins.ServicePause) {
			t.Fatal(action, e)
		}
	}
	req.Operation = "disable"
	call(admin, "manage", req, 200, nil)
	call(admin, "operations/read", bind(plugins.HostStatus, "a", ""), 409, nil)
	req.Operation = "enable"
	call(admin, "manage", req, 200, nil)
	reload()
	if len(view.Granted) != 0 {
		t.Fatal("re-enable restored old trust")
	}
	req.Operation = "uninstall"
	call(admin, "manage", req, 200, nil)
	call(admin, "permissions", target, 404, nil)
	if rows, e := pluginRollbackWarnings(s.db); e != nil || len(rows) == 0 {
		t.Fatal("legacy unsafe manifest missed", e)
	}
	req.Operation = "remove"
	call(admin, "manage", req, 409, nil)
	store, err := s.pluginStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range store.Items {
		if item.ID == req.ID {
			purge := req
			purge.Operation = "purge"
			purge.Revision = item.DataSummary.Revision
			call(admin, "manage", purge, 200, nil)
		}
	}
	call(admin, "manage", req, 200, nil)
	if rows, e := pluginRollbackWarnings(s.db); e != nil || len(rows) != 0 {
		t.Fatal("manifest retained", e)
	}
	body, _ := admin.call(t, "GET /plugins", "", 200)
	for _, message := range []string{"plugin_execute", "plugin_trust", "plugin_revoke", "plugin_read"} {
		if !bytes.Contains(body, []byte(message)) {
			t.Fatal("audit missing", message)
		}
	}
}
func TestControlledPluginUpgradeAndIdentity(t *testing.T) {
	s, _ := fixture(t)
	join(t, s, "a")
	raw := `{"id":"desk","name":"desk","version":"1.0.0","description":"ops","actions":[],"operations":[{"action":"host.status","access":"read"}]}`
	p := plugins.Package{Source: "test", Manifest: raw, SHA256: identity.Hash(raw)}
	install := func(op string) pluginTarget {
		t.Helper()
		if err := s.importPlugin(p); err != nil {
			t.Fatal(err)
		}
		if err := s.changePlugin(pluginChange{ID: "desk", Source: p.Source, SHA256: p.SHA256, Operation: op}); err != nil {
			t.Fatal(err)
		}
		return pluginTarget{"desk", p.Source, p.SHA256}
	}
	target := install("install")
	trust := func(target pluginTarget) pluginBinding {
		t.Helper()
		v, e := s.pluginPermissions(target)
		if e != nil {
			t.Fatal(e)
		}
		b := pluginBinding{target, pluginScope{Action: plugins.HostStatus, Node: "a"}, v.Revision}
		yes := true
		if e = s.changePluginTrust(pluginConsent{b, &yes, true}); e != nil {
			t.Fatal(e)
		}
		v, e = s.pluginPermissions(target)
		if e != nil {
			t.Fatal(e)
		}
		b.Revision = v.Revision
		return b
	}
	b := trust(target)
	if _, e := s.registration("a", true); e != nil {
		t.Fatal(e)
	}
	join(t, s, "a")
	if _, e := s.pluginOperationRead(b); e == nil {
		t.Fatal("trusted replacement host")
	}
	b = trust(target)
	p.Manifest = strings.Replace(strings.Replace(raw, "1.0.0", "1.1.0", 1), `}]}`, `},{"action":"node.info","access":"execute"}]}`, 1)
	p.SHA256 = identity.Hash(p.Manifest)
	next := install("upgrade")
	v, e := s.pluginPermissions(next)
	if e != nil || len(v.Granted) != 0 || !slices.ContainsFunc(v.Declarations, func(p plugins.Operation) bool { return p.Action == plugins.NodeInformation }) {
		t.Fatal("upgrade controls", e)
	}
	if _, e = s.pluginOperationRead(b); e == nil {
		t.Fatal("stale package replay")
	}
}

func TestControlledPluginReservedSource(t *testing.T) {
	s, _ := fixture(t)
	var pkg plugins.Package
	for _, p := range plugins.Market() {
		if x, e := p.Verify(); e == nil && x.ID == "service-operations" {
			pkg = p
		}
	}
	if pkg.Source == "" {
		t.Fatal("missing included declaration")
	}
	modified := pkg
	modified.Manifest = strings.Replace(modified.Manifest, "1.0.0", "1.0.1", 1)
	modified.SHA256 = identity.Hash(modified.Manifest)
	if e := s.importPlugin(modified); e == nil {
		t.Fatal("accepted unrecognized bytes under reserved source")
	}
	if e := s.importPlugin(pkg); e != nil {
		t.Fatal(e)
	}
	if e := s.importPlugin(modified); e == nil {
		t.Fatal("replaced included package with unrecognized bytes")
	}
}
