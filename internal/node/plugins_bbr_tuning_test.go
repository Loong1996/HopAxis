package node

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const bbrFilename = bbrConfigDir + "/" + bbrConfigName

var tuningStart = spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq_codel",
	TCPRmem: "4096 131072 6291456", TCPWmem: "4096 16384 4194304", TCPMTUProbing: "0", TCPFastOpen: "1"}
var tuningPlan = spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq",
	TCPRmem: "4096 131072 16777216", TCPWmem: "4096 32768 8388608", TCPMTUProbing: "1", TCPFastOpen: "3", Persist: true}

func tuningFixture(t *testing.T) (bbrProc, *os.Root, *os.Root) {
	t.Helper()
	t.Setenv("HOPAXIS_ALLOW_BBR", "1")
	t.Setenv("HOPAXIS_ALLOW_BBR_PERSIST", "1")
	proc := fakeBBRRoot(t)
	for _, f := range plugins.BBRFields(&tuningStart) {
		if err := proc.WriteFile(bbrPath(f.Key), []byte(strings.ReplaceAll(*f.Value, " ", "\t")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cfg.Close() })
	if err = cfg.MkdirAll(bbrConfigDir, 0700); err != nil {
		t.Fatal(err)
	}
	p := newBBRProc(proc)
	p.config.root = cfg
	return p, proc, cfg
}

func tuningRead(id string, target *spec.BBRParameters) spec.PluginCommand {
	c := spec.PluginCommand{ID: id, Action: spec.PluginInspect, IncludeBackup: true, BBRProbe: true, Target: target}
	if target != nil {
		c.Action = spec.PluginPlan
	}
	return c
}

func tuningWrite(id, action string, r spec.PluginReceipt, target spec.BBRParameters) spec.PluginCommand {
	c := bbrCmd(id, action, *r.Current, target)
	c.IncludeBackup, c.BBRProbe = true, true
	if target.Persist {
		c.Approval.ConfigHash = r.BBR.ConfigHash
	}
	return c
}

func TestPluginBBRTuningLifecycle(t *testing.T) {
	p, proc, cfg := tuningFixture(t)
	dir := t.TempDir()
	n := bbrNode(t, dir)
	defer func() { n.db.Close() }()
	readOnly := p
	readOnly.set = func(_, _ string) error { t.Fatal("write while planning"); return nil }
	readOnly.canSet = func(string) bool { t.Fatal("opened writable parameter while planning"); return true }
	c := tuningRead("plan", &tuningPlan)
	r := n.inspectBBR(c, readOnly)
	if r.Error != "" || *r.Current != tuningStart || r.BBR.State != "ready" || plugins.CheckReceipt(c, r) != nil {
		t.Fatal(r)
	}
	if _, err := cfg.Lstat(bbrFilename); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("plan modified startup")
	}
	set := p.set
	p.set = func(path, v string) error {
		j, e := n.loadBBR()
		if e != nil || j.Pending == "" || j.NextConfig == nil || *j.NextConfig != tuningPlan || j.Original == nil || !j.Original.Persist {
			t.Fatal("missing durable baseline", j, e)
		}
		return set(path, v)
	}
	first := tuningWrite("first", spec.PluginApply, r, tuningPlan)
	r = doBBR(t, n, p, first)
	p.set = set
	baseline := tuningStart
	baseline.Persist = true
	if r.Error != "" || *r.Original != baseline || r.BBR.State != "managed" || *r.BBR.Stored != tuningPlan || plugins.CheckReceipt(first, r) != nil {
		t.Fatal(r)
	}
	content, err := cfg.ReadFile(bbrFilename)
	info, e := cfg.Stat(bbrFilename)
	if err != nil || string(content) != plugins.BBRFile(&tuningPlan) || e != nil || info.Mode() != 0600 || !strings.Contains(string(content), "net.ipv4.tcp_fastopen = 3\n") {
		t.Fatal(string(content), info, err, e)
	}
	if err = n.db.Close(); err != nil {
		t.Fatal(err)
	}
	n = bbrNode(t, dir)
	r = n.inspectBBR(tuningRead("again", nil), p)
	if r.Error != "" || *r.Original != baseline || *r.BBR.Stored != tuningPlan {
		t.Fatal(r)
	}
	if e := n.inspectBBR(spec.PluginCommand{ID: "legacy", IncludeBackup: true, Action: spec.PluginInspect}, p); e.Error == "" {
		t.Fatal("old controller saw extended backup")
	}
	next := bbrTarget
	next.TCPMTUProbing = "2"
	r = doBBR(t, n, p, tuningWrite("runtime", spec.PluginApply, r, next))
	if r.Error != "" || *r.Original != baseline || r.Current.TCPMTUProbing != "2" || *r.BBR.Stored != tuningPlan {
		t.Fatal(r)
	}
	next.Persist = true
	r = doBBR(t, n, p, tuningWrite("replace", spec.PluginApply, r, next))
	if r.Error != "" || *r.Original != baseline || *r.BBR.Stored != next || r.Current.TCPFastOpen != "3" {
		t.Fatal(r)
	}
	// A new external definition must not prevent removal of the owned file.
	if err = cfg.WriteFile("etc/sysctl.conf", []byte("net.ipv4.tcp_mtu_probing = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := tuningWrite("undo", spec.PluginRestore, r, baseline)
	r = doBBR(t, n, p, cmd)
	if r.Error != "" || r.Original != nil || r.BBR.Stored != nil || r.BBR.State != "ready" || *r.Current != tuningStart || plugins.CheckReceipt(cmd, r) != nil {
		t.Fatal(r)
	}
	if _, err := cfg.Lstat(bbrFilename); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("owned file remains")
	}
	if data, e := proc.ReadFile("net/ipv4/tcp_fastopen"); e != nil || string(data) != "1\n" {
		t.Fatal(e, string(data))
	}
	_ = doBBR(t, n, p, first)
	if _, err := cfg.Lstat(bbrFilename); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("replayed completed job")
	}
}

func TestPluginBBRTuningOptIn(t *testing.T) {
	p, proc, cfg := tuningFixture(t)
	n := bbrNode(t, t.TempDir())
	defer n.db.Close()
	r := n.inspectBBR(tuningRead("read", nil), p)
	if r.Error != "" {
		t.Fatal(r)
	}
	cmd := tuningWrite("write", spec.PluginApply, r, tuningPlan)
	p.set = func(k, v string) error { t.Fatalf("unexpected write %s=%s", k, v); return nil }
	for _, v := range []string{"", "0", "true", " 1"} {
		t.Setenv("HOPAXIS_ALLOW_BBR_PERSIST", v)
		if r := n.inspectBBR(tuningRead("check", nil), p); r.BBR.State != "locked" {
			t.Fatal(r)
		}
		if r := n.inspectBBR(tuningRead("plan", &tuningPlan), p); r.Error == "" {
			t.Fatal("planned while locked")
		}
		if r := doBBR(t, n, p, cmd); r.Error == "" {
			t.Fatal("wrote while locked")
		}
	}
	t.Setenv("HOPAXIS_ALLOW_BBR_PERSIST", "1")
	cmd.Approval.ConfigHash = strings.Repeat("a", 64)
	if r := doBBR(t, n, p, cmd); r.Error == "" {
		t.Fatal("stale config hash")
	}
	cmd.Approval.ConfigHash = plugins.BBRConfigHash(nil)
	if err := proc.WriteFile("net/ipv4/tcp_mtu_probing", []byte("2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := doBBR(t, n, p, cmd); r.Error == "" {
		t.Fatal("stale runtime snapshot")
	}
	if err := proc.WriteFile("net/ipv4/tcp_fastopen", []byte("1027\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := n.inspectBBR(tuningRead("bad", &tuningPlan), p); r.Error == "" {
		t.Fatal("non-restorable original")
	}
	if r := n.inspectBBR(tuningRead("basic", &bbrTarget), p); r.Error != "" || r.Current.TCPFastOpen != "" {
		t.Fatal(r)
	}
	if _, err := cfg.Lstat(bbrFilename); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("created config")
	}
}

func TestPluginBBRConflictingFiles(t *testing.T) {
	p, _, cfg := tuningFixture(t)
	n := bbrNode(t, t.TempDir())
	defer n.db.Close()
	for _, dir := range []string{"usr/lib/sysctl.d", "run/sysctl.d", "usr/local/lib/sysctl.d", "lib/sysctl.d"} {
		if err := cfg.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range map[string]string{
		"etc/sysctl.conf":                      "  -net/ipv4/tcp_fastopen=2",
		"run/sysctl.d/10-vendor.conf":          "net.ipv4.tcp_[rw]mem = 4096 4096 4096",
		"usr/lib/sysctl.d/50-sample.conf":      "net.core.default_qdisc = fq_codel",
		"usr/local/lib/sysctl.d/30-other.conf": "-net.ipv4.tcp_mtu_probing = 0",
		"lib/sysctl.d/50-other.conf":           "net.ipv4.tcp_congestion_control = bbr",
		"etc/sysctl.d/98-sample.conf":          "  # ignored\n; comment\n-net.ipv4.tcp_mtu_probing",
	} {
		if err := cfg.WriteFile(name, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := n.inspectBBR(tuningRead("read", nil), p)
	if r.Error != "" || len(r.BBR.Conflicts) != 6 || !slices.Contains(r.BBR.Conflicts, "net.ipv4.tcp_fastopen") {
		t.Fatal(r, r.BBR)
	}
	if r := n.inspectBBR(tuningRead("plan", &tuningPlan), p); r.Error == "" {
		t.Fatal("saved conflicting plan")
	}
	p.set = func(string, string) error { t.Fatal("wrote despite conflict"); return nil }
	if got := doBBR(t, n, p, tuningWrite("bad", spec.PluginApply, r, tuningPlan)); got.Error == "" {
		t.Fatal("ignored conflict")
	}
}

func TestPluginBBRInterruptedStartupChange(t *testing.T) {
	for _, created := range []bool{false, true} {
		p, _, cfg := tuningFixture(t)
		n := bbrNode(t, t.TempDir())
		defer n.db.Close()
		before := tuningStart
		before.Persist = true
		j := bbrJournal{Original: &before, Pending: "interrupted", NextConfig: &tuningPlan}
		if err := persist.Save(n.db, bbrJournalKey, j); err != nil {
			t.Fatal(err)
		}
		if created {
			if _, err := p.config.replace(nil, &tuningPlan); err != nil {
				t.Fatal(err)
			}
		}
		r := n.inspectBBR(tuningRead("inspect", nil), p)
		if r.Error != "" || !r.Recovery || (r.BBR.Stored != nil) != created {
			t.Fatal(r)
		}
		if e := doBBR(t, n, p, tuningWrite("retry", spec.PluginApply, r, tuningPlan)); e.Error == "" {
			t.Fatal("replayed interrupted write")
		}
		r = doBBR(t, n, p, tuningWrite("undo", spec.PluginRestore, r, before))
		if r.Error != "" || r.Original != nil || r.Recovery {
			t.Fatal(r)
		}
		if _, e := cfg.Lstat(bbrFilename); !errors.Is(e, fs.ErrNotExist) {
			t.Fatal("file left behind")
		}
	}
}

func TestPluginBBRCommitCompensation(t *testing.T) {
	p, _, cfg := tuningFixture(t)
	n := bbrNode(t, t.TempDir())
	defer n.db.Close()
	r := n.inspectBBR(tuningRead("first", nil), p)
	r = doBBR(t, n, p, tuningWrite("create", spec.PluginApply, r, tuningPlan))
	if r.Error != "" {
		t.Fatal(r)
	}
	// Fail only the successful receipt, after both startup and procfs writes.
	if _, err := n.db.Exec(`CREATE TRIGGER fail_bbr_receipt BEFORE INSERT ON kv
WHEN NEW.k='plugin.receipt' AND instr(CAST(NEW.v AS TEXT),'"current"')>0
BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	next := tuningPlan
	next.Algorithm = "reno"
	next.TCPRmem = "4096 65536 4194304"
	next.TCPFastOpen = "0"
	for _, a := range []string{spec.PluginApply, spec.PluginRestore} {
		target := next
		if a == spec.PluginRestore {
			target = *r.Original
		}
		out := doBBR(t, n, p, tuningWrite(a, a, r, target))
		if !strings.Contains(out.Error, "已回退") {
			t.Fatal(out)
		}
		now := n.inspectBBR(tuningRead("check", nil), p)
		if now.Error != "" || now.Recovery || *now.Original != *r.Original || *now.Current != *r.Current || *now.BBR.Stored != tuningPlan {
			t.Fatal(now)
		}
		if data, e := cfg.ReadFile(bbrFilename); e != nil || string(data) != plugins.BBRFile(&tuningPlan) {
			t.Fatal(e, string(data))
		}
	}
}

func TestPluginBBROwnershipAndDrift(t *testing.T) {
	p, _, cfg := tuningFixture(t)
	n := bbrNode(t, t.TempDir())
	defer n.db.Close()
	write := func(name, body string) {
		t.Helper()
		if err := cfg.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	remove := func() {
		t.Helper()
		if e := cfg.Remove(bbrFilename); e != nil {
			t.Fatal(e)
		}
	}
	check := func(state string) {
		t.Helper()
		r := n.inspectBBR(tuningRead("read", nil), p)
		if r.Error != "" || r.BBR.State != state {
			t.Fatal(r, r.BBR)
		}
	}
	// Even a byte-for-byte match has no authority without a local journal.
	write(bbrFilename, plugins.BBRFile(&tuningPlan))
	check("changed")
	remove()
	write("etc/elsewhere", "not owned")
	if e := cfg.Symlink("../elsewhere", bbrFilename); e != nil {
		t.Fatal(e)
	}
	check("changed")
	remove()
	r := n.inspectBBR(tuningRead("plan", &tuningPlan), p)
	c := tuningWrite("raced", spec.PluginApply, r, tuningPlan)
	set := p.set
	p.set = func(path, value string) error {
		if path == bbrAlgorithm && value == tuningPlan.Algorithm {
			write(bbrFilename, "manual\n")
		}
		return set(path, value)
	}
	if out := doBBR(t, n, p, c); !strings.Contains(out.Error, "已回退") {
		t.Fatal(out)
	}
	if data, e := cfg.ReadFile(bbrFilename); e != nil || string(data) != "manual\n" {
		t.Fatal(e, string(data))
	}
	if current := n.inspectBBR(tuningRead("verify", nil), p); *current.Current != tuningStart || current.Original != nil {
		t.Fatal(current)
	}
	remove()
	p.set = set
	r = doBBR(t, n, p, tuningWrite("ok", spec.PluginApply, r, tuningPlan))
	if r.Error != "" {
		t.Fatal(r)
	}
	write(bbrFilename, "# manual\n")
	check("changed")
	undo := tuningWrite("undo", spec.PluginRestore, r, *r.Original)
	if out := doBBR(t, n, p, undo); out.Error == "" {
		t.Fatal("overwrote unowned configuration")
	}
	if data, e := cfg.ReadFile(bbrFilename); e != nil || string(data) != "# manual\n" {
		t.Fatal(e, string(data))
	}
	if j, e := n.loadBBR(); e != nil || j.Original == nil || j.Config == nil {
		t.Fatal("lost original", j, e)
	}
}

func TestPluginBBRPartialPlanBaseline(t *testing.T) {
	p, proc, _ := tuningFixture(t)
	n := bbrNode(t, t.TempDir())
	defer n.db.Close()
	r := n.inspectBBR(tuningRead("first", nil), p)
	first := bbrTarget
	first.TCPMTUProbing = "2"
	r = doBBR(t, n, p, tuningWrite("mtu", spec.PluginApply, r, first))
	if r.Error != "" || r.Original.TCPMTUProbing != "0" || r.Original.TCPRmem != "" || r.Original.TCPFastOpen != "" {
		t.Fatal(r)
	}
	if err := proc.WriteFile("net/ipv4/tcp_fastopen", []byte("3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := proc.WriteFile("net/ipv4/tcp_wmem", []byte("4096 16384 8388608\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r = n.inspectBBR(tuningRead("again", nil), p)
	next := bbrTarget
	next.TCPFastOpen = "0"
	r = doBBR(t, n, p, tuningWrite("fastopen", spec.PluginApply, r, next))
	if r.Error != "" || r.Original.TCPFastOpen != "3" || r.Original.TCPWmem != "" || r.Current.TCPMTUProbing != "2" {
		t.Fatal(r)
	}
	r = doBBR(t, n, p, tuningWrite("restore", spec.PluginRestore, r, *r.Original))
	if r.Error != "" || r.Current.TCPFastOpen != "3" || r.Current.TCPWmem != "4096 16384 8388608" || r.Current.TCPMTUProbing != "0" {
		t.Fatal(r)
	}
}

func TestPluginBBRPreflightAndFailure(t *testing.T) {
	p, _, _ := tuningFixture(t)
	n := bbrNode(t, t.TempDir())
	defer n.db.Close()
	r := n.inspectBBR(tuningRead("inspect", nil), p)
	bad := p
	bad.canSet = func(path string) bool { return !strings.HasSuffix(path, "tcp_fastopen") }
	bad.set = func(string, string) error { t.Fatal("wrote before preflight"); return nil }
	if e := doBBR(t, n, bad, tuningWrite("deny", spec.PluginApply, r, tuningPlan)); e.Error == "" {
		t.Fatal(e)
	}
	set := p.set
	p.set = func(path, v string) error {
		if strings.HasSuffix(path, "tcp_fastopen") {
			return errors.New("fault")
		}
		return set(path, v)
	}
	if e := doBBR(t, n, p, tuningWrite("fail", spec.PluginApply, r, tuningPlan)); !strings.Contains(e.Error, "已回退") {
		t.Fatal(e)
	}
	if got := n.inspectBBR(tuningRead("verify", nil), p); got.Error != "" || *got.Current != tuningStart || got.Original != nil || got.BBR.Stored != nil {
		t.Fatal(got)
	}
	for path, value := range map[string]string{"net/ipv4/tcp_rmem": "1 2 3", "net.ipv4.tcp_fastopen": "2", "../net/ipv4/tcp_fastopen": "3", "net/ipv4/tcp_fastopen": "1027", "net/core/rmem_max": "8388608"} {
		if set(path, value) == nil {
			t.Fatal("unlisted procfs write", path, value)
		}
	}
}

func TestPluginBBRFileSafety(t *testing.T) {
	p, _, cfg := tuningFixture(t)
	check := func(want string) {
		t.Helper()
		if got := p.config.inspect(bbrJournal{}); got.State != want {
			t.Fatalf("state %q, want %q", got.State, want)
		}
	}
	check("ready")
	for _, name := range []string{"etc", bbrConfigDir} {
		if err := cfg.Chmod(name, 0777); err != nil {
			t.Fatal(err)
		}
		check("unavailable")
		if _, err := p.config.replace(nil, &tuningPlan); err == nil {
			t.Fatal("unsafe parent allowed")
		}
		if err := cfg.Chmod(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.Symlink("../sysctl.conf", bbrConfigDir+"/99-sysctl.conf"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.WriteFile("etc/sysctl.conf", []byte("#net.ipv4.tcp_fastopen = 3\n;skip\nnet.ipv4.ip_forward = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check("ready")
	if got := p.config.inspect(bbrJournal{}); len(got.Conflicts) != 0 {
		t.Fatal("comment or unrelated setting flagged", got)
	}
	if err := cfg.WriteFile("etc/sysctl.conf", []byte(strings.Repeat(" ", 256<<10+1)), 0600); err != nil {
		t.Fatal(err)
	}
	check("unavailable")
	if err := cfg.Remove("etc/sysctl.conf"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.MkdirAll("run/sysctl.d", 0700); err != nil {
		t.Fatal(err)
	}
	if err := cfg.WriteFile("run/sysctl.d/"+bbrConfigName, []byte("# lower priority"), 0600); err != nil {
		t.Fatal(err)
	}
	check("unavailable")
	if err := cfg.Remove("run/sysctl.d/" + bbrConfigName); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Symlink("../../etc/another", bbrConfigDir+"/10-other.conf"); err != nil {
		t.Fatal(err)
	}
	check("unavailable")
}
