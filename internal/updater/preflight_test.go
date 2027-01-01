package updater

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestLocalExecutionNeverRetriesAnotherSource(t *testing.T) {
	for _, tc := range []struct{ desc, data, reason string }{
		{"exit", "#!/bin/sh\necho v2.3.4\necho PRIVATE >&2\nexit 42\n", "退出码 42"},
		{"format", "invalid binary", "架构"},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			dir := fixture(t)
			raw := sums(tc.data)
			t.Setenv("HOPAXIS_SUMS_SHA256", digest(raw))
			var last spec.DownloadProgress
			d := Delivery{ID: "test", Progress: func(p spec.DownloadProgress) { last = p }, Panel: func(_ context.Context, name string) (PanelFile, error) {
				v := tc.data
				if name == sumsName {
					v = raw
				}
				return PanelFile{ReadCloser: io.NopCloser(strings.NewReader(v)), Size: int64(len(v))}, nil
			}}
			tr := downloads{}
			err := fetchOnline(WithDelivery(t.Context(), d), dir, version, asset, &tr)
			var l localFailure
			if !errors.As(err, &l) || !strings.Contains(err.Error(), tc.reason) || strings.Contains(err.Error(), "PRIVATE") || last.Phase != "failed" || last.Source != "panel" {
				t.Fatal(err, last)
			}
			tr.expect(t)
			if paths, _ := filepath.Glob(filepath.Join(dir, ".release-*")); len(paths) > 0 {
				t.Fatal(paths)
			}
		})
	}
}
func TestPreflightAndCandidateClassification(t *testing.T) {
	dir := fixture(t)
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if state, err := Preflight(dir); state != "ok" || err != nil {
		t.Fatal(state, err)
	}
	if e := os.Chmod(dir, 0777); e != nil {
		t.Fatal(e)
	}
	if _, err := Preflight(dir); !errors.Is(err, stagingDenied) {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "candidate")
	for _, sample := range []struct{ out, reason string }{{"v2.3.2", "实际 v2.3.2"}, {"PRIVATE", "没有输出有效"}, {"v2.3.4", ""}} {
		err := os.WriteFile(path, []byte("#!/bin/sh\necho "+sample.out+"\n"), 0700)
		if err != nil {
			t.Fatal(err)
		}
		err = verifyProgram(t.Context(), path, version)
		if sample.reason == "" && err != nil || sample.reason != "" && (err == nil || !strings.Contains(err.Error(), sample.reason) || strings.Contains(err.Error(), "PRIVATE")) {
			t.Fatal(err)
		}
	}
	cx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := verifyProgram(cx, path, version); e == nil || !strings.Contains(e.Error(), "取消") {
		t.Fatal(e)
	}
}

func TestPreparedSpaceReservesRollback(t *testing.T) {
	const mib = 1 << 20
	if got := spaceNeeded(40*mib, 40*mib, false); got != 128*mib {
		t.Fatal(got)
	}
	if got := spaceNeeded(40*mib, 60*mib, true); got != 108*mib {
		t.Fatal(got)
	}
	dir := fixture(t)
	if preparedRoom(dir, filepath.Join(dir, "absent"), true) {
		t.Fatal("missing file eligible for cache")
	}
}
