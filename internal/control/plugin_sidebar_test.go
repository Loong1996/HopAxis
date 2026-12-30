package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginSidebarAndScopedSync(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	guest := testConsole(t, s)
	admin := guest.login(t)
	guest.call(t, "GET /plugins/sidebar", "", 401)
	path := "/plugins/sidebar"
	post := func(endpoint string, req any, want int) []byte {
		t.Helper()
		b, _ := admin.call(t, "POST /plugins/"+endpoint, pluginTestJSON(t, req), want)
		return b
	}
	var target pluginTarget
	for _, pkg := range plugins.Market() {
		if m, e := pkg.Verify(); e == nil && m.ID == "duty-console" {
			target = pluginTarget{m.ID, pkg.Source, pkg.SHA256}
			post("sources", pkg, 200)
		}
	}
	manage := func(op string) {
		post("manage", pluginChange{ID: target.ID, Source: target.Source, SHA256: target.SHA256, Operation: op}, 200)
	}
	manage("install")
	check := func(visible bool) {
		t.Helper()
		b, _ := admin.call(t, "GET "+path, "", 200)
		if strings.Contains(string(b), "值班交接") != visible || strings.Contains(string(b), "records") {
			t.Fatal(string(b))
		}
	}
	check(false)
	_, blank := admin.call(t, "GET /state", "", 200)
	if blank.Header.Get("X-HopAxis-Plugin-Pages") != "" {
		t.Fatal("unconfigured sidebar announced")
	}
	post("sidebar", sidebarSelection{target, []string{"unknown"}}, 422)
	post("sidebar", sidebarSelection{target, []string{"duty", "duty"}}, 422)
	post("sidebar", sidebarSelection{target, []string{"duty"}}, 200)
	check(true)
	_, linked := admin.call(t, "GET /state", "", 200)
	if linked.Header.Get("X-HopAxis-Plugin-Pages") != "enabled" {
		t.Fatal("no sidebar indicator")
	}
	st := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.PluginFeature}, RXRate: 777, TXRate: 999}}
	exchange := func() spec.Reply {
		reply, e := s.exchange(peer, st)
		if e != nil {
			t.Fatal(e)
		}
		return reply
	}
	exchange()
	binding := func(action string) pluginBinding {
		v, e := s.pluginPermissions(target)
		if e != nil {
			t.Fatal(e)
		}
		return pluginBinding{target, pluginScope{Action: action, Node: "a"}, v.Revision}
	}
	grant := func(action string, allow bool) {
		post("permissions/change", pluginConsent{binding(action), &allow, true}, 200)
	}
	post("operations/read", binding(plugins.HostTraffic), 403)
	grant(plugins.HostTraffic, true)
	if b := post("operations/read", binding(plugins.HostTraffic), 200); !strings.Contains(string(b), `"rx_rate":777`) {
		t.Fatal(string(b))
	}
	var runtime pluginRuntime
	if json.Unmarshal(post("runtime", target, 200), &runtime) != nil {
		t.Fatal("runtime")
	}
	q := pluginSnapshot{binding(plugins.SyncStatus), "first", runtime.Revision, true}
	post("operations/snapshot", q, 403)
	grant(plugins.SyncStatus, true)
	q.pluginBinding = binding(plugins.SyncStatus)
	q.Node = "ix"
	post("operations/snapshot", q, 403)
	q.Node = "a"
	got := post("operations/snapshot", q, 200)
	if !strings.Contains(string(got), "777") {
		t.Fatal(string(got))
	}
	post("operations/snapshot", q, 409)
	grant(plugins.NodeTCP, true)
	var review pluginOperationReview
	if json.Unmarshal(post("operations/preview", binding(plugins.NodeTCP), 200), &review) != nil {
		t.Fatal("preview")
	}
	post("operations/apply", pluginRun{review.Review, true}, 200)
	cmd := exchange().Plugin
	if cmd == nil || cmd.Command == nil || cmd.Command.Action != spec.PluginInspect || cmd.Command.BBRProbe || cmd.Command.IncludeBackup || cmd.Command.Target != nil {
		t.Fatal("unexpected node action", cmd)
	}
	grant(plugins.NodeTCP, false)
	if cmd = exchange().Plugin; cmd != nil && cmd.Command != nil {
		t.Fatal("revoked task delivered")
	}
	manage("disable")
	check(false)
	manage("enable")
	check(false)
}
