package updater

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestRejectUnsafeConfiguration(t *testing.T) {
	dir := fixture(t)
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_MIRRORS", mirror)
	t.Setenv("HOPAXIS_SUMS_SHA256", digest(sums(program)))
	for _, test := range []struct{ key, value string }{
		{"MIRROR_ONLY", "true"}, {"MIRRORS", ""}, {"MIRRORS", mirror + ",http://unsafe.invalid"},
		{"MIRRORS", "https://secret@mirror.example"}, {"MIRRORS", mirror + "?token=secret"},
		{"MIRRORS", mirror + "#secret"}, {"MIRRORS", mirror + "/%2e%2e"},
		{"MIRRORS", "https://mirror.example:99999"}, {"MIRRORS", "https:///empty"},
		{"MIRRORS", "https://github.com./download"}, {"MIRRORS", "https://ASSETS.githubusercontent.COM"},
		{"MIRRORS", "https://github。com"}, {"MIRRORS", mirror + ","},
		{"RELEASE_KEY", "invalid"}, {"RELEASE_KEY", "c2hvcnQ="},
		{"SUMS_SHA256", strings.Repeat("z", 64)}, {"SUMS_SHA256", "abcd"},
	} {
		t.Run(test.key, func(t *testing.T) {
			t.Setenv("HOPAXIS_"+test.key, test.value)
			d := downloads{}
			if err := fetchOnline(t.Context(), dir, version, asset, &d); err == nil || strings.Contains(err.Error(), "secret") || len(err.Error()) > 256 {
				t.Fatalf("unsafe configuration or error details: %v", err)
			}
			d.expect(t)
		})
	}
}

func TestRedirectPolicy(t *testing.T) {
	for _, test := range []struct {
		official bool
		location string
		allow    bool
	}{
		{false, "http://mirror.example/plain", false},
		{false, "https://github.com/upload", false},
		{false, "https://other.example/release", false},
		{false, "https://user@mirror.example/release", false},
		{false, "https://mirror.example:8443/new", false},
		{false, "https://mirror.example/new", true},
		{true, "https://mirror.example/index", false},
		{true, "http://objects.githubusercontent.com/plain", false},
		{true, "https://assets.githubusercontent.com.example/file", false},
		{true, "https://objects.githubusercontent.com/file", true},
	} {
		base := mirror
		if test.official {
			base = origin
		}
		request := base + "/" + version + "/" + asset
		d := downloads{redirects: map[string]string{request: test.location}, files: map[string]string{test.location: program}}
		data, err := remoteSource(&d, base, version, test.official).smallFile(t.Context(), asset, 1024)
		if test.allow {
			if err != nil || string(data) != program {
				t.Fatalf("redirect %s: %v", test.location, err)
			}
			d.expect(t, request, test.location)
		} else {
			if err == nil {
				t.Fatalf("allowed redirect to %s", test.location)
			}
			d.expect(t, request)
		}
	}
}

func TestOfflineAndManifestBounds(t *testing.T) {
	dir := fixture(t)
	local := t.TempDir()
	release := filepath.Join(local, version)
	if err := os.Mkdir(release, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_MIRRORS", "invalid")
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_SUMS_FILE", "not-used")
	put(t, filepath.Join(release, asset), program)
	path := filepath.Join(release, sumsName)
	target := filepath.Join(dir, "hopaxis-"+version)
	put(t, target, "keep")
	fetchOffline := func() error {
		return fetch(t.Context(), dir, local, version, asset, "bad-proxy")
	}
	for _, bad := range []string{
		"", sums("wrong"), sums(program) + digest(program) + "  " + asset,
		sums(program) + strings.Repeat(" ", 1<<20), strings.Repeat("x", 64) + " " + asset,
		digest(program) + "  " + asset + " extra", digest(program) + "  other",
	} {
		put(t, path, bad)
		if err := fetchOffline(); err == nil {
			t.Fatal("accepted invalid offline release")
		}
		checkFile(t, target, "keep")
	}
	put(t, path, digest(program)+"  "+asset+"\n")
	if err := fetchOffline(); err != nil {
		t.Fatal(err)
	}
	checkFile(t, target, program)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := fetchOffline(); err == nil || !strings.Contains(err.Error(), "SHA256SUMS") {
		t.Fatal("missing local file should not fall back", err)
	}
	items, err := os.ReadDir(dir)
	if err != nil || len(items) != 1 || items[0].Name() != filepath.Base(target) {
		t.Fatal("unexpected offline side effects", items, err)
	}
}

func TestUpdateProxy(t *testing.T) {
	for _, addr := range []string{"direct", "", "system", "https://proxy.example:1234", "socks5h://127.0.0.1:1234"} {
		tr, err := updateTransport(addr)
		if err != nil || (tr.Proxy == nil) != (addr == "direct") {
			t.Fatal(addr, err)
		}
		if strings.Contains(addr, "://") {
			u, err := tr.Proxy(nil)
			if err != nil || u.String() != addr {
				t.Fatal("wrong configured proxy", addr)
			}
		}
	}
	if _, err := updateTransport("http://invalid"); err == nil {
		t.Fatal("accepted invalid proxy")
	}
}

func TestUpdateVersionRestrictions(t *testing.T) {
	dir := fixture(t)
	local := t.TempDir()
	for _, v := range []string{"../v2.3.4", "v2.0.01", "v2.4.0-rc.1", "v3.0.0", "dev"} {
		if err := fetch(t.Context(), dir, local, v, asset, "direct"); err == nil || err.Error() != "无效版本" {
			t.Fatal("allowed invalid version", v, err)
		}
	}
	for _, v := range []string{version, "v2.3.3", "v3.0.0"} {
		err := Stage(t.Context(), dir, local, version, spec.Maintenance{Action: "upgrade", Version: v}, "direct")
		if err == nil || runtime.GOOS == "linux" && !strings.Contains(err.Error(), "更高") {
			t.Fatal("accepted invalid update", v, err)
		}
	}
	if err := Stage(t.Context(), dir, local, "dev", spec.Maintenance{Action: "upgrade", Version: version}, "direct"); err == nil {
		t.Fatal("allowed development upgrade")
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRetryDeadlineAndCancellation(t *testing.T) {
	dir := fixture(t)
	t.Setenv("HOPAXIS_MIRRORS", mirror+",https://backup.example")
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_SUMS_SHA256", digest(sums(program)))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var calls int
	tr := transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		end, ok := req.Context().Deadline()
		if !ok || calls == 1 && !end.Before(deadline) || calls == 2 && !end.Equal(deadline) {
			t.Fatalf("bad budget at attempt %d: %v, overall %v", calls, end, deadline)
		}
		return nil, errors.New("timeout with secret")
	})
	if err := fetchOnline(ctx, dir, version, asset, tr); err == nil || strings.Contains(err.Error(), "secret") || calls != 2 {
		t.Fatal("retry failure", err, calls)
	}
	cancel()
	if err := fetchOnline(ctx, dir, version, asset, tr); err == nil || calls != 2 {
		t.Fatal("continued after cancellation", err, calls)
	}
}

func TestSupervisorRestoresCurrentOnCandidateFailure(t *testing.T) {
	dir := fixture(t)
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_MIRRORS", mirror)
	t.Setenv("HOPAXIS_SUMS_SHA256", digest(sums(program)))
	d := downloads{files: map[string]string{prefix + sumsName: sums(program), prefix + asset: program}}
	// The fixture passes "version" but exits immediately when started as a Node.
	if err := fetchOnline(t.Context(), dir, version, asset, &d); err != nil {
		t.Fatal(err)
	}
	s := state{Current: "v2.3.3", Previous: "base", Candidate: version, ID: "try-upgrade"}
	previous := filepath.Join(dir, "hopaxis-"+s.Current)
	put(t, previous, "#!/bin/sh\n[ \"$HOPAXIS_MANAGED_CHILD\" = 1 ] && echo restored > \"$0.ready\"\n")
	if err := os.Chmod(previous, 0700); err != nil {
		t.Fatal(err)
	}
	if err := save(dir, s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := Supervise(ctx, dir, []string{"node"}); err != nil {
		t.Fatal(err)
	}
	checkFile(t, previous+".ready", "restored\n")
	if reason, ok := Outcome(dir, s.ID); !ok || !strings.Contains(reason, "撤回") {
		t.Fatal("missing failure receipt", reason)
	}
	if got, err := read(dir); err != nil || got.Current != s.Current || got.Previous != s.Previous || got.Candidate != "" {
		t.Fatalf("unsafe rollback state %+v: %v", got, err)
	}
}

func TestCacheCannotEscapeOrBlockUpgrade(t *testing.T) {
	dir := fixture(t)
	cache, outside := t.TempDir(), t.TempDir()
	t.Setenv("HOPAXIS_CACHE_DIR", cache)
	if err := os.Symlink(outside, filepath.Join(cache, version)); err != nil {
		t.Fatal(err)
	}
	d := downloads{files: map[string]string{github + sumsName: sums(program), github + asset: program}}
	if err := fetchOnline(t.Context(), dir, version, asset, &d); err != nil {
		t.Fatal(err)
	}
	d.expect(t, github+sumsName, github+asset)
	if files, err := os.ReadDir(outside); err != nil || len(files) != 0 {
		t.Fatalf("cache escaped its root: %v, %v", files, err)
	}
	checkFile(t, filepath.Join(dir, "hopaxis-"+version), program)
}
