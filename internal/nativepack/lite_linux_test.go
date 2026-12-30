//go:build hopaxis_lite && linux

package nativepack

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNativeLifecycle(t *testing.T) {
	local, data := t.TempDir(), t.TempDir()
	old := Pins
	defer func() { Pins = old; active.Store(nil) }()
	t.Setenv("HOPAXIS_MODULE_DIR", local)
	arch := runtime.GOARCH
	if arch == "arm" {
		arch = "armv7"
	}
	content := []byte("inert fixture, never launched")
	digest := fmt.Sprintf("%x", sha256.Sum256(content))
	Pins = "v2.4.0," + arch + strings.Repeat(","+digest, len(IDs))
	if Configure(data, "v2.4.1", false) == nil {
		t.Fatal("accepted different version")
	}
	if err := Configure(data, "v2.4.0", true); err != nil {
		t.Fatal(err)
	}
	record := Inventory()[0]
	if record.State != "missing" || record.Source != "local" {
		t.Fatal(record)
	}
	req := PackageRequest{Action: "install", ID: record.ID, Digest: digest}
	dst := filepath.Join(local, record.File)
	write := func(raw []byte) {
		if err := os.WriteFile(dst, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var zipped bytes.Buffer
	w := gzip.NewWriter(&zipped)
	w.Write(content)
	w.Close()
	bad := func(q PackageRequest) {
		t.Helper()
		if work, err := Prepare(t.Context(), q); err == nil {
			work.Close()
			t.Fatal("invalid input accepted", q)
		}
	}
	write(append(zipped.Bytes(), 42))
	bad(req)
	write([]byte("not gzip"))
	bad(req)
	write(zipped.Bytes())
	stale := req
	stale.Digest = strings.Repeat("0", 64)
	bad(stale)
	item, err := Prepare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer item.Close()
	conflict, err := Prepare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer conflict.Close()
	if item.Commit() != nil || !Ready(req.ID) || conflict.Commit() == nil {
		t.Fatal("commit conflict")
	}
	target := active.Load().binary(req.ID)
	if e := os.Chmod(target, 0700); e != nil {
		t.Fatal(e)
	}
	if Ready(req.ID) {
		t.Fatal("writable executable accepted")
	}
	if e := os.WriteFile(target, []byte("untrusted"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := Call(t.Context(), req.ID, nil, nil); e != Missing {
		t.Fatal("executed changed component")
	}
	req.Action = "repair"
	oldRepair, err := Prepare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer oldRepair.Close()
	if err = os.Rename(target, target+".moved"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(target, []byte("untrusted"), 0700); err != nil {
		t.Fatal(err)
	}
	if oldRepair.Commit() == nil {
		t.Fatal("replaced a changed repair target")
	}
	item, err = Prepare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer item.Close()
	if item.Commit() != nil || !Ready(req.ID) {
		t.Fatal("repair failed")
	}
	req.Action = "remove"
	rm, err := Prepare(t.Context(), req)
	if err != nil || rm.Commit() != nil || Ready(req.ID) {
		t.Fatal("uninstall", err)
	}
	if err = os.Symlink(dst, target); err != nil {
		t.Fatal(err)
	}
	req.Action = "repair"
	bad(req)
	req.ID = "../bin"
	bad(req)
}

// The caller supplies an isolated output from scripts/package_lite.py. Tests
// compare the delivered programs with a private HTTP server on loopback.
func TestNativeComponentRoundTrip(t *testing.T) {
	dir := os.Getenv("HOPAXIS_TEST_COMPONENT_DIR")
	if dir == "" {
		t.Skip("requires packaged modules")
	}
	t.Setenv("HOPAXIS_MODULE_DIR", dir)
	parts := []string{os.Getenv("HOPAXIS_TEST_COMPONENT_VERSION"), runtime.GOARCH}
	if parts[1] == "arm" {
		parts[1] = "armv7"
	}
	old := Pins
	defer func() { Pins = old; active.Store(nil) }()
	for _, id := range IDs {
		raw, e := os.ReadFile(filepath.Join(dir, "hopaxis-module-"+id+"-linux-"+parts[1]+".gz"))
		if e != nil {
			t.Fatal(e)
		}
		gz, e := gzip.NewReader(bytes.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		var body bytes.Buffer
		if _, e = body.ReadFrom(gz); e != nil {
			t.Fatal(e)
		}
		parts = append(parts, fmt.Sprintf("%x", sha256.Sum256(body.Bytes())))
	}
	Pins = strings.Join(parts, ",")
	if e := Configure(t.TempDir(), parts[0], false); e != nil {
		t.Fatal(e)
	}
	for _, v := range Inventory() {
		p, e := Prepare(t.Context(), PackageRequest{ID: v.ID, Action: "install", Digest: v.Digest})
		if e != nil {
			t.Fatal(e)
		}
		if e = p.Commit(); e != nil {
			t.Fatal(e)
		}
		p.Close()
	}
	for _, id := range []string{DNS, Notifications} {
		e := Call(t.Context(), id, map[string]any{}, nil)
		if e == nil || !strings.Contains(e.Error(), "组件请求未成功") {
			t.Fatal("did not return typed refusal", id, e)
		}
	}
	const token = "temporary-internal-model-test"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("incorrect request")
			http.Error(w, "invalid", 401)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"local"}]}`)
	}))
	defer srv.Close()
	var reply []byte
	if e := Call(t.Context(), Models, map[string]any{"Models": true, "Model": "local", "Key": token, "Endpoint": srv.URL + "/v1/chat/completions"}, &reply); e != nil || string(reply) != `{"data":[{"id":"local"}]}` {
		t.Fatal("worker round trip", e)
	}
}
