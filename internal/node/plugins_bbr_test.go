package node

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func fakeBBRRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	for _, name := range []string{"net/ipv4", "net/core"} {
		if err = root.MkdirAll(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{bbrAlgorithm: "cubic", bbrQdisc: "fq_codel", bbrAvailable: "reno cubic bbr"} {
		if err = root.WriteFile(k, []byte(v+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

var (
	bbrStart  = spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq_codel"}
	bbrTarget = spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq"}
)

func bbrCmd(id, action string, before, target spec.BBRParameters) spec.PluginCommand {
	return spec.PluginCommand{Node: "a", ID: id, Action: action, Expires: time.Now().Add(time.Minute),
		Target: &target, Approval: &spec.BBRApproval{Confirmed: true, Digest: plugins.Builtin().SHA256, Expected: before}}
}

func bbrNode(t *testing.T, dir string) *Node {
	t.Helper()
	db, e := persist.Open(dir, "node", "")
	if e != nil {
		t.Fatal(e)
	}
	return &Node{db: db, o: Options{ID: "a"}}
}

func doBBR(t *testing.T, n *Node, p bbrProc, c spec.PluginCommand) spec.PluginReceipt {
	t.Helper()
	if e := n.executeBBR(c, p); e != nil {
		t.Fatal(e)
	}
	var r spec.PluginReceipt
	if e := persist.Load(n.db, pluginReceiptKey, &r); e != nil || r.ID != c.ID {
		t.Fatal(e, r)
	}
	return r
}

func TestPluginBBRGuards(t *testing.T) {
	root := fakeBBRRoot(t)
	p := newBBRProc(root)
	n := bbrNode(t, t.TempDir())
	defer n.db.Close()
	p.set = func(k, v string) error { t.Fatalf("unexpected write %s=%s", k, v); return nil }
	deny := func(c spec.PluginCommand) {
		t.Helper()
		if r := doBBR(t, n, p, c); r.Error == "" {
			t.Fatal("write should be denied", c)
		}
	}
	c := bbrCmd("test", spec.PluginApply, bbrStart, bbrTarget)
	for _, v := range []string{"", "true", "yes", " 1"} {
		t.Setenv("HOPAXIS_ALLOW_BBR", v)
		deny(c)
	}
	t.Setenv("HOPAXIS_ALLOW_BBR", "1")
	allowed := p.writable
	p.writable = func() bool { return false }
	deny(c)
	p.writable = allowed
	for _, edit := range []func(*spec.PluginCommand){
		func(c *spec.PluginCommand) { c.Approval = nil },
		func(c *spec.PluginCommand) { c.Approval.Confirmed = false },
		func(c *spec.PluginCommand) { c.Approval.Digest = "wrong" },
		func(c *spec.PluginCommand) { c.Approval.Expected.Algorithm = "reno" },
		func(c *spec.PluginCommand) { c.Target.Algorithm = "bbr2" },
		func(c *spec.PluginCommand) { c.Target.Qdisc = "fq\n" },
		func(c *spec.PluginCommand) { c.Node = "other" },
		func(c *spec.PluginCommand) { c.Expires = time.Now().Add(-time.Second) },
		func(c *spec.PluginCommand) { c.Action = spec.PluginRestore },
		func(c *spec.PluginCommand) { c.Action = "write" },
	} {
		cmd := bbrCmd("case", spec.PluginApply, bbrStart, bbrTarget)
		edit(&cmd)
		deny(cmd)
	}
	if err := root.WriteFile(bbrAvailable, []byte("cubic bbr2"), 0600); err != nil {
		t.Fatal(err)
	}
	deny(c)
	if j, e := n.loadBBR(); e != nil || j.Original != nil {
		t.Fatal(j, e)
	}
}

func TestPluginBBRRestoreAfterRestart(t *testing.T) {
	t.Setenv("HOPAXIS_ALLOW_BBR", "1")
	p := newBBRProc(fakeBBRRoot(t))
	dir := t.TempDir()
	n := bbrNode(t, dir)
	first := bbrCmd("first", spec.PluginApply, bbrStart, bbrTarget)
	set := p.set
	p.set = func(k, v string) error {
		j, e := n.loadBBR()
		if e != nil || j.Pending == "" || j.Original == nil || *j.Original != bbrStart {
			t.Fatal("missing pre-write baseline", j, e)
		}
		return set(k, v)
	}
	r := doBBR(t, n, p, first)
	if r.Error != "" || *r.Original != bbrStart || *r.Current != bbrTarget {
		t.Fatal(r)
	}
	later := spec.BBRParameters{Algorithm: "reno", Qdisc: "fq"}
	r = doBBR(t, n, p, bbrCmd("later", spec.PluginApply, bbrTarget, later))
	if r.Error != "" || *r.Original != bbrStart {
		t.Fatal(r)
	}
	if e := n.db.Close(); e != nil {
		t.Fatal(e)
	}
	n = bbrNode(t, dir)
	defer n.db.Close()
	r = doBBR(t, n, p, bbrCmd("wrong", spec.PluginRestore, later, bbrTarget))
	if r.Error == "" || *p.inspect("read").Current != later {
		t.Fatal("forged restore")
	}
	r = doBBR(t, n, p, bbrCmd("restore", spec.PluginRestore, later, bbrStart))
	if r.Error != "" || r.Original != nil || *r.Current != bbrStart {
		t.Fatal(r)
	}
	doBBR(t, n, p, first)
	if *p.inspect("read").Current != bbrStart {
		t.Fatal("replayed completed command")
	}
}

func TestPluginBBRCompensation(t *testing.T) {
	t.Setenv("HOPAXIS_ALLOW_BBR", "1")
	for _, broken := range []bool{false, true} {
		p := newBBRProc(fakeBBRRoot(t))
		n := bbrNode(t, t.TempDir())
		defer n.db.Close()
		set := p.set
		p.set = func(k, v string) error {
			if k == bbrAlgorithm || broken && v == bbrStart.Qdisc {
				return errors.New("simulated failure")
			}
			return set(k, v)
		}
		cmd := bbrCmd("first", spec.PluginApply, bbrStart, bbrTarget)
		r := doBBR(t, n, p, cmd)
		if r.Error == "" {
			t.Fatal("unnoticed partial write")
		}
		j, e := n.loadBBR()
		if e != nil {
			t.Fatal(e)
		}
		current := *p.inspect("read").Current
		if !broken {
			if current != bbrStart || j.Pending != "" || j.Original != nil || !strings.Contains(r.Error, "已回退") {
				t.Fatal(r, j, current)
			}
			continue
		}
		if current == bbrStart || j.Pending == "" || j.Original == nil || *j.Original != bbrStart {
			t.Fatal(j, current)
		}
		p.set = set
		if r := doBBR(t, n, p, bbrCmd("next", spec.PluginApply, current, bbrTarget)); r.Error == "" {
			t.Fatal("unresolved partial change")
		}
		if r := doBBR(t, n, p, bbrCmd("restore", spec.PluginRestore, current, bbrStart)); r.Error != "" || *r.Current != bbrStart {
			t.Fatal(r)
		}
	}
}

func TestPluginBBRInterrupted(t *testing.T) {
	t.Setenv("HOPAXIS_ALLOW_BBR", "1")
	p := newBBRProc(fakeBBRRoot(t))
	dir := t.TempDir()
	n := bbrNode(t, dir)
	if e := persist.Save(n.db, bbrJournalKey, bbrJournal{Original: &bbrStart, Pending: "interrupted"}); e != nil {
		t.Fatal(e)
	}
	if e := p.set(bbrQdisc, bbrTarget.Qdisc); e != nil {
		t.Fatal(e)
	}
	if e := n.db.Close(); e != nil {
		t.Fatal(e)
	}
	n = bbrNode(t, dir)
	defer n.db.Close()
	partial := spec.BBRParameters{Algorithm: bbrStart.Algorithm, Qdisc: bbrTarget.Qdisc}
	r := doBBR(t, n, p, bbrCmd("interrupted", spec.PluginApply, bbrStart, bbrTarget))
	if r.Error == "" || *p.inspect("read").Current != partial {
		t.Fatal("replayed interrupted task")
	}
	r = doBBR(t, n, p, bbrCmd("manual-restore", spec.PluginRestore, partial, bbrStart))
	if r.Error != "" || *p.inspect("read").Current != bbrStart {
		t.Fatal(r)
	}
}
