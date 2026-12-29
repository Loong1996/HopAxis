package node

import (
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginBBRReadOnly(t *testing.T) {
	root := fakeBBRRoot(t)
	sys := root.FS()
	c := spec.PluginCommand{ID: "job", Action: spec.PluginPlan, Target: &spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq"}}
	r := inspectPlugin(sys, c)
	if r.Error != "" || r.Current.Algorithm != "cubic" || r.Current.Qdisc != "fq_codel" || !slices.Contains(r.Available, "bbr") {
		t.Fatal(r)
	}
	current, e1 := root.ReadFile(bbrAlgorithm)
	queue, e2 := root.ReadFile(bbrQdisc)
	if e1 != nil || e2 != nil || string(current) != "cubic\n" || string(queue) != "fq_codel\n" {
		t.Fatal("fixture changed")
	}
	if err := root.WriteFile(bbrAvailable, []byte("cubic bbr2"), 0600); err != nil {
		t.Fatal(err)
	}
	if inspectPlugin(sys, c).Error == "" {
		t.Fatal("accepted bbr2 for bbr")
	}
	c.Target.Qdisc = "not-allowed"
	if inspectPlugin(sys, c).Error == "" {
		t.Fatal("accepted unlisted queue")
	}
	c.Target = nil
	c.Action = "shell"
	if inspectPlugin(sys, c).Error == "" {
		t.Fatal("accepted unknown action")
	}
	c.Action = spec.PluginInspect
	if err := root.Remove(bbrQdisc); err != nil {
		t.Fatal(err)
	}
	if inspectPlugin(sys, c).Error == "" {
		t.Fatal("missing files")
	}
}

func TestPluginDurableReceipt(t *testing.T) {
	t.Setenv("HOPAXIS_ALLOW_BBR", "")
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	n := Node{db: db, o: Options{ID: "a"}, features: []string{spec.PluginFeature}}
	c := spec.PluginCommand{ID: "job", Node: "other", Action: spec.PluginInfo, Expires: time.Now().Add(time.Minute)}
	run := func(reply spec.PluginReply) *spec.PluginReceipt {
		t.Helper()
		if e := n.pluginReply(&reply); e != nil {
			t.Fatal(e)
		}
		return n.pluginReport(&spec.NodeStatus{})
	}
	if run(spec.PluginReply{Command: &c}) != nil {
		t.Fatal("wrong node")
	}
	c.Node = "a"
	c.Expires = time.Now().Add(-time.Minute)
	if run(spec.PluginReply{Command: &c}) != nil {
		t.Fatal("expired")
	}
	c.Expires = time.Now().Add(time.Minute)
	if r := run(spec.PluginReply{Command: &c}); r == nil || r.OS == "" {
		t.Fatal(r)
	}
	n.features = nil
	if n.pluginReport(&spec.NodeStatus{}) != nil {
		t.Fatal("no negotiation")
	}
	n.features = []string{spec.PluginFeature}
	c.ID = "next"
	if r := run(spec.PluginReply{Command: &c, Ack: "wrong"}); r == nil || r.ID != "job" {
		t.Fatal("lost receipt")
	}
	if r := run(spec.PluginReply{Command: &c, Ack: "job"}); r == nil || r.ID != "next" {
		t.Fatal(r)
	}
	if run(spec.PluginReply{Ack: "next"}) != nil {
		t.Fatal("not cleared")
	}
}
