package observe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxToolsOnlyChecksLocalExecutables(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if localTools("darwin") != nil {
		t.Fatal("non-Linux platform")
	}
	if err := os.WriteFile(filepath.Join(dir, "traceroute"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mtr"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if x := localTools("linux"); !x.Traceroute || x.MTR {
		t.Fatal(x)
	}
}
