package updater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPruneDownload(t *testing.T) {
	for _, img := range []bool{false, true} {
		root := fixture(t)
		file := "hopaxis-linux-amd64"
		if img {
			file = "hopaxis-docker-linux-amd64.tar.gz"
		}
		dir := filepath.Join(root, "update-cache", version)
		os.MkdirAll(dir, 0700)
		path := filepath.Join(dir, file)
		put(t, path, program)
		put(t, filepath.Join(dir, sumsName), sums(program))
		put(t, filepath.Join(root, "hopaxis-"+version), program)
		PruneDownload(root, version, "amd64", img, digest("unverified"))
		checkFile(t, path, program)
		t.Setenv("HOPAXIS_CACHE_DIR", filepath.Join(root, "update-cache"))
		PruneDownload(root, version, "amd64", img, digest(program))
		checkFile(t, path, program)
		t.Setenv("HOPAXIS_CACHE_DIR", "")
		PruneDownload(root, version, "amd64", img, digest(program))
		if _, e := os.Stat(dir); !os.IsNotExist(e) {
			t.Fatal("redundant files retained", e)
		}
		checkFile(t, filepath.Join(root, "hopaxis-"+version), program)
	}
}
func TestPruneLeavesExternalCacheAndUnknownFiles(t *testing.T) {
	root := fixture(t)
	remote := t.TempDir()
	cache := filepath.Join(root, "update-cache")
	if e := os.Symlink(remote, cache); e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(remote, version)
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	name := filepath.Join(dir, asset)
	put(t, name, program)
	PruneDownload(root, version, "amd64", false, digest(program))
	checkFile(t, name, program)
	os.Remove(cache)
	os.Mkdir(cache, 0700)
	if e := os.Symlink(dir, filepath.Join(cache, version)); e != nil {
		t.Fatal(e)
	}
	PruneDownload(root, version, "amd64", false, digest(program))
	checkFile(t, name, program)
	os.Remove(filepath.Join(cache, version))
	dir = filepath.Join(cache, version)
	os.Mkdir(dir, 0700)
	put(t, filepath.Join(dir, asset), program)
	put(t, filepath.Join(dir, "other"), "keep")
	put(t, filepath.Join(dir, sumsName), "manifest")
	PruneDownload(root, version, "amd64", false, digest(program))
	checkFile(t, filepath.Join(dir, "other"), "keep")
	checkFile(t, filepath.Join(dir, sumsName), "manifest")
}
