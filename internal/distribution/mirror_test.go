package distribution

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareTrustedMirror(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	key := filepath.Join(t.TempDir(), "release.key")
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"keygen", "--key", key}, &out); err != nil {
		t.Fatal(err)
	}
	if Run(t.Context(), []string{"keygen", "--key", key}, io.Discard) == nil {
		t.Fatal("overwrote key")
	}
	pub, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(out.String()), "HOPAXIS_RELEASE_KEY="))
	if err != nil {
		t.Fatal(err)
	}
	file := "hopaxis-linux-arm64"
	payload := []byte("HopAxis test file")
	raw := []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(payload), file))
	pin := fmt.Sprintf("%x", sha256.Sum256(raw))
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("SHA256SUMS", raw)
	write(file, []byte("damaged"))
	run := func(digest string) error { return prepare(src, dst, "v2.0.0", digest, key, io.Discard) }
	if run(pin) == nil {
		t.Fatal("corrupt file passed")
	}
	write(file, payload)
	if run(strings.Repeat("0", 64)) == nil {
		t.Fatal("incorrect manifest pin passed")
	}
	if e := run(pin); e != nil {
		t.Fatal(e)
	}
	if run(pin) == nil {
		t.Fatal("rewrote published tree")
	}
	sig, err := os.ReadFile(filepath.Join(dst, "v2.0.0", "SHA256SUMS.sig"))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || !ed25519.Verify(pub, raw, decoded) {
		t.Fatal("signature")
	}
	dir, err := os.OpenRoot(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	handler := Handler(dir)
	for _, tc := range []struct {
		method, path string
		status       int
	}{{"GET", "/v2.0.0/" + file, 206}, {"GET", "/v2.0.0/", 404}, {"GET", "/v2.0.0/%2e%2e/release.key", 404}, {"POST", "/v2.0.0/" + file, 405}, {"GET", "/dev/test.log", 404}} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("Range", "bytes=0-6")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status || tc.status == 206 && w.Body.String() != "HopAxis" {
			t.Errorf("%s returned %d %q", tc.path, w.Code, w.Body.String())
		}
	}
	if serve(t.Context(), dst, "0.0.0.0:0", "", "") == nil {
		t.Fatal("plaintext external listener")
	}
	if err = os.Symlink(key, filepath.Join(dst, "v2.0.0", "install.sh")); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v2.0.0/install.sh", nil))
	if w.Code != 404 {
		t.Fatal("symlink served")
	}
}
