package plugins

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
)

func packageForTest(raw string) Package {
	return Package{Source: "example", Manifest: raw, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))}
}

func TestPluginOfflineBundle(t *testing.T) {
	data, e := os.ReadFile("../../plugins/handover-v2.json")
	if e != nil {
		t.Fatal(e)
	}
	raw := string(data)
	orig := packageForTest(raw)
	m, e := orig.Verify()
	if e != nil || len(m.Data) != 1 || len(m.Pages) != 2 || len(m.Resources) != 1 || len(m.Settings) != 5 || len(m.Requires) != 1 || len(m.Guide) != 2 {
		t.Fatal(m, e)
	}
	if !m.Requires[0].Accepts("example", "1.9.9") || m.Requires[0].Accepts("other", "1.9.9") || m.Requires[0].Accepts("example", "2.0.0") {
		t.Fatal("source and version range")
	}
	m.MinController = "2.1.0"
	if !m.SupportsController("v2.1.1") || m.SupportsController("dev") || m.SupportsController("v2.0.99") {
		t.Fatal("controller version")
	}
	other := orig
	other.Source = "lab"
	if _, err := other.Verify(); err == nil {
		t.Fatal("unbound source")
	}
	for _, change := range [][2]string{
		{"hopaxis.plugin.v1", "hopaxis.plugin.v2"},
		{`"data":`, `"files":`},
		{`"guide":`, `"script":"https://example.invalid/a.js","guide":`},
		{`"default":false`, `"default":false,"default":true`},
		{`"default":false`, `"Default":true`},
		{`"default":false`, `"default":null`},
		{`"default":30`, `"default":3.0`},
		{`"default":30`, `"default":121`},
		{`"default":30`, `"default":"30"`},
		{`"min":5,`, ""},
		{`"text"`, `"password"`},
		{`"早班","晚班"`, `"早班","早班"`},
		{`"key":"shift"`, `"key":"team"`},
		{`"key":"notes"`, `"key":"../file"`},
		{`"limit":12`, `"limit":33`},
		{`"resource":"notes"`, `"resource":"other"`},
		{`"value":`, `"value":"<script>1</script>","x":`},
		{"交班前复查最近作业和新接入节点。", "https://host/a.js"},
		{"交班前复查最近作业和新接入节点。", "<img src=x>"},
		{"交班前复查最近作业和新接入节点。", strings.Repeat("x", 513)},
		{"当班情况", "<script>"},
		{"nodes.health", "node.exec"},
		{`"page":"log"`, `"page":"missing"`},
		{`"point":"jobs"`, `"point":"store"`},
		{`"point":"jobs"`, `"point":"node.exec"`},
		{`"settings":["team"`, `"settings":["other"`},
		{`"actions": []`, `"actions": ["bbr.apply"]`},
		{`"node-info"`, `"handover"`},
		{`"1.9.9"`, `"0.9.9"`},
		{`"min_version":`, `"url":"https://host/x","min_version":`},
		{`"key":"check"`, `"key":"check","key":"x"`},
	} {
		bad := strings.Replace(raw, change[0], change[1], 1)
		if bad == raw {
			t.Fatalf("missing test fragment %s", change[0])
		}
		if _, err := packageForTest(bad).Verify(); err == nil {
			t.Errorf("permitted %s -> %s", change[0], change[1])
		}
	}
	if _, err := packageForTest(raw + strings.Repeat(" ", 32<<10)).Verify(); err == nil {
		t.Fatal("oversize accepted")
	}
	pub, priv, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	r, e := newVerifier("example", hex.EncodeToString(pub))
	if e != nil {
		t.Fatal(e)
	}
	payload := strings.Replace(catalogFixture(raw), `"source":"lab"`, `"source":"example"`, 1)
	if _, e := r.Verify(signPluginCatalog(t, priv, payload)); e != nil {
		t.Fatal(e)
	}
	for _, part := range []string{"请先安装", "交班前复查"} {
		changed := strings.Replace(payload, part, "替换", 1)
		if changed == payload {
			t.Fatal("missing signed test fragment")
		}
		if _, e := r.Verify(signPluginCatalog(t, priv, changed)); e == nil {
			t.Fatal("modified bundled data retained old digest")
		}
	}
}
