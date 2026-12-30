package plugins

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestPluginAssetIsolation(t *testing.T) {
	good := `{"id":"desk","name":"d","version":"1.0.0","description":"d","actions":[],"assets":[{"key":"help","title":"说明","text":"line\nnext"}],"operations":[{"action":"host.traffic","access":"read"}],"pages":[{"key":"daily","title":"交接","assets":["help"],"operations":["host.traffic"],"sidebar":true}]}`
	verify := func(s string) error {
		_, e := (Package{Source: "private", Manifest: s, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(s)))}).Verify()
		return e
	}
	if e := verify(good); e != nil {
		t.Fatal(e)
	}
	for _, sub := range [][2]string{
		{"line", "<script>"}, {"line", "https://example.invalid"}, {"line", strings.Repeat("x", 2049)},
		{`"text":`, `"url":"https://example.invalid","text":`},
		{`["help"]`, `["fake"]`}, {`["help"]`, `["help","help"]`},
		{`["host.traffic"]`, `["node.info"]`}, {`"sidebar":true`, `"sidebar":"https://example.invalid"`},
		{`"help"`, `"../help"`}, {`"host.traffic","access":"read"`, `"host.snapshot","access":"write"`},
	} {
		if verify(strings.Replace(good, sub[0], sub[1], 1)) == nil {
			t.Fatal(sub)
		}
	}
}
