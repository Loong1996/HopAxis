package control

import (
	"os"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
)

func clearPackageSettings(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "HOPAXIS_") {
			t.Setenv(key, "")
		}
	}
}

func TestNodePackageGitHubPolicy(t *testing.T) {
	clearPackageSettings(t)
	const version = "v2.6.1"
	const pin = "acacacacacacacacacacacacacacacacacacacacacacacacacacacacacacacac"
	for _, tt := range []struct {
		name      string
		configure func(*testing.T, *Options)
		direct    bool
		digest    string
	}{
		{"release", nil, true, ""},
		{"no-cache", func(_ *testing.T, o *Options) { o.NodePackageDir = "off" }, true, ""},
		{"disabled", func(_ *testing.T, o *Options) { o.DisableOfficialPackages = true }, false, ""},
		{"strict", func(t *testing.T, o *Options) {
			o.AllowOfficialPackages = true
			t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
		}, false, ""},
		{"mirror", func(_ *testing.T, o *Options) { o.NodePackageSources = "https://private.example/releases" }, false, ""},
		{"offline", func(t *testing.T, o *Options) { o.UpdateDir = t.TempDir() }, false, ""},
		{"developer", func(_ *testing.T, o *Options) { o.Version = "dev" }, false, ""},
		{"pin", func(t *testing.T, _ *Options) { t.Setenv("HOPAXIS_SUMS_SHA256", pin) }, true, pin},
		{"stale-docker-pin", func(t *testing.T, _ *Options) {
			t.Setenv("HOPAXIS_SUMS_VERSION", "v2.6.0")
			t.Setenv("HOPAXIS_SUMS_SHA256", pin)
		}, true, ""},
		{"invalid-pin", func(t *testing.T, _ *Options) { t.Setenv("HOPAXIS_SUMS_SHA256", "bad") }, false, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := Options{DataDir: t.TempDir(), Version: version, Password: "testing-credential-2026"}
			if tt.configure != nil {
				tt.configure(t, &o)
			}
			s, err := Open(o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			view := s.packageView()
			if view.Settings.githubOnly() != tt.direct || view.Settings.MirrorOnly == tt.direct ||
				view.Settings.Digest != tt.digest || view.Job != nil || len(view.Releases) != 0 {
				t.Fatal(view)
			}
			if tt.direct && (!view.Capabilities["official"] || view.Settings.Version != version) {
				t.Fatal(view)
			}
			req := packageRequest{Action: "prepare", Selection: distribution.Selection{
				Native: true, Docker: true, Architectures: []string{"amd64"}}, Review: view.Review}
			j, err := s.nodePackages.validateJob(&req)
			if tt.direct && view.Capabilities["cache"] {
				if err != nil || j.Digest != tt.digest || j.Version != version {
					t.Fatal(j, err)
				}
			} else if err == nil {
				t.Fatal("unapproved GitHub prefetch")
			}
		})
	}
}

func TestNodePackageGitHubPinAndRetry(t *testing.T) {
	clearPackageSettings(t)
	opt := Options{DataDir: t.TempDir(), Version: "v2.6.1", Password: "testing-credential-2026"}
	start := func() (*Server, webClient) {
		s, err := Open(opt)
		if err != nil {
			t.Fatal(err)
		}
		// Keep this persistence test deterministic and entirely offline.
		s.stop()
		s.workers.Wait()
		return s, testConsole(t, s).login(t)
	}
	s, admin := start()
	view := packageResponse[packageView](t, admin, "", nil)
	req := packageRequest{Action: "prepare", Review: view.Review, Selection: distribution.Selection{
		Native: true, Architectures: []string{"amd64"}}}
	preview := packageResponse[struct{ Approval string }](t, admin, "/preview", req)
	req.Approval = preview.Approval
	bad := req
	bad.Digest = strings.Repeat("c", 64)
	admin.call(t, "POST /node-packages/jobs", packageBody(t, bad), 409)
	j := packageResponse[packageJob](t, admin, "/jobs", req)
	if j.Digest != "" || j.Status != "queued" {
		t.Fatal(j)
	}
	// No worker runs in this test. Bind the result of an isolated lookup.
	j.Status = "running"
	s.nodePackages.mu.Lock()
	s.nodePackages.state.Job.Status = "running"
	s.nodePackages.mu.Unlock()
	pin := s.nodePackages.trusted[opt.Version]
	if !distribution.ValidDigest(pin) {
		t.Fatal("expected built-in release pin")
	}
	if s.bindPackageDigest(t.Context(), &j, strings.Repeat("a", 64)) == nil || s.packageView().Job.Digest != "" || j.Digest != "" {
		t.Fatal("conflicting pin was accepted or persisted for retry")
	}
	if err := s.bindPackageDigest(t.Context(), &j, pin); err != nil {
		t.Fatal(err)
	}
	if s.bindPackageDigest(t.Context(), &j, strings.Repeat("b", 64)) == nil {
		t.Fatal("overwrote the pin")
	}
	s.Close()
	s, admin = start()
	retry := "/jobs/" + j.ID + "/retry"
	if retried := packageResponse[packageJob](t, admin, retry, struct{}{}); retried.Digest != pin || retried.Status != "queued" {
		t.Fatal(retried)
	}
	s.Close()

	// A new controller follows its own release. An old job cannot silently
	// move to it, or regain permission after a change to mirror-only mode.
	opt.Version = "v2.6.2"
	s, admin = start()
	view = s.packageView()
	if view.Settings.Version != opt.Version || view.Settings.Digest != "" {
		t.Fatal(view)
	}
	admin.call(t, "POST /node-packages"+retry, "{}", 409)
	view.Settings.MirrorOnly = true
	view.Settings.AllowOfficial = false
	packageResponse[map[string]string](t, admin, "/settings", map[string]any{"review": view.Review, "settings": view.Settings})
	s.Close()
	opt.Version = "v2.6.3"
	s, admin = start()
	defer s.Close()
	cfg := s.packageView().Settings
	if !cfg.MirrorOnly || cfg.AllowOfficial || cfg.Version != view.Settings.Version {
		t.Fatal(cfg)
	}
	admin.call(t, "POST /node-packages"+retry, "{}", 409)
}

func TestNodePackageChoiceFollowsPanelOrFixed(t *testing.T) {
	clearPackageSettings(t)
	opts := Options{DataDir: t.TempDir(), Version: "2.6.3", Password: "testing-credential-2026"}
	var server *Server
	var admin webClient
	start := func(version string) packageView {
		t.Helper()
		if server != nil {
			server.Close()
			server = nil
		}
		opts.Version = version
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		server = s
		s.stop()
		s.workers.Wait()
		admin = testConsole(t, s).login(t)
		return packageResponse[packageView](t, admin, "", nil)
	}
	defer func() {
		if server != nil {
			server.Close()
		}
	}()
	v := start(opts.Version)
	if !v.Following || v.PanelVersion != "v2.6.3" || !v.Settings.githubOnly() || !distribution.ValidDigest(v.KnownPins[v.PanelVersion]) {
		t.Fatalf("wrong default: %+v", v)
	}
	change := func(c packageChoice) {
		t.Helper()
		req := map[string]any{"review": v.Review, "choice": c}
		packageResponse[map[string]string](t, admin, "/settings", req)
		admin.call(t, "POST /node-packages/settings", packageBody(t, req), 409)
		v = packageResponse[packageView](t, admin, "", nil)
		if v.Job != nil || len(v.Releases) > 0 {
			t.Fatal("settings started a download")
		}
	}
	change(packageChoice{Source: "github", Version: "2.6.1"})
	if v.Following || v.Settings.Version != "v2.6.1" || v.Settings.Digest != v.KnownPins["v2.6.1"] {
		t.Fatal(v.Settings)
	}
	v = start("v2.7.0")
	if v.Settings.Version != "v2.6.1" || v.Following {
		t.Fatal("unexpected retargeting", v.Settings)
	}
	change(packageChoice{Source: "github", FollowPanel: true})
	if v.Settings.Version != "v2.7.0" || !v.Following || v.Settings.Digest != v.KnownPins["v2.7.0"] {
		t.Fatal(v.Settings)
	}
	v = start("v2.6.3")
	if v.Settings.Version != "v2.6.3" || !v.Following || v.Settings.Digest != "" {
		t.Fatal(v.Settings)
	}
	imp := packageRequest{Action: "import", Selection: distribution.Selection{Native: true, Architectures: []string{"amd64"}}, Review: v.Review, Files: []distribution.Upload{{Name: "bundle.zip", Size: 48}}}
	j, err := server.nodePackages.validateJob(&imp)
	if err != nil || j.Digest != v.KnownPins["v2.6.3"] {
		t.Fatal(j, err)
	}
	imp.Digest = strings.Repeat("c", 64)
	admin.call(t, "POST /node-packages/preview", packageBody(t, imp), 422)
	change(packageChoice{Source: "offline", FollowPanel: true})
	if !v.Settings.MirrorOnly || v.Settings.AllowOfficial || v.Settings.Digest != v.KnownPins["v2.6.3"] {
		t.Fatal(v.Settings)
	}
	v = start("v2.9999.9999")
	if !v.Following || !v.Settings.MirrorOnly || v.Settings.Digest != "" || v.Settings.Version != "v2.9999.9999" {
		t.Fatal(v.Settings)
	}
	imp.Review, imp.Digest = v.Review, ""
	admin.call(t, "POST /node-packages/preview", packageBody(t, imp), 422)
	imp.Digest = strings.Repeat("d", 64)
	if j, err := server.nodePackages.validateJob(&imp); err != nil || j.Digest != imp.Digest {
		t.Fatal(j, err)
	}
	for _, choice := range []packageChoice{{Source: "github", Version: "dev"}, {Source: "github", Version: "latest"}, {Source: "https://untrusted.example", FollowPanel: true}, {Source: "offline", Version: "v2.05.01"}} {
		admin.call(t, "POST /node-packages/settings", packageBody(t, map[string]any{"review": v.Review, "choice": choice}), 422)
	}
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	v = start("v2.6.3")
	admin.call(t, "POST /node-packages/settings", packageBody(t, map[string]any{"review": v.Review, "choice": packageChoice{Source: "github", FollowPanel: true}}), 422)
	if v.Capabilities["official"] || !server.packageView().Settings.MirrorOnly {
		t.Fatal("overrode the host policy")
	}
}
