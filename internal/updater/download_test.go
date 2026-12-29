package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	version = "v2.3.4"
	asset   = "hopaxis-linux-amd64"
	program = "#!/bin/sh\n[ \"$1\" = version ] && echo " + version + "\n"
	mirror  = "https://mirror.example/releases"
	prefix  = mirror + "/" + version + "/"
	github  = origin + "/" + version + "/"
)

func digest(data string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
}

func sums(program string) string {
	return strings.ToUpper(digest(program)) + " *./" + asset + "\r\n"
}

func fixture(t *testing.T) string {
	t.Helper()
	for _, key := range []string{"MIRRORS", "MIRROR_ONLY", "SUMS_FILE", "SUMS_SHA256", "RELEASE_KEY", "CACHE_DIR"} {
		t.Setenv("HOPAXIS_"+key, "")
	}
	return t.TempDir()
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func checkFile(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("%s = %q, %v", path, b, err)
	}
}

// No real DNS or GitHub traffic, including redirect targets.
type downloads struct {
	files     map[string]string
	redirects map[string]string
	requests  []string
}

func (d *downloads) RoundTrip(req *http.Request) (*http.Response, error) {
	url := req.URL.String()
	d.requests = append(d.requests, url)
	body, ok := d.files[url]
	res := &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
	if redirect, found := d.redirects[url]; found {
		res.StatusCode = 302
		res.Header.Set("Location", redirect)
	} else if !ok {
		res.StatusCode = 404
	}
	return res, nil
}

func (d *downloads) expect(t *testing.T, urls ...string) {
	t.Helper()
	if !slices.Equal(d.requests, urls) {
		t.Fatalf("requests %v, expected %v", d.requests, urls)
	}
	d.requests = nil
}

func TestMirrorRequiresIndependentTrust(t *testing.T) {
	dir := fixture(t)
	t.Setenv("HOPAXIS_MIRRORS", mirror)
	d := downloads{files: map[string]string{prefix + sumsName: sums(program), prefix + asset: program}}
	for _, mode := range []string{"1", "0"} {
		t.Setenv("HOPAXIS_MIRROR_ONLY", mode)
		if err := fetchOnline(t.Context(), dir, version, asset, &d); err == nil {
			t.Fatal("accepted self-declared manifest")
		}
		if mode == "1" {
			d.expect(t)
		} else {
			d.expect(t, github+sumsName)
		}
	}

	// The default official manifest is never taken from a writable cache.
	dirCache := filepath.Join(dir, "update-cache", version)
	if err := os.MkdirAll(dirCache, 0700); err != nil {
		t.Fatal(err)
	}
	bad := program + "# altered\n"
	put(t, filepath.Join(dirCache, sumsName), sums(bad))
	put(t, filepath.Join(dirCache, asset), bad)
	const cdn = "https://release-assets.githubusercontent.com/download?token=redacted"
	d.redirects = map[string]string{github + sumsName: cdn}
	d.files[cdn] = sums(program)
	d.files[prefix+asset] = bad
	d.files[github+asset] = program
	if err := fetchOnline(t.Context(), dir, version, asset, &d); err != nil {
		t.Fatal(err)
	}
	d.expect(t, github+sumsName, cdn, prefix+asset, github+asset)
	checkFile(t, filepath.Join(dir, "hopaxis-"+version), program)
	checkFile(t, filepath.Join(dirCache, asset), program)
}

func TestPinnedTLSMirrorsAndCache(t *testing.T) {
	dir := fixture(t)
	cache := t.TempDir()
	t.Setenv("HOPAXIS_CACHE_DIR", cache)
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_SUMS_SHA256", strings.ToUpper(digest(sums(program))))
	var mu sync.Mutex
	var requests []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/a/" + version + "/" + sumsName:
			io.WriteString(w, sums(program)+"\n")
		case "/b/" + version + "/" + sumsName:
			io.WriteString(w, sums(program))
		case "/b/" + version + "/" + asset:
			io.WriteString(w, program+"# modified")
		case "/c/" + version + "/" + asset:
			io.WriteString(w, program)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("HOPAXIS_MIRRORS", srv.URL+"/a/, "+srv.URL+"/b, "+srv.URL+"/c")
	run := func(want ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := fetchOnline(ctx, dir, version, asset, srv.Client().Transport); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(requests, want) {
			t.Fatalf("requests %v, want %v", requests, want)
		}
		requests = nil
		checkFile(t, filepath.Join(dir, "hopaxis-"+version), program)
		checkFile(t, filepath.Join(cache, version, asset), program)
		checkFile(t, filepath.Join(cache, version, sumsName), sums(program))
	}
	a, b, c := "/a/"+version+"/", "/b/"+version+"/", "/c/"+version+"/"
	run(a+sumsName, b+sumsName, b+asset, c+asset)
	run()
	put(t, filepath.Join(cache, version, asset), "corrupt")
	run(a+asset, b+asset, c+asset)
}

func TestSignedMirrorsAndKeyRotation(t *testing.T) {
	dir := fixture(t)
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(raw string) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(raw))) + "\n"
	}
	const second = "https://second.example"
	const other = second + "/" + version + "/"
	t.Setenv("HOPAXIS_RELEASE_KEY", base64.StdEncoding.EncodeToString(public))
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_MIRRORS", mirror+","+second)
	raw := sums(program)
	d := downloads{files: map[string]string{
		prefix + sumsName: strings.ReplaceAll(raw, "\r\n", "\n"), prefix + sumsName + ".sig": sign(raw),
		other + sumsName: raw, other + sumsName + ".sig": sign(raw), other + asset: program,
	}}
	run := func() error { return fetchOnline(t.Context(), dir, version, asset, &d) }
	if err := run(); err != nil {
		t.Fatal(err)
	}
	d.expect(t, prefix+sumsName, prefix+sumsName+".sig", other+sumsName, other+sumsName+".sig", other+asset)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	d.expect(t)

	// A cached, authentically signed release for another version must not
	// prevent trying fresh signed releases, or be staged as this version.
	older := strings.ReplaceAll(program, version, "v2.3.3")
	cached := filepath.Join(dir, "update-cache", version)
	put(t, filepath.Join(cached, asset), older)
	put(t, filepath.Join(cached, sumsName), sums(older))
	put(t, filepath.Join(cached, sumsName+".sig"), sign(sums(older)))
	if err := run(); err != nil {
		t.Fatal(err)
	}
	d.expect(t, prefix+sumsName, prefix+sumsName+".sig", other+sumsName, other+sumsName+".sig", other+asset)
	checkFile(t, filepath.Join(dir, "hopaxis-"+version), program)

	next, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_RELEASE_KEY", base64.StdEncoding.EncodeToString(next))
	t.Setenv("HOPAXIS_MIRROR_ONLY", "0")
	t.Setenv("HOPAXIS_MIRRORS", second)
	d.files[github+sumsName] = raw
	d.files[github+asset] = program
	if err := run(); err == nil || !strings.Contains(err.Error(), "签名") {
		t.Fatalf("accepted old key or unsigned origin: %v", err)
	}
	d.expect(t, other+sumsName, other+sumsName+".sig", github+sumsName, github+sumsName+".sig")
}

func TestTrustedLocalManifest(t *testing.T) {
	dir := fixture(t)
	t.Setenv("HOPAXIS_MIRRORS", mirror)
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	path := filepath.Join(t.TempDir(), "trusted")
	t.Setenv("HOPAXIS_SUMS_FILE", path)
	d := downloads{files: map[string]string{prefix + asset: program}}
	run := func() error { return fetchOnline(t.Context(), dir, version, asset, &d) }
	if err := run(); err == nil {
		t.Fatal("missing trusted file")
	}
	put(t, path, sums(program))
	t.Setenv("HOPAXIS_SUMS_SHA256", digest("other"))
	if err := run(); err == nil {
		t.Fatal("ignored mismatched pin")
	}
	t.Setenv("HOPAXIS_SUMS_SHA256", digest(sums(program)))
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_RELEASE_KEY", base64.StdEncoding.EncodeToString(public))
	if err := run(); err == nil {
		t.Fatal("ignored missing signature")
	}
	d.expect(t)
	put(t, path+".sig", base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(sums(program)))))
	if err := run(); err != nil {
		t.Fatal(err)
	}
	d.expect(t, prefix+asset)
	t.Setenv("HOPAXIS_RELEASE_KEY", "")
	t.Setenv("HOPAXIS_SUMS_SHA256", "")
	if err := run(); err != nil {
		t.Fatal(err)
	}
	d.expect(t)
	put(t, path, sums(program)+sums(program))
	if err := run(); err == nil {
		t.Fatal("trusted file must be rechecked before using cached binary")
	}
	d.expect(t)
}
