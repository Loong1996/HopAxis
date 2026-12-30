package control

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginBBRQuickHostBound(t *testing.T) {
	f := newBBRTestPeer(t)
	h := spec.PluginBBRHost + "docker-" + strings.Repeat("2", 32)
	base := append(f.report.Status.Drivers, spec.PluginBBRAdvanced, spec.PluginBBRAuto)
	use := func(host string) *spec.PluginCommand {
		f.report.Status.Drivers = append(base, host)
		return f.exchange(t, nil)
	}
	use(h)
	public, err := f.s.state("", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range public.Nodes {
		for _, driver := range node.Drivers {
			if strings.HasPrefix(driver, "bbr-") {
				t.Fatal("disclosed BBR host status", driver)
			}
		}
	}
	digest := plugins.Builtin().SHA256
	f.post(t, "manage", pluginChange{ID: "bbr", SHA256: digest, Operation: "install"}, 200, nil)
	req := bbrRequest{ID: "bbr", Node: "a", SHA256: digest, Action: spec.PluginApply, Quick: "persist"}
	f.post(t, "prepare", req, 422, nil)
	check := pluginAction{ID: "bbr", Node: "a", SHA256: digest, Action: spec.PluginInspect}
	use(spec.PluginBBRUnavailable)
	f.post(t, "actions", check, 409, nil)
	use(h)
	var c spec.PluginCommand
	f.post(t, "actions", check, 200, &c)
	if c.Host != nil || c.ID == "" {
		t.Fatal("signed payload exposed", c.ID)
	}
	path := "GET /plugins/bbr/" + c.ID
	unauth := f.admin
	unauth.cookie = nil
	unauth.call(t, path, "", 401)
	f.admin.call(t, "GET /plugins/bbr/unknown", "", 404)
	task, _ := f.admin.call(t, path, "", 200)
	if !bytes.Contains(task, []byte(`"pending"`)) {
		t.Fatal(string(task))
	}
	inspect := f.exchange(t, nil)
	if inspect == nil || plugins.VerifyBBRHost(*inspect, "a", f.s.Fingerprint(), h, time.Now()) != nil {
		t.Fatal("missing host signature")
	}
	f.current.Qdisc = "pfifo_fast"
	f.exchange(t, &spec.PluginReceipt{ID: c.ID, OS: "linux", Arch: "amd64", Current: &f.current, Available: []string{"cubic", "reno"},
		BBR: &spec.BBRStatus{State: "ready", ConfigHash: plugins.BBRConfigHash(nil)}})
	task, _ = f.admin.call(t, path, "", 200)
	if !bytes.Contains(task, []byte(`"succeeded"`)) || !bytes.Contains(task, []byte(`"startup":"ready"`)) {
		t.Fatal(string(task))
	}
	req.Observation = "stale"
	f.post(t, "prepare", req, 409, nil)
	req.Observation = c.ID
	restore := req
	restore.Action = spec.PluginRestore
	f.post(t, "prepare", restore, 422, nil)
	bad := req
	bad.Quick = "other"
	f.post(t, "prepare", bad, 422, nil)
	var preview bbrPreview
	f.post(t, "prepare", req, 200, &preview)
	if preview.Host != h || !preview.KernelRequest || preview.Target != (spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq", Persist: true}) {
		t.Fatal(preview)
	}
	act := pluginAction{Node: "a", ID: "bbr", Action: spec.PluginApply, SHA256: digest, ConfirmNode: "a", Target: &preview.Target, Quick: "persist", Confirmation: preview.Confirmation}
	f.post(t, "actions", act, 409, nil) // Separate persistence confirmation is mandatory.
	act.ConfirmPersist = true
	changed := act
	changed.Quick = "runtime"
	f.post(t, "actions", changed, 409, nil)
	other := spec.PluginBBRHost + "native-" + strings.Repeat("1", 32)
	use(other)
	f.post(t, "actions", act, 409, nil)
	f.post(t, "prepare", req, 409, nil)
	use(h)
	req.Quick = "runtime"
	preview = bbrPreview{}
	f.post(t, "prepare", req, 200, &preview)
	f.post(t, "actions", act, 409, nil)
	act.Quick, act.Confirmation, act.ConfirmPersist = "runtime", preview.Confirmation, false
	f.post(t, "actions", act, 200, &c)
	if c.Host != nil || c.Target.Persist {
		t.Fatal("unexpected API command")
	}
	f.post(t, "actions", act, 409, nil)
	list, _ := f.admin.call(t, "GET /plugins", "", 200)
	if bytes.Contains(list, []byte(`"signature":`)) || bytes.Contains(list, []byte(h)) {
		t.Fatal("host credentials in listing")
	}
	if cmd := use(other); cmd != nil {
		t.Fatal("misdirected request")
	}
	approved := use(h)
	if approved == nil || !approved.Approval.KernelRequest || plugins.VerifyBBRHost(*approved, "a", f.s.Fingerprint(), h, time.Now()) != nil {
		t.Fatal("missing or invalid approval")
	}
	f.exchange(t, &spec.PluginReceipt{ID: c.ID, Error: "BBR unsupported"})
	task, _ = f.admin.call(t, "GET /plugins/bbr/"+c.ID, "", 200)
	var result map[string]string
	if err = json.Unmarshal(task, &result); err != nil || result["status"] != "failed" || result["error"] != "BBR unsupported" {
		t.Fatal(string(task), err)
	}
}
