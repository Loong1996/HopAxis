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
	pin := strings.Repeat("a", 64)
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
