package plugins

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestWidgetPackage(t *testing.T) {
	b, e := os.ReadFile("../../plugins/ix-operations.json")
	if e != nil {
		t.Fatal(e)
	}
	verify := func(data string) error {
		p := Package{Source: "example", Manifest: data, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
		_, e := p.Verify()
		return e
	}
	src := string(b)
	if e := verify(src); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"http://example.invalid", "node.exec", "routes.ix", ""} {
		if verify(strings.Replace(src, "nodes.health", bad, 1)) == nil {
			t.Fatal("unexpected widget", bad)
		}
	}
	if verify(strings.Replace(src, `"widgets":`, `"widgets":[],"widgets":`, 1)) == nil {
		t.Fatal("duplicate")
	}
}
