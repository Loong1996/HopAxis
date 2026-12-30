package control

import (
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginAdvancedBBRConfirmation(t *testing.T) {
	f := newBBRTestPeer(t)
	digest := plugins.Builtin().SHA256
	f.post(t, "manage", pluginChange{ID: "bbr", SHA256: digest, Operation: "install"}, 200, nil)
	req := pluginAction{ID: "bbr", Node: "a", Action: spec.PluginPlan, SHA256: digest, Target: &spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq", Persist: true}, TuningText: "net.ipv4.tcp_keepalive_time=600"}
	f.post(t, "actions", req, 409, nil)
	f.current.TCPKeepaliveTime = "7200"
	f.report.Status.Drivers = append(f.report.Status.Drivers, spec.PluginBBRAdvanced)
	f.exchange(t, nil)
	f.post(t, "actions", req, 200, nil)
	f.ack(t)
	for _, action := range []string{spec.PluginApply, spec.PluginRestore} {
		var p bbrPreview
		f.post(t, "prepare", bbrRequest{ID: "bbr", Node: "a", SHA256: digest, Action: action}, 200, &p)
		req.Action = action
		req.Target = &p.Target
		req.Confirmation = p.Confirmation
		req.ConfirmNode = "a"
		req.ConfirmPersist = true
		f.post(t, "actions", req, 422, nil)
		req.TuningText = ""
		actual := p.Target.TCPKeepaliveTime
		req.Target.TCPKeepaliveTime = "601"
		f.post(t, "actions", req, 409, nil)
		req.Target.TCPKeepaliveTime = actual
		f.post(t, "actions", req, 200, nil)
		f.ack(t)
		if f.current.TCPKeepaliveTime != actual {
			t.Fatal(f.current)
		}
		req.TuningText = "net.ipv4.tcp_keepalive_time=600"
	}
	if f.current.TCPKeepaliveTime != "7200" || f.original != nil {
		t.Fatal("restore failed")
	}
}
