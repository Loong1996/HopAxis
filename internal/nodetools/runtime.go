// Package nodetools resolves only root-installed, release-verified programs.
// A node's writable data volume never acts as a general executable search path.
package nodetools

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	Native     = "/usr/local/lib/hopaxis/runtime"
	Docker     = "/usr/local/bin/hopaxis-runtime"
	Nginx      = "ha-nginx"
	ForwardxWG = "ha-forwardxwg"
)

func Find(name string) (path, digest string) {
	if runtime.GOOS != "linux" || name != Nginx && name != ForwardxWG {
		return "", ""
	}
	for _, dir := range []string{Native, Docker} {
		if !secureDirectory(dir) {
			continue
		}
		if sum := verify(dir, name); sum != "" {
			return filepath.Join(dir, name), sum
		}
	}
	return "", ""
}

func verify(dir, name string) string {
	meta := filepath.Join(dir, "runtime.sha256")
	if !trustedFile(meta, 4096, false) {
		return ""
	}
	data, e := os.ReadFile(meta)
	if e != nil {
		return ""
	}
	needs := map[string]bool{name: true}
	if name == Nginx {
		for _, lib := range []string{"ha-musl", "libcrypto.so.3", "libssl.so.3", "libpcre2-8.so.0", "libz.so.1"} {
			needs[lib] = true
		}
	}
	pins := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		pin, file, ok := strings.Cut(line, "  ")
		if !ok || len(pin) != 64 || pins[file] != "" {
			return ""
		}
		pins[file] = pin
	}
	for file := range needs {
		p := filepath.Join(dir, file)
		if !trustedFile(p, 32<<20, strings.HasPrefix(file, "ha-")) {
			return ""
		}
		f, e := os.Open(p)
		if e != nil {
			return ""
		}
		h := sha256.New()
		_, e = io.Copy(h, io.LimitReader(f, 32<<20+1))
		err := f.Close()
		if err != nil || e != nil || hex.EncodeToString(h.Sum(nil)) != pins[file] {
			return ""
		}
	}
	return pins[name]
}
func trustedFile(path string, max int64, executable bool) bool {
	st, e := os.Lstat(path)
	return e == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= max && trusted(st) && (!executable || st.Mode().Perm()&0111 != 0)
}
func secureDirectory(path string) bool {
	for p := path; p != "/"; p = filepath.Dir(p) {
		f, e := os.Lstat(p)
		if e != nil || !f.IsDir() || !trusted(f) {
			return false
		}
	}
	return true
}

func IsNginx(path string) bool { return path == Native+"/"+Nginx || path == Docker+"/"+Nginx }

// The standalone musl loader sees this single library directory. No
// environment changes, shell, host linker or nginx configuration is used.
func Command(path string, args []string) (string, []string) {
	if !IsNginx(path) {
		return path, args
	}
	dir := filepath.Dir(path)
	return filepath.Join(dir, "ha-musl"), append([]string{"--library-path", dir, path}, args...)
}
