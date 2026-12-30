package node

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestHealthPermissionFile(t *testing.T) {
	dir := t.TempDir()
	if m := readHealthPermission(dir); m.State != "disabled" {
		t.Fatal(m)
	}
	name := filepath.Join(dir, "network-tests.json")
	write := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	valid := `{"version":1,"checks":[{"kind":"tcping","target":"45.244.171.3:8443"}]}`
	for _, bad := range []string{`{"version":1,"checks":null}`, `{"version":1,"version":1}`, `{"version":1,"target":"45.244.171.3"}`, `{"version":1,"Checks":[]}`, `{"version":1,"checks":[{"kind":"ping","target":"127.0.0.1"}]}`} {
		write(name, bad)
		if m := readHealthPermission(dir); m.State != "invalid" {
			t.Fatal("invalid accepted", m)
		}
	}
	write(name, valid)
	m := readHealthPermission(dir)
	if m.State != "ready" {
		t.Fatal(m)
	}
	if e := os.Chmod(name, 0644); e != nil {
		t.Fatal(e)
	}
	if readHealthPermission(dir).State != "invalid" {
		t.Fatal("world-readable accepted")
	}
	if e := os.Remove(name); e != nil {
		t.Fatal(e)
	}
	write(name+".other", valid)
	if e := os.Symlink(name+".other", name); e != nil {
		t.Fatal(e)
	}
	if readHealthPermission(dir).State != "invalid" {
		t.Fatal("symlink accepted")
	}
	n := Node{}
	n.o.Driver.DataDir = dir
	r := spec.Report{}
	n.healthReport(&r)
	if !slices.Contains(r.Status.Drivers, spec.HealthFeature) || r.HealthChecks != nil {
		t.Fatal("reported without negotiation")
	}
	n.features = []string{spec.HealthFeature}
	r = spec.Report{}
	n.healthReport(&r)
	if r.HealthChecks == nil || r.HealthChecks.Manifest.State != "invalid" {
		t.Fatal("missing manifest")
	}
	n.healthReply(t.Context(), spec.Reply{Features: n.features, HealthChecks: &spec.HealthCommand{Known: r.HealthChecks.Manifest.Fingerprint()}})
	r = spec.Report{}
	n.healthReport(&r)
	if r.HealthChecks != nil {
		t.Fatal("unchanged manifest resent")
	}
}
