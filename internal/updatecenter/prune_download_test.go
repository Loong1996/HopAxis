package updatecenter

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestComposePruneConfirmedNodeOnly(t *testing.T) {
	t.Setenv("HOPAXIS_CACHE_DIR", "")
	const version = "v2.11.0"
	body := []byte("verified test image archive")
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	for _, tc := range []struct {
		name, role, offline, target string
		success, remove             bool
	}{
		{"confirmed", Node, "", version, true, true},
		{"rollback", Node, "", version, false, false},
		{"mismatch", Node, "", "v2.10.0", true, false},
		{"controller", Controller, "", version, true, false},
		{"local", Node, "offline", version, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if e := os.Chmod(root, 0700); e != nil {
				t.Fatal(e)
			}
			d := &composePlatform{DockerConfig: DockerConfig{Role: tc.role, Packages: tc.offline, StateDir: root}, arch: "amd64", archiveDigest: digest, archiveVersion: version}
			cache := filepath.Join(root, "update-cache", version)
			if e := os.MkdirAll(cache, 0700); e != nil {
				t.Fatal(e)
			}
			path := filepath.Join(cache, "hopaxis-docker-linux-amd64.tar.gz")
			if e := os.WriteFile(path, body, 0600); e != nil {
				t.Fatal(e)
			}
			d.pruneDownload(tc.target, tc.success)
			if _, e := os.Stat(path); os.IsNotExist(e) != tc.remove {
				t.Fatal(e)
			}
			if d.archiveVersion != "" || d.archiveDigest != "" {
				t.Fatal("reused stale cleanup record")
			}
		})
	}
}
