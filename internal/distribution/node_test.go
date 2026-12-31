package distribution

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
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

// Test data models release byte streams, not runnable software. The live
// browser test exercises an actual cross-compiled Linux binary.
func testAssets() map[string][]byte {
	script := []byte("#!/bin/sh\n# HOPAXIS_MIRROR_ONLY HOPAXIS_SUMS_SHA256\n")
	assets := map[string][]byte{
		"join-node.sh": script, "install.sh": script, "load-image.sh": script,
		"hopaxis-node.service":         []byte("[Service]\nExecStart=/usr/local/bin/hopaxis node\n"),
		"hopaxis-drivers.json":         []byte(`{"realm":"2.9.6","gost":"3.3.3"}`),
		"hopaxis-dev-linux.tar.gz":     []byte("legacy development drivers"),
		"hopaxis-offline-linux.tar.gz": []byte("legacy release drivers"),
		"PREVIEW.html":                 []byte("do not copy"),
		"hopaxis-controller.service":   []byte("out of node scope"),
	}
	for i, arch := range architectures {
		header := []byte("\x7fELF\x02\x01\x01" + strings.Repeat("\x00", 13))
		header[18] = []byte{62, 183, 40}[i]
		if arch == "armv7" {
			header[4] = 1
		}
		assets["hopaxis-linux-"+arch] = append(header, bytes.Repeat([]byte(arch), 8192)...)
		assets["hopaxis-docker-linux-"+arch+".tar.gz"] = []byte("image " + arch)
		assets["hopaxis-drivers-linux-"+arch+".tar.gz"] = []byte("drivers " + arch)
	}
	return assets
}

func sums(assets map[string][]byte) []byte {
	var lines []string
	for name, content := range assets {
		lines = append(lines, fmt.Sprintf("%s  %s\n", hash(content), name))
	}
	slices.Sort(lines)
	return []byte(strings.Join(lines, ""))
}

func mustStage(t *testing.T, version string, raw []byte) (*Cache, *Stage) {
	t.Helper()
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stage, err := c.Stage(version, hash(raw))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stage.Close)
	return c, stage
}

func TestManifestScopeAndCompatibility(t *testing.T) {
	a := testAssets()
	raw := sums(a)
	meta, err := ParseManifest("dev", hash(raw), raw)
	if err != nil || meta.Files["PREVIEW.html"] != "" || meta.Files[DriverVersionsName] == "" {
		t.Fatal(meta, err)
	}
	for _, line := range []string{"\nnot-a-checksum  install.sh\n", hash(nil) + " *./install.sh\n", hash(nil) + " ../install.sh\n", hash(nil) + " .upload.zip\n"} {
		b := append(bytes.Clone(raw), line...)
		if _, err := ParseManifest("dev", hash(b), b); err == nil {
			t.Fatal("accepted malformed manifest", line)
		}
	}
	if _, err := ParseManifest("dev", hash(nil), raw); err == nil {
		t.Fatal("accepted incorrect pin")
	}
	for _, arch := range architectures {
		names, err := meta.Required(Selection{Architectures: []string{arch}, Native: true, Drivers: true, Docker: true})
		if err != nil || !slices.Contains(names, "hopaxis-drivers-linux-"+arch+".tar.gz") || !slices.Contains(names, DriverVersionsName) || slices.Contains(names, "hopaxis-dev-linux.tar.gz") || slices.Contains(names, "hopaxis-controller.service") {
			t.Fatal(names, err)
		}
		delete(meta.Files, "hopaxis-drivers-linux-"+arch+".tar.gz")
	}
	for _, version := range []string{"dev", "v2.7.9"} {
		meta.Version = version
		expected := "hopaxis-offline-linux.tar.gz"
		if version == "dev" {
			expected = "hopaxis-dev-linux.tar.gz"
		}
		names, err := meta.Required(Selection{Architectures: architectures, Native: true, Drivers: true})
		if err != nil || !slices.Contains(names, expected) || len(names) != 8 {
			t.Fatal(names, err)
		}
	}
	delete(meta.Files, "join-node.sh")
	if _, err := meta.Required(Selection{Architectures: architectures, Native: true}); err == nil || !strings.Contains(err.Error(), "join-node.sh") {
		t.Fatal(err)
	}
	for _, bad := range []Selection{{}, {Architectures: []string{"x86_64"}, Native: true}, {Architectures: []string{"amd64", "amd64"}, Docker: true}, {Architectures: architectures, Docker: true, Drivers: true}} {
		if bad.Validate() == nil {
			t.Fatal("invalid selection passed", bad)
		}
	}
	from, to := t.TempDir(), t.TempDir()
	for name, body := range a {
		if name != "PREVIEW.html" {
			if err := os.WriteFile(filepath.Join(from, name), body, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(from, ManifestName), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(from, to, "dev", hash(raw), "", io.Discard); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(to)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	list, err := ReadCatalog(root)
	if err != nil || len(list) != 1 || list[0].Files["PREVIEW.html"] != "" || len(list[0].MirrorScripts) != 2 {
		t.Fatal(err, list)
	}
	for _, name := range []string{"PREVIEW.html", "hopaxis-controller.service", "../data", "SHA256SUMS.sig", "/etc/passwd"} {
		if f, err := OpenNodeFile(root, "dev", hash(raw), name); err == nil {
			f.Close()
			t.Fatal("unauthorized", name)
		}
	}
}

func TestMirrorTrustBoundary(t *testing.T) {
	for _, v := range []string{
		"http://cache", "https://name:token@mirror.invalid/dist", "https://cache.invalid:0", "https://host:65536/a",
		"https://cache/a/../b", "https://cache/%2e%2e", "https://cache/a?credential=removed", "https://cache/a#secret",
		"https://github.com/releases", "https://objects.GITHUBusercontent.COM./", "https://ghcr.io/a", "https://registry-1.docker.io",
		"https://source.githubassets.com", "https://[::zzz]/a", "https://host////path", "https://host/path\\other",
	} {
		if val, err := MirrorURL(v); err == nil {
			t.Errorf("accepted %s as %s", v, val)
		}
	}
	allowed, err := AllowedMirrors("https://LOCAL.example/Approved/, https://[fd00::5]:443/releases https://10.1.1.8:8443")
	if err != nil || len(allowed) != 3 || allowed[0] != "https://local.example/Approved" {
		t.Fatal(allowed, err)
	}
	for _, selected := range [][]string{{"https://local.example/Approved/extra"}, {"https://127.0.0.1"}, {"https://local.example/approved"}, {allowed[1], allowed[1]}} {
		if f, err := NewFetcher(allowed, selected, false, "dev", hash(nil), nil); err == nil {
			f.Close()
			t.Error("out-of-scope mirror accepted")
		}
	}
	if _, err := NewFetcher(allowed, allowed, true, "dev", hash(nil), nil); err == nil {
		t.Fatal("development fallback enabled")
	}
	if _, err := NewFetcher(allowed, allowed, false, "dev", "", nil); err == nil {
		t.Fatal("missing pin accepted")
	}
}

func TestCachePublicationAndCleanup(t *testing.T) {
	a := testAssets()
	raw := sums(a)
	c, s := mustStage(t, "dev", raw)
	sel := Selection{Architectures: architectures, Native: true, Docker: true, Drivers: true}
	m, err := s.WriteManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	names, err := m.Required(sel)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		b := a[name]
		if _, err := s.UploadChunk(name, 0, b, int64(len(b))); err != nil {
			t.Fatal(err)
		}
	}
	if f, err := c.OpenFile("dev", m.Digest, ManifestName); err == nil {
		f.Close()
		t.Fatal("private stage exposed")
	}
	if _, err := s.UploadChunk("../../outside", 0, []byte("bad"), 3); err == nil {
		t.Fatal("invalid path accepted")
	}
	if err := s.Publish(sel); err != nil {
		t.Fatal(err)
	}
	inv := new(Inventory)
	list, entries, err := c.List(inv)
	if err != nil || len(entries) != 1 || entries[0].Partial != 0 || len(list) != 1 || !slices.Equal(list[0].Drivers, architectures) || !slices.Equal(list[0].Docker, architectures) || list[0].DriverVersions["realm"] != "2.9.6" {
		t.Fatal(list, entries, err)
	}
	for _, name := range names {
		f, err := c.OpenFile("dev", m.Digest, name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(f)
		f.Close()
		if err != nil || !bytes.Equal(got, a[name]) {
			t.Fatal(name, err)
		}
	}
	if err := s.published.WriteFile("hopaxis-linux-amd64", a["hopaxis-linux-arm64"], 0600); err != nil {
		t.Fatal(err)
	}
	if f, err := c.OpenFile("dev", m.Digest, "hopaxis-linux-amd64"); err == nil {
		f.Close()
		t.Fatal("damaged payload exposed")
	}
	list, _, err = c.List(inv)
	if err != nil || len(list) != 1 || slices.Contains(list[0].Native, "amd64") {
		t.Fatal(err, list)
	}
	if err := s.published.WriteFile("secret.env", []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	if c.Clean("dev", m.Digest) == nil {
		t.Fatal("removed unrecognized contents")
	}
	if _, err := s.published.Stat(ManifestName); err != nil {
		t.Fatal("partial cleanup", err)
	}
	if err := s.published.Remove("secret.env"); err != nil {
		t.Fatal(err)
	}
	if err := c.Clean("dev", m.Digest); err != nil {
		t.Fatal(err)
	}
	if _, entries, err := c.List(inv); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestCacheDoesNotExposePrivatePathsOrLinks(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "controller.db")
	if err := os.WriteFile(secret, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"relative", dir, filepath.Join(dir, "db", "sub")} {
		if _, err := NewCache(path, filepath.Join(dir, "db")); err == nil {
			t.Fatal("unsafe root", path)
		}
	}
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCache(link); err == nil {
		t.Fatal("symlink accepted")
	}
	a := testAssets()
	raw := sums(a)
	c, s := mustStage(t, "dev", raw)
	if err := s.work.Symlink(secret, "install.sh"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Part("install.sh", true); err == nil {
		t.Fatal("followed staged link")
	}
	if _, err := s.Part("hopaxis-controller.service", true); err == nil {
		t.Fatal("controller-specific asset staged")
	}
	if c.Clean("dev", hash(raw)) == nil {
		t.Fatal("removed linked file")
	}
	if b, err := os.ReadFile(secret); err != nil || string(b) != "private" {
		t.Fatal("touched private file")
	}
}

func TestOfflineArchiveAndIncorrectArchitecture(t *testing.T) {
	for _, mode := range []string{"valid", "bad-digest", "invalid-elf", "wrong-arch", "duplicate", "nested", "link", "old-installer", "no-join"} {
		t.Run(mode, func(t *testing.T) {
			a := testAssets()
			switch mode {
			case "wrong-arch":
				a["hopaxis-linux-amd64"] = a["hopaxis-linux-arm64"]
			case "invalid-elf":
				a["hopaxis-linux-amd64"] = []byte("not ELF")
			case "old-installer":
				a["install.sh"] = []byte("#!/bin/sh\n")
			case "no-join":
				delete(a, "join-node.sh")
			}
			raw := sums(a)
			a[ManifestName] = raw
			if mode == "bad-digest" {
				a["join-node.sh"] = []byte("tampered")
			}
			var output bytes.Buffer
			z := zip.NewWriter(&output)
			write := func(name string, data []byte, mode os.FileMode) {
				h := &zip.FileHeader{Name: name}
				h.SetMode(mode)
				w, err := z.CreateHeader(h)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write(data); err != nil {
					t.Fatal(err)
				}
			}
			for name, b := range a {
				write(name, b, 0600)
			}
			switch mode {
			case "duplicate":
				write(ManifestName, raw, 0600)
			case "nested":
				write("../outside", nil, 0600)
			case "link":
				write("host.pem", []byte("/path"), os.ModeSymlink|0600)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			c, stage := mustStage(t, "dev", raw)
			if _, err := stage.UploadChunk("bundle.zip", 0, output.Bytes(), int64(output.Len())); err != nil {
				t.Fatal(err)
			}
			sel := Selection{Architectures: []string{"amd64"}, Native: true, Drivers: true}
			err := stage.ImportZIP(t.Context(), sel, nil)
			if err == nil {
				err = stage.Publish(sel)
			}
			if (err == nil) != (mode == "valid") {
				t.Fatal(mode, err)
			}
			list, _, err := c.List(new(Inventory))
			if err != nil || (len(list) == 1) != (mode == "valid") {
				t.Fatal(mode, err, list)
			}
			if stage.UploadOffset("bundle.zip") != 0 {
				t.Fatal("retained zip")
			}
		})
	}
}

func testCA(t *testing.T, server *httptest.Server) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_NODE_PACKAGE_CA_FILE", path)
}

func TestOrderedSourceIntegrityAndResume(t *testing.T) {
	a := testAssets()
	raw := sums(a)
	a[ManifestName] = raw
	c, stage := mustStage(t, "dev", raw)
	const name = "hopaxis-linux-amd64"
	var requests []string
	var mu sync.Mutex
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie")+r.Header.Get("Authorization")+r.URL.RawQuery != "" {
			t.Error("unexpected credentials")
		}
		mu.Lock()
		requests = append(requests, r.URL.Path+" "+r.Header.Get("Range"))
		mu.Unlock()
		src, file, found := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/dev/")
		if !found || (src != "main" && src != "backup") {
			t.Error("followed a redirect")
			w.WriteHeader(403)
			return
		}
		data := a[file]
		if src == "main" {
			switch file {
			case "join-node.sh":
				data = []byte("modified")
			case "install.sh":
				w.WriteHeader(404)
				return
			case "hopaxis-node.service":
				http.Redirect(w, r, "/forbidden?redacted", 302)
				return
			case name:
				if r.Header.Get("Range") == "" {
					w.Header().Set("Content-Length", fmt.Sprint(len(data)))
					_, _ = w.Write(data[:100])
					return
				}
				if r.Header.Get("Range") != "bytes=100-" {
					t.Error("bad resume offset")
				}
				http.ServeContent(w, r, file, time.Time{}, bytes.NewReader(data))
				return
			}
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()
	testCA(t, server)
	roots := []string{server.URL + "/main", server.URL + "/backup"}
	var events []Progress
	f, err := NewFetcher(roots, roots, false, "dev", hash(raw), func(event Progress) { events = append(events, event) })
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sel := Selection{Architectures: []string{"amd64"}, Native: true, Docker: true, Drivers: true}
	if err := f.Prefetch(t.Context(), stage, sel); err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(sel); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	seen := slices.Clone(requests)
	mu.Unlock()
	for _, request := range []string{"/main/dev/SHA256SUMS ", "/main/dev/hopaxis-linux-amd64 bytes=100-", "/backup/dev/install.sh ", "/backup/dev/join-node.sh ", "/backup/dev/hopaxis-node.service "} {
		if !slices.Contains(seen, request) {
			t.Fatalf("missing %q, got %v", request, seen)
		}
	}
	for _, event := range events {
		if strings.Contains(event.Error, "redacted") {
			t.Fatal("leaked query")
		}
	}
	if err := f.Prefetch(t.Context(), stage, sel); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(requests) != len(seen) {
		t.Error("reused package contacted network")
	}
	mu.Unlock()
	if l, _, err := c.List(new(Inventory)); err != nil || len(l) != 1 || l[0].Files[name] != hash(a[name]) {
		t.Fatal(l, err)
	}
	if r, err := f.Probe(t.Context(), roots[1], sel); err != nil || len(r.Native) != 1 || len(r.Drivers) != 1 {
		t.Fatal(r, err)
	}
}

func TestMirrorFailures(t *testing.T) {
	a := testAssets()
	raw := sums(a)
	a[ManifestName] = raw
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/slow/"):
			<-r.Context().Done()
		case strings.HasPrefix(r.URL.Path, "/bad/"):
			_, _ = w.Write([]byte("untrusted list"))
		default:
			_, _ = w.Write(a[filepath.Base(r.URL.Path)])
		}
	}))
	defer server.Close()
	roots := []string{server.URL + "/bad", server.URL + "/slow", server.URL + "/healthy"}
	makeFetcher := func(selected []string) *Fetcher {
		t.Helper()
		f, err := NewFetcher(roots, selected, false, "dev", hash(raw), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(f.Close)
		f.tr.ResponseHeaderTimeout = 100 * time.Millisecond
		return f
	}
	sel := Selection{Architectures: []string{"amd64"}, Native: true}
	t.Setenv("HOPAXIS_NODE_PACKAGE_CA_FILE", "")
	untrusted := makeFetcher(roots[2:])
	untrusted.tr.TLSClientConfig.RootCAs = x509.NewCertPool()
	if _, err := untrusted.Probe(t.Context(), roots[2], sel); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatal(err)
	}
	testCA(t, server)
	c, s := mustStage(t, "dev", raw)
	if err := makeFetcher(roots[:2]).Prefetch(t.Context(), s, sel); err == nil {
		t.Fatal("all mirrors failed but returned success")
	}
	if l, _, err := c.List(new(Inventory)); err != nil || len(l) != 0 {
		t.Fatal("unverified file published", err, l)
	}
	if err := makeFetcher(roots).Prefetch(t.Context(), s, sel); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := makeFetcher(roots).Prefetch(cancelled, s, sel); err == nil {
		t.Fatal("cancel ignored")
	}
}

func TestNodeBBRHostAssets(t *testing.T) {
	a := testAssets()
	const tools = "hopaxis-tools-linux-arm64.tar.gz"
	a[tools] = []byte("pinned tools")
	a["setup-bbr.sh"] = []byte("#!/bin/sh\n# fixed helper installer\n")
	raw := sums(a)
	s, err := ParseManifest("dev", hash(raw), raw)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.Mkdir("dev", 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range a {
		if err := root.WriteFile("dev/"+name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var inv Inventory
	docker := Selection{Architectures: []string{"arm64"}, Docker: true}
	release := inv.Inspect(root, s)
	files, err := release.Required(docker)
	if err != nil || !slices.Contains(files, "hopaxis-linux-arm64") || !slices.Contains(files, "setup-bbr.sh") ||
		!slices.Contains(release.Docker, "arm64") {
		t.Fatal(files, err)
	}
	native := Selection{Architectures: []string{"arm64"}, Native: true}
	if assets, e := release.Required(native); e != nil || !slices.Contains(assets, tools) || slices.Contains(files, tools) {
		t.Fatal("native must fetch the runtime, Docker already embeds it", e)
	}
	if err = root.Remove("dev/" + tools); err != nil {
		t.Fatal(err)
	}
	release = inv.Inspect(root, s)
	if _, e := release.Required(native); e == nil || slices.Contains(release.Native, "arm64") || !slices.Contains(release.Docker, "arm64") {
		t.Fatal("missing runtime confused native and Docker readiness")
	}
	if err = root.Remove("dev/hopaxis-linux-arm64"); err != nil {
		t.Fatal(err)
	}
	release = inv.Inspect(root, s)
	if _, err := release.Required(docker); err == nil || slices.Contains(release.Docker, "arm64") {
		t.Fatal("incomplete Docker package advertised")
	}
	if err = root.WriteFile("dev/setup-bbr.sh", []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	release = inv.Inspect(root, s)
	if _, err := release.Required(Selection{Architectures: []string{"amd64"}, Native: true}); err == nil || len(release.Native)+len(release.Docker) != 0 {
		t.Fatal("damaged installer treated as a legacy manifest")
	}
}
