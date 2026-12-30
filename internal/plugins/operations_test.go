package plugins

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestControlledPluginClosedManifest(t *testing.T) {
	for _, p := range Market() {
		if _, err := p.Verify(); err != nil {
			t.Fatal(p.Source, err)
		}
	}
	for _, bad := range []string{
		`{"action":"service.pause","access":"read"}`,
		`{"action":"service.pause","access":"write","url":"https://example.invalid"}`,
		`{"action":"node.exec","access":"execute"}`, `{"action":"node.info","access":"execute","path":"/etc"}`,
		`{"action":"service.pause","access":"write"},{"action":"service.pause","access":"write"}`,
		`{"action":"widget.crisp","access":"write"}`, `{"action":"ingress.manage","access":"execute"}`,
	} {
		raw := strings.Replace(`{"id":"scoped","name":"demo","version":"1.0.0","description":"desk","actions":[],"operations":[INSERT]}`, "INSERT", bad, 1)
		p := Package{Source: "private", Manifest: raw, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))}
		if _, err := p.Verify(); err == nil {
			t.Fatal("unsafe manifest accepted", bad)
		}
	}
}
