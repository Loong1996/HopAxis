package plugins

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginManifest(t *testing.T) {
	if m, err := Builtin().Verify(); err != nil || m.ID != BuiltinID {
		t.Fatal(m, err)
	}
	const valid = `{"id":"example","version":"1.2.3","name":"示例","description":"只读","actions":["node.info"]}`
	pkg := func(s string) Package { return Package{"offline", fmt.Sprintf("%x", sha256.Sum256([]byte(s))), s} }
	if _, err := pkg(valid).Verify(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		valid + `{}`, strings.Repeat(" ", 8200) + valid, strings.Replace(valid, "example", "bbr", 1), strings.Replace(valid, "1.2.3", "01.2.3", 1),
		strings.Replace(valid, "node.info", "exec", 1), strings.Replace(valid, "node.info", `node.info","node.info`, 1),
		strings.Replace(valid, "node.info", "bbr.apply", 1), strings.Replace(valid, "node.info", "bbr.restore", 1),
		strings.Replace(valid, "{", `{"id":"bad",`, 1), strings.Replace(valid, "{", `{"script":"x",`, 1),
		strings.Replace(valid, "actions", "Actions", 1),
	} {
		if _, err := pkg(bad).Verify(); err == nil {
			t.Errorf("unexpected success %q", bad)
		}
	}
	p := pkg(valid)
	p.Manifest += " "
	if _, e := p.Verify(); e == nil {
		t.Fatal("digest bypass")
	}
	p = pkg(valid)
	p.Source = BuiltinSource
	if _, e := p.Verify(); e == nil {
		t.Fatal("source spoofing")
	}
	if !Newer("1.10.0", "1.9.9") || Newer("2.0.0", "2.0.0") || Newer("0.3.4", "1.0.0") {
		t.Fatal("version order")
	}
	if ValidateAction(spec.PluginInspect, &spec.BBRParameters{}) == nil || ValidateAction(spec.PluginPlan, &spec.BBRParameters{Algorithm: "bbr", Qdisc: "../../../"}) == nil {
		t.Fatal("invalid parameters accepted")
	}
}

func TestPluginLegacyBuiltin(t *testing.T) {
	old := Package{Source: BuiltinSource, SHA256: readOnlyDigest, Manifest: `{
  "id": "bbr",
  "version": "1.0.0",
  "name": "BBR 参数管理",
  "description": "读取节点 TCP 拥塞控制算法和默认队列，检查目标算法并保存参数方案。不会修改系统网络。",
  "actions": ["bbr.inspect", "bbr.plan"]
}
`}
	m, e := old.Verify()
	if e != nil || len(m.Actions) != 2 {
		t.Fatal(m, e)
	}
	old.Manifest = strings.Replace(old.Manifest, "bbr.plan", "bbr.apply", 1)
	old.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(old.Manifest)))
	if _, err := old.Verify(); err == nil {
		t.Fatal("modified old builtin")
	}
}
