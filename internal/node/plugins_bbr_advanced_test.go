package node

import (
	"errors"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginBBRAdvancedCompensateAndRestore(t *testing.T) {
	proc, root, cfg := tuningFixture(t)
	n := bbrNode(t, t.TempDir())
	defer n.db.Close()
	original := tuningStart
	original.TCPKeepaliveTime = "7200"
	original.TCPKeepaliveIntvl = "75"
	original.TCPKeepaliveProbes = "9"
	original.TCPSlowStart = "1"
	for _, f := range plugins.BBRFields(&original) {
		if err := root.WriteFile(bbrPath(f.Key), []byte(*f.Value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	plan, e := plugins.ParseBBRText(tuningPlan, "net.ipv4.tcp_keepalive_time=600\nnet.ipv4.tcp_keepalive_intvl = 30\nnet.ipv4.tcp_keepalive_probes=6\nnet.ipv4.tcp_slow_start_after_idle=0")
	if e != nil {
		t.Fatal(e)
	}
	check := tuningRead("check", &plan)
	if r := n.inspectBBR(check, proc); r.Error == "" {
		t.Fatal("accepted without negotiation")
	}
	check.BBRAdvanced = true
	before := n.inspectBBR(check, proc)
	if before.Error != "" || *before.Current != original {
		t.Fatal(before)
	}
	cmd := tuningWrite("first", spec.PluginApply, before, plan)
	if plugins.ValidApproval(cmd) {
		t.Fatal("missing extension negotiation")
	}
	cmd.BBRAdvanced = true
	fault := proc
	fault.set = func(path, v string) error {
		if path == "net/ipv4/tcp_keepalive_probes" {
			return errors.New("test failure")
		}
		return proc.set(path, v)
	}
	if r := doBBR(t, n, fault, cmd); r.Error == "" {
		t.Fatal("did not compensate")
	}
	if r := n.inspectBBR(check, proc); r.Error != "" || *r.Current != original || r.Original != nil {
		t.Fatal("compensation failed", r)
	}
	cmd.ID = "second"
	after := doBBR(t, n, proc, cmd)
	if after.Error != "" || after.Original == nil || after.Original.TCPKeepaliveIntvl != "75" || after.Current.TCPSlowStart != "0" {
		t.Fatal(after)
	}
	data, e := cfg.ReadFile(bbrFilename)
	if e != nil || !strings.Contains(string(data), "net.ipv4.tcp_keepalive_time = 600\n") {
		t.Fatal(string(data), e)
	}
	if r := n.inspectBBR(tuningRead("legacy", nil), proc); r.Error == "" {
		t.Fatal("legacy check exposed incomplete baseline")
	}
	undo := tuningWrite("undo", spec.PluginRestore, after, *after.Original)
	undo.BBRAdvanced = true
	if r := doBBR(t, n, proc, undo); r.Error != "" || r.Original != nil || *r.Current != original || r.BBR.Stored != nil {
		t.Fatal("restore failed", r)
	}
	if e = root.WriteFile("net/ipv4/tcp_keepalive_time", []byte("5\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if r := n.inspectBBR(check, proc); r.Error == "" {
		t.Fatal("accepted unrestorable original")
	}
}
func TestPluginBBRTextRejectsUnknownAndOutOfRange(t *testing.T) {
	for _, bad := range []string{"net.ipv4.ip_forward=1", "net.ipv4.tcp_keepalive_time=12", "net.ipv4.tcp_keepalive_time=32768", "net.ipv4.tcp_keepalive_time=060", "net.ipv4.tcp_keepalive_probes=128", "net.ipv4.tcp_keepalive_intvl=-1", "net.ipv4.tcp_slow_start_after_idle=2", "net.ipv4.tcp_keepalive_time=60;echo", "net.ipv4.tcp_keepalive_time=60\nnet.ipv4.tcp_keepalive_time=300", "net.ipv4.tcp_keepalive_time=60\r", "../a=1", strings.Repeat(" ", 513)} {
		if _, e := plugins.ParseBBRText(tuningStart, bad); e == nil {
			t.Error(bad)
		}
	}
}
