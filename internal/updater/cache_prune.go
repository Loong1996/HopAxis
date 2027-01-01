package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// Remove a redundant download only after the running version was durably
// accepted. Explicit mirror caches and offline directories can be shared.
// A cleanup error must never undo an already healthy switch.
func PruneDownload(dir, version, arch string, image bool, expected string) {
	if os.Getenv("HOPAXIS_CACHE_DIR") != "" || !release(version) || !slices.Contains([]string{"amd64", "arm64", "armv7"}, arch) || !safeNodeDirectory(dir) || !validDigest(expected) {
		return
	}
	name := "hopaxis-linux-" + arch
	if image {
		name = "hopaxis-docker-linux-" + arch + ".tar.gz"
	}
	base := filepath.Join(dir, "update-cache")
	st, e := os.Lstat(base)
	if e != nil || !st.IsDir() || !safeOwner(st) {
		return
	}
	root, e := os.OpenRoot(base)
	if e != nil {
		return
	}
	defer root.Close()
	if fi, e := root.Stat("."); e != nil || !os.SameFile(st, fi) {
		return
	}
	leaf, e := root.Lstat(version)
	if e != nil || !leaf.IsDir() || !safeOwner(leaf) {
		return
	}
	v, e := root.OpenRoot(version)
	if e != nil {
		return
	}
	defer v.Close()
	if fi, e := v.Stat("."); e != nil || !os.SameFile(leaf, fi) {
		return
	}
	info, e := v.Lstat(name)
	if e != nil || !info.Mode().IsRegular() || !safeOwner(info) || info.Size() <= 0 || info.Size() >= 128<<20 {
		return
	}
	f, e := v.Open(name)
	if e != nil {
		return
	}
	defer f.Close()
	if current, e := f.Stat(); e != nil || !os.SameFile(info, current) {
		return
	}
	sum := sha256.New()
	n, e := io.Copy(sum, io.LimitReader(f, 128<<20))
	if e != nil || n != info.Size() || hex.EncodeToString(sum.Sum(nil)) != expected {
		return
	}
	if current, e := v.Lstat(name); e != nil || !os.SameFile(info, current) || !current.ModTime().Equal(info.ModTime()) {
		return
	}
	if v.Remove(name) != nil {
		return
	}
	// Keep shared metadata whenever another archive or unrecognized file exists.
	folder, e := v.Open(".")
	if e != nil {
		return
	}
	names, e := folder.ReadDir(4)
	folder.Close()
	if e != nil && e != io.EOF {
		return
	}
	for _, item := range names {
		if item.Name() != sumsName && item.Name() != sumsName+".sig" {
			return
		}
		meta, e := v.Lstat(item.Name())
		if e != nil || !meta.Mode().IsRegular() || !safeOwner(meta) || meta.Size() > 1<<20 {
			return
		}
	}
	for _, item := range names {
		_ = v.Remove(item.Name())
	}
	if current, e := root.Lstat(version); e == nil && os.SameFile(leaf, current) {
		_ = root.Remove(version)
	}
}
