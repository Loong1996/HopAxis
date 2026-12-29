package control

import (
	"crypto/x509"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// An isolated TLS controller and an in-memory peer. Neither the browser
// nor the fake peer opens procfs or any host configuration directory.
type bbrTestPeer struct {
	s                *Server
	cert             *x509.Certificate
	admin            webClient
	report           spec.Report
	current          spec.BBRParameters
	original, stored *spec.BBRParameters
	actions          []string
}

func newBBRTestPeer(t *testing.T) *bbrTestPeer {
	t.Helper()
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	t.Setenv("HOPAXIS_PLUGIN_CATALOGS", "")
	s, _ := fixture(t)
	f := &bbrTestPeer{s: s, cert: join(t, s, "a"), admin: testConsole(t, s).login(t),
		report:  spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.PluginFeature, spec.PluginBBRWrite, spec.PluginBBRFeature}}},
		current: spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq_codel", TCPRmem: "4096 131072 6291456", TCPWmem: "4096 16384 4194304", TCPMTUProbing: "0", TCPFastOpen: "1"}}
	f.exchange(t, nil)
	legacy := join(t, s, "ix")
	if _, err := s.exchange(legacy, spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{spec.PluginFeature, spec.PluginBBRWrite}}}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *bbrTestPeer) exchange(t *testing.T, r *spec.PluginReceipt) *spec.PluginCommand {
	t.Helper()
	report := f.report
	report.Plugin = r
	reply, e := f.s.exchange(f.cert, report)
	if e != nil {
		t.Fatal(e)
	}
	if reply.Plugin == nil {
		return nil
	}
	return reply.Plugin.Command
}

func (f *bbrTestPeer) ack(t *testing.T) {
	t.Helper()
	c := f.exchange(t, nil)
	if c == nil {
		return
	}
	if !c.BBRProbe || !c.IncludeBackup {
		t.Fatal("missing negotiation", c)
	}
	f.actions = append(f.actions, c.Action)
	if plugins.IsWrite(c.Action) {
		if !plugins.ValidApproval(*c) || c.Approval.Expected != f.current || !c.Target.Persist || c.Approval.ConfigHash != plugins.BBRConfigHash(f.stored) {
			t.Fatal("invalid change approval", c)
		}
		if c.Action == spec.PluginRestore {
			if f.original == nil || *c.Target != *f.original {
				t.Fatal("invalid restore", c)
			}
			f.original, f.stored = nil, nil
		} else {
			original := f.current
			original.Persist = true
			f.original = &original
			f.stored = c.Target
		}
		f.current = plugins.BBRRuntime(f.current, *c.Target)
	}
	state := "ready"
	if f.stored != nil {
		state = "managed"
	}
	r := &spec.PluginReceipt{ID: c.ID, OS: "linux", Arch: "arm64", Current: &f.current, Original: f.original,
		Available: []string{"cubic", "bbr", "reno"}, BBR: &spec.BBRStatus{State: state, Stored: f.stored, ConfigHash: plugins.BBRConfigHash(f.stored)}}
	f.exchange(t, r)
}

func (f *bbrTestPeer) post(t *testing.T, path string, v any, want int, out any) {
	t.Helper()
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	body, _ := f.admin.call(t, "POST /plugins/"+path, string(raw), want)
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPluginBBRTuningHTTPS(t *testing.T) {
	f := newBBRTestPeer(t)
	pkg := plugins.Builtin()
	f.post(t, "manage", pluginChange{ID: "bbr", SHA256: pkg.SHA256, Operation: "install"}, 200, nil)
	target := spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq", TCPRmem: "4096 131072 16777216", TCPWmem: "4096 16384 8388608", TCPFastOpen: "0", TCPMTUProbing: "1", Persist: true}
	action := pluginAction{ID: "bbr", SHA256: pkg.SHA256, Node: "ix", Action: spec.PluginPlan, Target: &target}
	f.post(t, "actions", action, 409, nil)
	action.Node = "a"
	body, _ := json.Marshal(action)
	for _, bad := range []string{`"persist":false,"persist":true`, `"Persist":true`, `"persist":null`, `"path":"/tmp/other"`, `"tcp_fastopen":"1"`} {
		f.admin.call(t, "POST /plugins/actions", strings.Replace(string(body), `"persist":true`, bad, 1), 400)
	}
	invalid := target
	invalid.TCPMTUProbing = "3"
	action.Target = &invalid
	f.post(t, "actions", action, 422, nil)
	action.Target = &target
	f.post(t, "actions", action, 200, nil)
	f.ack(t)
	before := f.current
	for _, op := range []string{spec.PluginApply, spec.PluginRestore} {
		req := bbrRequest{ID: action.ID, Node: action.Node, Action: op, SHA256: action.SHA256}
		var preview bbrPreview
		f.post(t, "prepare", req, 200, &preview)
		if preview.Current != f.current || preview.BBR == nil || preview.BBR.ConfigHash != plugins.BBRConfigHash(f.stored) || !preview.Target.Persist {
			t.Fatal(preview)
		}
		action.Action, action.Target, action.Confirmation, action.ConfirmNode, action.ConfirmPersist = op, &preview.Target, preview.Confirmation, "a", false
		f.post(t, "actions", action, 409, nil)
		action.ConfirmPersist = true
		tamper := preview.Target
		tamper.TCPFastOpen = "3"
		action.Target = &tamper
		f.post(t, "actions", action, 409, nil)
		action.Target = &preview.Target
		f.post(t, "actions", action, 200, nil)
		f.post(t, "actions", action, 409, nil)
		f.ack(t)
		f.post(t, "prepare", req, 409, nil)
	}
	if f.current != before || f.stored != nil || f.original != nil {
		t.Fatal("restore failed")
	}
	// A stale dispatcher must not turn an old node's partial plan receipt
	// into a saved plan or a successful job.
	action = pluginAction{ID: "bbr", SHA256: pkg.SHA256, Node: "a", Action: spec.PluginPlan, Target: &target}
	target.TCPFastOpen = "2"
	var c spec.PluginCommand
	f.post(t, "actions", action, 200, &c)
	f.exchange(t, &spec.PluginReceipt{ID: c.ID, OS: "linux", Arch: "arm64", Current: &spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq_codel"}, Available: []string{"cubic", "bbr"}})
	view, e := f.s.pluginStore()
	if e != nil || view.Jobs[0].Status != "failed" || len(view.Plans) != 1 || view.Plans[0].Target.TCPFastOpen != "0" {
		t.Fatal("partial receipt replaced known plan", e)
	}
}

func TestPluginBBRUpgrade(t *testing.T) {
	f := newBBRTestPeer(t)
	legacy := plugins.Package{Source: plugins.BuiltinSource, SHA256: plugins.LegacyBBRDigest, Manifest: `{
  "id": "bbr",
  "version": "1.1.0",
  "name": "BBR 参数管理",
  "description": "检查 TCP 拥塞控制算法和默认队列，保存参数方案。仅在节点本机授权且管理员二次确认后，才可应用或恢复运行中的参数。",
  "actions": ["bbr.inspect", "bbr.plan", "bbr.apply", "bbr.restore"]
}
`}
	raw, _ := json.Marshal(legacy)
	if _, e := f.s.db.Exec("INSERT INTO plugin_installed(id,body,enabled) VALUES(?,?,?)", "bbr", raw, true); e != nil {
		t.Fatal(e)
	}
	view, e := f.s.pluginStore()
	if e != nil || view.Items[0].Installed.Version != "1.1.0" || view.Items[0].Version != "1.2.0" {
		t.Fatal(view, e)
	}
	target := spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq", TCPFastOpen: "1"}
	action := pluginAction{ID: "bbr", SHA256: legacy.SHA256, Node: "a", Action: spec.PluginPlan, Target: &target}
	f.post(t, "actions", action, 409, nil)
	target.TCPFastOpen = ""
	var c spec.PluginCommand
	f.post(t, "actions", action, 200, &c)
	if c.BBRProbe || !c.IncludeBackup {
		t.Fatal("legacy negotiation")
	}
	current := spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq"}
	f.exchange(t, &spec.PluginReceipt{ID: c.ID, OS: "linux", Arch: "arm64", Current: &current, Available: []string{"cubic", "bbr"}})
	f.post(t, "manage", pluginChange{ID: "bbr", SHA256: plugins.Builtin().SHA256, Operation: "upgrade"}, 200, nil)
	view, e = f.s.pluginStore()
	if e != nil || view.Items[0].Installed.Version != "1.2.0" || len(view.Plans) != 0 {
		t.Fatal(view, e)
	}
}

func TestPluginBBRNegotiationAndIsolation(t *testing.T) {
	f := newBBRTestPeer(t)
	state, err := f.s.state("", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range state.Nodes {
		for _, driver := range node.Drivers {
			switch driver {
			case spec.PluginFeature, spec.PluginBBRFeature, spec.PluginBBRWrite:
				t.Fatal("disclosed management capability", driver)
			}
		}
	}
	manifest := `{"id":"bbr-reader","name":"reader","description":"inspect only","version":"1.0.0","actions":["bbr.plan","bbr.inspect"]}`
	digest := identity.Hash(manifest)
	f.post(t, "sources", plugins.Package{Source: "local", SHA256: digest, Manifest: manifest}, 200, nil)
	f.post(t, "manage", pluginChange{ID: "bbr-reader", SHA256: digest, Operation: "install"}, 200, nil)
	target := spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq", TCPFastOpen: "0"}
	req := pluginAction{ID: "bbr-reader", SHA256: digest, Node: "a", Action: spec.PluginPlan, Target: &target}
	f.post(t, "actions", req, 409, nil)
	target.TCPFastOpen = ""
	var c spec.PluginCommand
	f.post(t, "actions", req, 200, &c)
	if c.BBRProbe || c.IncludeBackup || c.Approval != nil {
		t.Fatal(c)
	}
	f.exchange(t, &spec.PluginReceipt{ID: c.ID, OS: "linux", Arch: "arm64", Current: &spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq"}, Available: []string{"cubic", "bbr"}})
}
