package updater

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
)

// Cache failures are misses. Never execute or hard-link a cached file. All
// reads go through the same staging and integrity checks as network downloads.
func openCache(dir, version string) *os.Root {
	base := os.Getenv("HOPAXIS_CACHE_DIR")
	if base == "" {
		base = filepath.Join(dir, "update-cache")
	}
	if os.MkdirAll(base, 0700) != nil {
		return nil
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil
	}
	defer root.Close()
	if err := root.Mkdir(version, 0700); err != nil && !os.IsExist(err) {
		return nil
	}
	cache, _ := root.OpenRoot(version)
	return cache
}

func cachedSource(cache *os.Root) source {
	return func(_ context.Context, name string) (io.ReadCloser, error) {
		info, err := cache.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return nil, os.ErrNotExist
		}
		return cache.Open(name)
	}
}

func saveCache(cache *os.Root, staged, asset string, m *manifest, withManifest bool) {
	binary, err := os.Open(staged)
	if err != nil {
		return
	}
	defer binary.Close()
	if !cacheFile(cache, asset, binary) || !withManifest {
		return
	}
	if m.signature != nil && !cacheFile(cache, sumsName+".sig", bytes.NewReader(m.signature)) {
		return
	}
	cacheFile(cache, sumsName, bytes.NewReader(m.raw))
}

func cacheFile(cache *os.Root, name string, r io.Reader) bool {
	tmp := ".cache-" + rand.Text()
	f, err := cache.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false
	}
	defer cache.Remove(tmp)
	_, err = io.Copy(f, r)
	return f.Close() == nil && err == nil && cache.Rename(tmp, name) == nil
}
