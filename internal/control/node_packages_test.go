package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
)

func packageBody(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func packageResponse[T any](t *testing.T, c webClient, path string, body any) T {
	t.Helper()
	method, payload := "GET ", ""
	if body != nil {
		method, payload = "POST ", packageBody(t, body)
	}
	raw, _ := c.call(t, method+"/node-packages"+path, payload, 200)
	var result T
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func packageWait(t *testing.T, c webClient, id, want string) packageJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		j := packageResponse[packageJob](t, c, "/jobs/"+id, nil)
		if j.Status == want {
			return j
		}
		if time.Now().After(deadline) || !j.busy() {
			t.Fatalf("want %s, got %+v", want, j)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNodePackageAuthorization(t *testing.T) {
	f := permissionSite(t)
	write, _ := permissionKey(t, f, "write")
	observer := permissionStaff(t, f, "observer")
	for _, path := range []string{"GET /node-packages", "GET /node-packages/jobs/test", "POST /node-packages/settings", "POST /node-packages/preview", "POST /node-packages/jobs", "POST /node-packages/jobs/x/chunk", "POST /node-packages/jobs/x/retry", "POST /node-packages/jobs/x/cancel"} {
		for _, c := range []webClient{write, observer, f.guest} {
			want := 403
			if c.token == "" && c.cookie == nil {
				want = 401
			}
			c.call(t, path, "", want)
		}
	}
	view := packageResponse[packageView](t, f.admin, "", nil)
	if !view.Capabilities["cache"] || view.Capabilities["official"] || view.Capabilities["local"] || !view.Settings.MirrorOnly {
		t.Fatal(view)
	}
	f.admin.call(t, "POST /node-packages/settings", `{"path":"/tmp/release"}`, 400)
	f.admin.call(t, "POST /node-packages/preview", `{"action":"prepare","directory":"/tmp"}`, 400)
	f.admin.call(t, "POST /node-packages/settings", `{}`, 403, func(r *http.Request) { r.Header.Set("Origin", "https://invalid.test") })
	req := packageRequest{Action: "prepare", Review: view.Review, Selection: distribution.Selection{Native: true, Architectures: []string{"amd64"}}}
	// The writable cache is on, but it does not grant permission to
	// trust an unknown manifest or make any outbound requests.
	f.admin.call(t, "POST /node-packages/preview", packageBody(t, req), 422)
	for _, settings := range []packageSettings{
		{Version: "dev", AllowOfficial: true},
		{Version: "v2.9.9", AllowOfficial: true},
		{Version: "dev", MirrorOnly: true, Mirrors: []string{"https://127.0.0.1:9/private"}},
		{Version: "dev", MirrorOnly: true, PublicURL: "https://name:pass@visible.invalid/"},
	} {
		f.admin.call(t, "POST /node-packages/settings", packageBody(t, map[string]any{"settings": settings, "review": view.Review}), 422)
	}
}

func TestNodePackageTaskRestartAndScope(t *testing.T) {
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "HOPAXIS_") {
			t.Setenv(key, "")
		}
	}
	base := t.TempDir()
	options := Options{Version: "dev", DataDir: filepath.Join(base, "data"), NodePackageDir: filepath.Join(base, "cache"),
		NodePackageSources: "https://mirror.internal/releases", Password: "testing-credential-2026", Advertise: "https://127.0.0.1:9843"}
	start := func() (*Server, webClient) {
		s, err := Open(options)
		if err != nil {
			t.Fatal(err)
		}
		return s, testConsole(t, s)
	}
	s, guest := start()
	admin := guest.login(t)
	view := packageResponse[packageView](t, admin, "", nil)
	script := []byte("#!/bin/sh\n# HOPAXIS_SUMS_SHA256 HOPAXIS_MIRROR_ONLY")
	files := map[string][]byte{"join-node.sh": script, "install.sh": script, "hopaxis-node.service": []byte("service component"), "hopaxis-linux-amd64": []byte("\x7fELF\x02\x01" + strings.Repeat("\x00", 12) + "\x3e\x00")}
	var manifest bytes.Buffer
	var uploads []distribution.Upload
	for name, data := range files {
		fmt.Fprintf(&manifest, "%x  %s\n", sha256.Sum256(data), name)
		uploads = append(uploads, distribution.Upload{Name: name, Size: int64(len(data))})
	}
	cfg := view.Settings
	cfg.Digest = fmt.Sprintf("%x", sha256.Sum256(manifest.Bytes()))
	cfg.PublicURL = "https://inside.invalid/downloads"
	settings := map[string]any{"review": view.Review, "settings": cfg}
	result := packageResponse[map[string]string](t, admin, "/settings", settings)
	admin.call(t, "POST /node-packages/settings", packageBody(t, settings), 409)
	req := packageRequest{Action: "import", Review: result["review"], Selection: distribution.Selection{Architectures: []string{"amd64"}, Native: true}, Manifest: manifest.Bytes(), Files: uploads}
	approve := func(req packageRequest) packageRequest {
		var token struct {
			Approval string `json:"approval"`
		}
		token = packageResponse[struct {
			Approval string `json:"approval"`
		}](t, admin, "/preview", req)
		if token.Approval == "" {
			t.Fatal("missing preview approval")
		}
		req.Approval = token.Approval
		return req
	}
	req = approve(req)
	other := guest.login(t)
	other.call(t, "POST /node-packages/jobs", packageBody(t, req), 409)
	modified := req
	modified.Files = slices.Clone(req.Files)
	modified.Files[0].Size++
	admin.call(t, "POST /node-packages/jobs", packageBody(t, modified), 409)
	j := packageResponse[packageJob](t, admin, "/jobs", req)
	if j.Status != "uploading" {
		t.Fatal(j)
	}
	admin.call(t, "POST /node-packages/jobs", packageBody(t, req), 409)
	path := "/jobs/" + j.ID
	chunk := func(name string, offset int64, data []byte) map[string]any {
		return map[string]any{"name": name, "offset": offset, "data": data}
	}
	admin.call(t, "POST /node-packages"+path+"/chunk", packageBody(t, chunk("../controller.db", 0, script)), 409)
	packageResponse[packageJob](t, admin, path+"/chunk", chunk("join-node.sh", 0, script[:7]))
	packageResponse[packageJob](t, admin, path+"/cancel", struct{}{})
	j = packageResponse[packageJob](t, admin, path+"/retry", struct{}{})
	if j.Status != "uploading" || j.Uploads[0].Offset != 7 {
		t.Fatal(j)
	}
	if _, err := s.openNodePackage("dev", cfg.Digest, "join-node.sh"); err == nil {
		t.Fatal("premature release")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, guest = start()
	defer s.Close()
	admin = guest.login(t)
	j = packageResponse[packageJob](t, admin, path, nil)
	if j.Status != "interrupted" {
		t.Fatalf("auto-resumed after restart: %+v", j)
	}
	j = packageResponse[packageJob](t, admin, path+"/retry", struct{}{})
	for _, u := range j.Uploads {
		packageResponse[packageJob](t, admin, path+"/chunk", chunk(u.Name, u.Offset, files[u.Name][u.Offset:]))
	}
	packageWait(t, admin, j.ID, "succeeded")
	admin.call(t, "POST /node-packages/jobs", packageBody(t, req), 409)
	view = packageResponse[packageView](t, admin, "", nil)
	if len(view.Releases) != 1 || view.Releases[0].Mirrors[0] != cfg.PublicURL+"/node-packages/"+cfg.Digest || len(view.Releases[0].Native) != 1 {
		t.Fatal(view)
	}
	for _, name := range []string{"join-node.sh", "SHA256SUMS"} {
		f, err := s.openNodePackage("dev", cfg.Digest, name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(f)
		f.Close()
		if err != nil || len(b) == 0 {
			t.Fatal(err)
		}
	}
	download := func(name string, want int) {
		url := strings.TrimSuffix(guest.base, "/api/v2") + "/node-packages/" + cfg.Digest + "/dev/" + name
		r, err := http.NewRequest("GET", url, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Range", "bytes=0-4")
		res, err := guest.http.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatal(name, res.StatusCode)
		}
	}
	download("join-node.sh", 206)
	download("controller.db", 404)
	download("hopaxis-controller.service", 404)
	if err := os.WriteFile(filepath.Join(options.NodePackageDir, cfg.Digest, "dev", "join-node.sh"), []byte("tamper"), 0600); err != nil {
		t.Fatal(err)
	}
	download("join-node.sh", 404)
	verify := approve(packageRequest{Review: view.Review, Action: "verify"})
	j = packageResponse[packageJob](t, admin, "/jobs", verify)
	packageWait(t, admin, j.ID, "failed")
	clean := approve(packageRequest{Review: view.Review, Action: "clean", Version: "dev", Digest: cfg.Digest})
	j = packageResponse[packageJob](t, admin, "/jobs", clean)
	packageWait(t, admin, j.ID, "succeeded")
	download("SHA256SUMS", 404)
	audit, _ := admin.call(t, "GET /audit", "", 200)
	if !bytes.Contains(audit, []byte("node_package_clean")) || bytes.Contains(audit, []byte(options.NodePackageDir)) {
		t.Fatal("invalid audit")
	}
}

func TestNodePackageOrderUsesOnlyCompleteMatchingBackups(t *testing.T) {
	makeItem := func(kind, url, pin string, extra bool) packageRelease {
		s := distribution.Snapshot{Version: "dev", Digest: pin, Files: map[string]string{"join-node.sh": "pin-of-join"}}
		if extra {
			s.Files["install.sh"] = "pin-of-install"
		}
		return packageRelease{Kind: kind, Mirrors: []string{url}, NodeRelease: distribution.NodeRelease{Snapshot: s}}
	}
	local := "https://local.invalid/releases"
	full := "https://backup.invalid/release"
	partial := "https://first.invalid/release"
	unrelated := "https://other.invalid/release"
	for _, prefer := range []bool{true, false} {
		rows := []packageRelease{makeItem("cache", local, "a", true), makeItem("remote", full, "a", true),
			makeItem("remote", partial, "a", false), makeItem("remote", unrelated, "b", true)}
		orderPackageSources(rows, packageSettings{PreferMirrors: prefer, Mirrors: []string{partial, full, unrelated}})
		want := []string{local, full}
		short := []string{local, partial, full}
		if prefer {
			want = []string{full, local}
			short = []string{partial, full, local}
		}
		if !slices.Equal(rows[0].Mirrors, want) || !slices.Equal(rows[1].Mirrors, want) || !slices.Equal(rows[2].Mirrors, short) || !slices.Equal(rows[3].Mirrors, []string{unrelated}) {
			t.Fatal(rows)
		}
	}
}

func TestNodePackageApprovedReadOnlyReleasesAndCA(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "dev")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	assets := []string{"install.sh", "hopaxis-controller.service", "hopaxis-node.service", "hopaxis-sdk.zip",
		"hopaxis-linux-arm64", "hopaxis-drivers-linux-arm64.tar.gz", "hopaxis-docker-linux-arm64.tar.gz",
		"HopAxis-android.apk", "HopAxis-unsigned.ipa", "luci-app-hopaxis_2.1.1_all.ipk", "hopaxis-node_2.1.1_x86_64.ipk", "PREVIEW.html"}
	var manifest strings.Builder
	for _, name := range assets {
		content := "public-" + name
		write(name, content)
		fmt.Fprintf(&manifest, "%x  %s\n", sha256.Sum256([]byte(content)), name)
	}
	write("SHA256SUMS", manifest.String())
	write("SHA256SUMS.sig", "invalid detached signature")
	write("join-node.sh", "private contents")
	s, err := Open(Options{Version: "dev", Password: "testing-credential-2026", DataDir: t.TempDir(), ReleaseDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	guest := testConsole(t, s)
	admin := guest.login(t)
	origin := strings.TrimSuffix(guest.base, "/api/v2")
	guest.call(t, "GET /installation-config?node=ix", "", 401)
	raw, _ := admin.call(t, "GET /installation-config?node=ix", "", 200)
	var cfg struct {
		DownloadCA map[string]string `json:"download_ca"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg.DownloadCA["origin"] != origin || cfg.DownloadCA["pem"] != s.auth.Root.Cert || bytes.Contains(raw, []byte("PRIVATE KEY")) {
		t.Fatal("unexpected built-in trust scope", err)
	}
	if s.installationCA("outside-san.invalid:9810") != nil {
		t.Fatal("CA offered for unrelated SAN")
	}
	external := &Server{options: Options{CertFile: "custom.crt", KeyFile: "custom.key"}, auth: s.auth, tls: s.tls}
	if external.installationCA("127.0.0.1:9810") != nil {
		t.Fatal("CA offered for external TLS configuration")
	}
	verify := func(method, name string, want int) {
		t.Helper()
		req, err := http.NewRequest(method, origin+"/releases/dev/"+name, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Range", "bytes=0-5")
		resp, err := guest.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want || bytes.Contains(b, []byte("private")) {
			t.Fatal(method, name, resp.StatusCode, err)
		}
		if want == 206 && method == "GET" && string(b) != "public" {
			t.Fatal(name, "wrong range")
		}
	}
	for _, name := range assets {
		want := 206
		if name == "PREVIEW.html" {
			want = 404
		}
		verify("GET", name, want)
		verify("HEAD", name, want)
	}
	verify("GET", "join-node.sh", 404)
	verify("GET", "SHA256SUMS.sig", 404)
	write("install.sh", "private-install.sh")
	verify("GET", "install.sh", 404)
	verify("HEAD", "install.sh", 404)
	write("SHA256SUMS", "not an approved manifest")
	verify("GET", "SHA256SUMS", 404)
	verify("GET", "hopaxis-sdk.zip", 404)
}

func TestNodePackageCacheDefaults(t *testing.T) {
	t.Setenv("HOPAXIS_SUMS_SHA256", "")
	for _, mode := range []string{"", "auto", "off", "0", "collision", "symlink"} {
		t.Run("mode-"+mode, func(t *testing.T) {
			dir := t.TempDir()
			cache := filepath.Join(dir, ".node-packages")
			target := t.TempDir()
			opt := Options{Version: "dev", DataDir: dir, Password: "testing-credential-2026", NodePackageDir: mode}
			switch mode {
			case "collision":
				if err := os.WriteFile(cache, []byte("existing file"), 0600); err != nil {
					t.Fatal(err)
				}
				opt.NodePackageDir = "auto"
			case "symlink":
				if err := os.Symlink(target, cache); err != nil {
					t.Skip(err)
				}
				opt.NodePackageDir = "auto"
			}
			s, err := Open(opt)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			guest := testConsole(t, s)
			admin := guest.login(t)
			view := packageResponse[packageView](t, admin, "", nil)
			want := mode == "" || mode == "auto"
			if view.Capabilities["cache"] != want || view.Capabilities["official"] || !view.Settings.MirrorOnly || len(view.Cache) != 0 {
				t.Fatalf("unexpected initial permissions: %+v", view.Capabilities)
			}
			if want {
				if info, e := os.Stat(cache); e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
					t.Fatalf("unsafe cache root: %v %v", info, e)
				}
				if _, e := distribution.NewCache(cache, dir); e == nil {
					t.Fatal("custom directory overlaps controller")
				}
			} else {
				req := packageRequest{Action: "prepare", Review: view.Review}
				admin.call(t, "POST /node-packages/preview", packageBody(t, req), 409)
			}
			if mode == "collision" || mode == "symlink" {
				if len(view.Warnings) == 0 {
					t.Fatal("cache problem not reported")
				}
				if mode == "collision" {
					b, e := os.ReadFile(cache)
					if e != nil || string(b) != "existing file" {
						t.Fatal("existing file overwritten")
					}
				}
				if files, e := os.ReadDir(target); e != nil || len(files) > 0 {
					t.Fatal("touched symlink target")
				}
			} else if !want {
				if _, e := os.Stat(cache); !os.IsNotExist(e) {
					t.Fatal("cache created while disabled")
				}
			}
		})
	}
}
