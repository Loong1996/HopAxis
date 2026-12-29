package plugins

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginBBRLegacySnapshot(t *testing.T) {
	legacy := Package{Source: BuiltinSource, SHA256: LegacyBBRDigest, Manifest: `{
  "id": "bbr",
  "version": "1.1.0",
  "name": "BBR 参数管理",
  "description": "检查 TCP 拥塞控制算法和默认队列，保存参数方案。仅在节点本机授权且管理员二次确认后，才可应用或恢复运行中的参数。",
  "actions": ["bbr.inspect", "bbr.plan", "bbr.apply", "bbr.restore"]
}
`}
	if m, e := legacy.Verify(); e != nil || m.Version != "1.1.0" {
		t.Fatal(m, e)
	}
	if m, e := Builtin().Verify(); e != nil || !Newer(m.Version, "1.1.0") {
		t.Fatal(m, e)
	}
	legacy.Manifest += " "
	legacy.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(legacy.Manifest)))
	if _, err := legacy.Verify(); err == nil {
		t.Fatal("modified write snapshot")
	}
	p := spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq"}
	c := spec.PluginCommand{Action: spec.PluginApply, Target: &p, IncludeBackup: true,
		Approval: &spec.BBRApproval{Digest: LegacyBBRDigest, Expected: p, Confirmed: true}}
	if !ValidApproval(c) {
		t.Fatal("legacy approval rejected")
	}
	p.TCPFastOpen = "0"
	if ValidApproval(c) {
		t.Fatal("old digest authorized new setting")
	}
	c.BBRProbe = true
	if ValidApproval(c) {
		t.Fatal("old digest authorized tuning")
	}
}

func TestPluginBBRBoundaries(t *testing.T) {
	for key, invalid := range map[string][]string{
		"net.ipv4.tcp_rmem":        {"1 2 3", "4096 4096", "4096 4096 134217729", "4096  4096 4096", "4096 8192 4096", "4096 4096 04096", "4096 4096 +4096", "4096 4096 4096\n", "4096 4096 4096\nnet.core.default_qdisc=fq", "4096 4096 999999999999999999999999999999"},
		"net.ipv4.tcp_wmem":        {"0 4096 4096", "4096 4096 4096 4096", "4096\t4096 4096"},
		"net.ipv4.tcp_mtu_probing": {"-1", "3", "00", " 1", "1 "},
		"net.ipv4.tcp_fastopen":    {"0x1", "4", "512", "1024", "3\n", "1;echo"},
		"net.ipv4.ip_forward":      {"1"},
	} {
		for _, v := range invalid {
			if ValidBBRValue(key, v) {
				t.Fatalf("accepted %q = %q", key, v)
			}
		}
	}
	p := spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq", TCPRmem: "4096 4096 134217728", TCPWmem: "4096 4096 4096", TCPFastOpen: "0", TCPMTUProbing: "2", Persist: true}
	if !ValidBBR(p) || !strings.Contains(BBRFile(&p), "net.ipv4.tcp_fastopen = 0\n") {
		t.Fatal("boundary", p)
	}
	p.TCPRmem = "4096 4096 4096\n"
	if ValidBBR(p) || BBRFile(&p) != "" || ValidateAction(spec.PluginPlan, &p) == nil {
		t.Fatal("non-canonical config")
	}
}

func TestPluginBBRReceipts(t *testing.T) {
	before := spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq", TCPFastOpen: "1", TCPMTUProbing: "2"}
	target := spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq", TCPFastOpen: "0", Persist: true}
	original := before
	original.Persist = true
	after := BBRRuntime(before, target)
	c := spec.PluginCommand{ID: "job", Action: spec.PluginApply, BBRProbe: true, IncludeBackup: true, Target: &target,
		Approval: &spec.BBRApproval{Expected: before, Digest: Builtin().SHA256, Confirmed: true, ConfigHash: BBRConfigHash(nil)}}
	good := spec.PluginReceipt{ID: c.ID, OS: "linux", Arch: "amd64", Available: []string{"cubic", "bbr"}, Current: &after, Original: &original,
		BBR: &spec.BBRStatus{State: "managed", Stored: &target, ConfigHash: BBRConfigHash(&target)}}
	if err := CheckReceipt(c, good); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*spec.PluginReceipt){
		func(r *spec.PluginReceipt) { r.BBR = nil },
		func(r *spec.PluginReceipt) { r.BBR.State = "ready" },
		func(r *spec.PluginReceipt) { r.BBR.ConfigHash = BBRConfigHash(nil) },
		func(r *spec.PluginReceipt) { r.BBR.Conflicts = []string{"net.ipv4.tcp_fastopen"} },
		func(r *spec.PluginReceipt) { r.BBR.Conflicts = []string{"unknown"} },
		func(r *spec.PluginReceipt) { r.BBR.Conflicts = []string{"net.ipv4.tcp_rmem", "net.ipv4.tcp_rmem"} },
		func(r *spec.PluginReceipt) { r.Original = &before },
		func(r *spec.PluginReceipt) { r.Current = &target },
		func(r *spec.PluginReceipt) { r.Current = &before },
		func(r *spec.PluginReceipt) { r.Recovery = true },
	} {
		r, info := good, *good.BBR
		r.BBR = &info
		edit(&r)
		if CheckReceipt(c, r) == nil {
			t.Fatal("unexpected success", r)
		}
	}
	if CheckReceipt(c, spec.PluginReceipt{ID: "job", Error: "failed", BBR: good.BBR}) == nil {
		t.Fatal("hidden status")
	}
	if CheckReceipt(spec.PluginCommand{ID: "job", Action: spec.PluginInspect}, good) == nil {
		t.Fatal("unexpected extended reply")
	}
}
