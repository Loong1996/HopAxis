package updater

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestDeliveryAuthenticatedCacheThenPanelThenOfficial(t *testing.T) {
	dir := fixture(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	const task = "m-123456789"
	pin := digest(sums(program))
	proof, err := SignOfficialPin(key, version, pin, task)
	if err != nil {
		t.Fatal(err)
	}
	if !verifyPin(proof, digest(string(pub)), version, pin, task) || verifyPin(proof, digest(string(pub)), version, pin, "different") || verifyPin(proof, digest("other"), version, pin, task) || verifyPin(proof, digest(string(pub)), "v2.3.5", pin, task) {
		t.Fatal("invalid proof binding")
	}
	tr := downloads{files: map[string]string{github + sumsName: sums(program), github + asset: program}}
	files := map[string]string{sumsName: sums(program), asset: program}
	var calls []string
	var done spec.DownloadProgress
	d := Delivery{ID: task, DataDir: dir, Fingerprint: digest(string(pub)), Panel: func(ctx context.Context, name string) (PanelFile, error) {
		calls = append(calls, name)
		b, ok := files[name]
		if !ok {
			return PanelFile{}, os.ErrNotExist
		}
		return PanelFile{ReadCloser: io.NopCloser(strings.NewReader(b)), Proof: proof, Size: int64(len(b))}, nil
	}, Progress: func(p spec.DownloadProgress) {
		if !p.Valid() {
			t.Error(p)
		}
		done = p
	}}
	run := func(origin string, want ...string) {
		t.Helper()
		calls = nil
		if err := fetchOnline(WithDelivery(t.Context(), d), dir, version, asset, &tr); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(calls, want) || done.Phase != "ready" || done.Source != origin {
			t.Fatal("source order", calls, done)
		}
		checkFile(t, filepath.Join(dir, "hopaxis-"+version), program)
	}
	run("panel", sumsName, asset)
	tr.expect(t)
	// A different task needs no new panel proof after an independent receipt
	// and confirmed local binary, even if every network path is unavailable.
	d.ID = "another-task"
	run("cache")
	tr.expect(t)
	cache := filepath.Join(dir, "update-cache", version)
	put(t, filepath.Join(cache, asset), "modified")
	run("panel", asset)
	tr.expect(t)
	put(t, filepath.Join(cache, asset), "modified")
	files[asset] = "bad package"
	run("github", asset)
	tr.expect(t, github+asset)
	// A malicious cache cannot forge a receipt by replacing both files.
	put(t, filepath.Join(cache, sumsName), sums("other"))
	put(t, filepath.Join(cache, asset), "other")
	delete(files, asset)
	delete(files, sumsName)
	run("github", sumsName)
	tr.expect(t, github+sumsName, github+asset)
	// A proof from another maintenance job is insufficient without local trust.
	dir = t.TempDir()
	d.DataDir = dir
	files[sumsName] = sums(program)
	run("github", sumsName)
	tr.expect(t, github+sumsName, github+asset)
}
func TestDeliveryNoOriginAndOffline(t *testing.T) {
	dir := fixture(t)
	d := Delivery{ID: "download-only", DataDir: dir, Panel: func(context.Context, string) (PanelFile, error) {
		t.Fatal("panel contacted with strict mirror policy")
		return PanelFile{}, os.ErrNotExist
	}}
	ctx := WithDelivery(t.Context(), d)
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_MIRRORS", mirror)
	t.Setenv("HOPAXIS_SUMS_SHA256", digest(sums(program)))
	tr := downloads{files: map[string]string{prefix + sumsName: sums(program), prefix + asset: program}}
	if err := fetchOnline(ctx, dir, version, asset, &tr); err != nil {
		t.Fatal(err)
	}
	tr.expect(t, prefix+sumsName, prefix+asset)
	if err := fetchOnline(ctx, dir, version, asset, &tr); err != nil {
		t.Fatal(err)
	}
	tr.expect(t)
	if err := fetch(ctx, dir, t.TempDir(), version, asset, "system"); err == nil {
		t.Fatal("offline deployment fell back")
	}
}

func TestDeliveryNoImplicitOriginOnPanelRestriction(t *testing.T) {
	dir := fixture(t)
	tr := downloads{files: map[string]string{github + sumsName: sums(program), github + asset: program}}
	calls := 0
	d := Delivery{ID: "blocked", NoOrigin: true, DataDir: dir, Panel: func(context.Context, string) (PanelFile, error) { calls++; return PanelFile{}, os.ErrNotExist }}
	if err := fetchOnline(WithDelivery(t.Context(), d), dir, version, asset, &tr); err == nil || calls != 1 {
		t.Fatal(err, calls)
	}
	tr.expect(t)
	t.Setenv("HOPAXIS_MIRRORS", "https://github.com/Loong1996/HopAxis/releases/download")
	if err := fetchOnline(WithDelivery(t.Context(), d), dir, version, asset, &tr); err == nil || calls != 1 {
		t.Fatal(err, calls)
	}
	tr.expect(t)
}

func TestDeliveryAnchorRejectsSharedAndLinkedRoots(t *testing.T) {
	d := Delivery{DataDir: fixture(t)}
	pin := digest(sums(program))
	unsafe := t.TempDir()
	if err := os.Chmod(unsafe, 0700); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(unsafe, version), pin)
	path := filepath.Join(d.DataDir, "update-trust")
	if err := os.Symlink(unsafe, path); err != nil {
		t.Fatal(err)
	}
	if d.anchor(version) != "" {
		t.Fatal("accepted symlinked trust directory")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	d.remember(version, pin)
	if d.anchor(version) != pin {
		t.Fatal("missing protected receipt")
	}
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
	if d.anchor(version) != "" {
		t.Fatal("shared receipts treated as private")
	}
}
