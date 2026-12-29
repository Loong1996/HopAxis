package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

const (
	nodeOld  = "v2.1.0"
	nodeNow  = "v2.2.0"
	nodeNext = "v2.3.0"
)

func writeNodeProgram(t *testing.T, path, data string) string {
	t.Helper()
	put(t, path, data)
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	return digest(data)
}

func nodeState(t *testing.T, dir string) state {
	t.Helper()
	s, err := read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func saveNodeState(t *testing.T, dir string, s state) {
	t.Helper()
	if err := save(dir, s); err != nil {
		t.Fatal(err)
	}
}

func localNodeRelease(t *testing.T, packages, v string) string {
	t.Helper()
	dir := filepath.Join(packages, v)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := "hopaxis-linux-" + runtime.GOARCH
	if runtime.GOARCH == "arm" {
		name += "v7"
	}
	data := "#!/bin/sh\n[ \"$1\" = version ] && echo " + v + "\n"
	put(t, filepath.Join(dir, name), data)
	put(t, filepath.Join(dir, sumsName), digest(data)+"  "+name+"\n")
	return data
}

func TestNodeRecordBoundaries(t *testing.T) {
	dir := fixture(t)
	path := filepath.Join(dir, "update.json")
	for _, record := range []string{
		`null`, `{}`, `{"Current":"v2.2.01"}`, `{"Current":"base","Candidate":"../evil"}`,
		`{"Current":"v2.3.0","Previous":"v2.3.0"}`, `{"Current":"base","Retired":"../../other"}`,
		`{"Current":"base","Format":42}`, `{"Current":"base"}` + strings.Repeat(" ", 64<<10),
	} {
		put(t, path, record)
		if _, err := read(dir); err == nil {
			t.Fatalf("accepted invalid record %.50s", record)
		}
	}
	other := filepath.Join(t.TempDir(), "manual")
	if err := os.Rename(path, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	if _, err := read(dir); err == nil {
		t.Fatal("followed linked update record")
	}
}

func TestNodeProgramPermissionsAndPins(t *testing.T) {
	p := programs{dir: fixture(t)}
	path := p.path(nodeNow)
	sum := writeNodeProgram(t, path, "#!/bin/sh\nexit 0\n")
	for _, m := range []os.FileMode{0600, 0611, 0712, 0720, 0777, 0700 | os.ModeSetuid, 0700 | os.ModeSetgid} {
		if err := os.Chmod(path, m); err != nil {
			t.Fatal(err)
		}
		if p.verify(nodeNow, sum) == nil {
			t.Errorf("accepted unsafe permission %v", m)
		}
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := p.verify(nodeNow, sum); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"", sum[1:], digest("different")} {
		if p.verify(nodeNow, wrong) == nil {
			t.Fatal("accepted missing or incorrect pin", wrong)
		}
	}
	if err := os.Symlink(path, p.path(nodeOld)); err != nil {
		t.Fatal(err)
	}
	if p.verify(nodeOld, sum) == nil {
		t.Fatal("accepted symlink to correct binary")
	}
}

func TestNodeCandidateFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		program string
		run     bool
	}{
		{"earlyExit", "#!/bin/sh\necho tried >> \"$2\"\nexit 1\n", true},
		{"restartBeforeReady", "#!/bin/sh\necho tried >> \"$2\"\nexit 85\n", true},
		{"missingRecord", "#!/bin/sh\necho tried >> \"$2\"\nrm \"${2%/*}/update.json\"\nexit 1\n", true},
		{"timeout", "#!/bin/sh\necho tried >> \"$2\"\nexec /bin/sleep 15\n", true},
		{"badFormat", "not a program", false},
		{"interrupted", "#!/bin/sh\necho unexpected > \"$2\"\n", false},
		{"changed", "#!/bin/sh\necho unexpected > \"$2\"\n", false},
		{"missingPin", "#!/bin/sh\necho unexpected > \"$2\"\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := programs{dir: fixture(t), base: filepath.Join(t.TempDir(), "supervisor")}
			starts := filepath.Join(p.dir, "starts")
			s := state{Format: 1, Current: nodeNow, Previous: nodeOld, Candidate: nodeNext, ID: tc.name}
			s.CurrentDigest = writeNodeProgram(t, p.path(nodeNow), "#!/bin/sh\necho restored >> \"$2\"\n")
			s.PreviousDigest = writeNodeProgram(t, p.path(nodeOld), "#!/bin/sh\nexit 2\n")
			s.CandidateDigest = writeNodeProgram(t, p.path(nodeNext), tc.program)
			switch tc.name {
			case "interrupted":
				s.Attempted = true
			case "changed":
				s.CandidateDigest = digest("original")
			case "missingPin":
				s.CandidateDigest = ""
			}
			saveNodeState(t, p.dir, s)
			// The child still has to be scheduled after Start returns. Give the
			// real shell time to write its marker under concurrent race builds,
			// while keeping its 15-second sleep beyond the test deadline.
			const candidateDeadline = 3 * time.Second
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			began := time.Now()
			if err := p.supervise(ctx, []string{"node", starts}, candidateDeadline); err != nil || ctx.Err() != nil {
				t.Fatal("supervisor did not recover", err, ctx.Err())
			}
			if tc.name == "timeout" && time.Since(began) < candidateDeadline {
				t.Fatal("fallback before the candidate deadline")
			}
			want := "restored\n"
			if tc.run {
				want = "tried\n" + want
			}
			checkFile(t, starts, want)
			got := nodeState(t, p.dir)
			if got.Candidate != "" || got.Attempted || got.Current != s.Current || got.Previous != s.Previous ||
				got.CurrentDigest != s.CurrentDigest || got.PreviousDigest != s.PreviousDigest {
				t.Fatalf("lost fallback: %+v", got)
			}
			if msg, ok := Outcome(p.dir, tc.name); !ok || !strings.Contains(msg, "撤回") {
				t.Fatal("missing withdrawal receipt", msg)
			}
			checkFile(t, p.path(nodeOld), "#!/bin/sh\nexit 2\n")
			if tc.name == "changed" || tc.name == "missingPin" {
				checkFile(t, p.path(nodeNext), tc.program)
			} else if _, err := os.Lstat(p.path(nodeNext)); !os.IsNotExist(err) {
				t.Fatal("unconfirmed managed copy not collected", err)
			}
		})
	}
}

func TestNodeReadyPinsAndRetention(t *testing.T) {
	t.Setenv("HOPAXIS_MANAGED_CHILD", "1")
	t.Setenv(supervisorEnv, "")
	p := programs{dir: fixture(t)}
	s := state{Format: 1, Current: nodeNow, Previous: nodeOld, Candidate: nodeNext, ID: "pending"}
	s.CurrentDigest = writeNodeProgram(t, p.path(nodeNow), "old")
	s.PreviousDigest = writeNodeProgram(t, p.path(nodeOld), "retired")
	s.CandidateDigest = writeNodeProgram(t, p.path(nodeNext), "new")
	writeNodeProgram(t, p.path("v2.0.0"), "manual")
	put(t, filepath.Join(p.dir, "node.db"), "untouched")
	saveNodeState(t, p.dir, s)
	for _, wrong := range []string{"", nodeNow, "dev"} {
		if ReadyVersion(p.dir, wrong) == nil || nodeState(t, p.dir) != s {
			t.Fatal("confirmed wrong release", wrong)
		}
	}
	for _, which := range []string{nodeNow, nodeNext} {
		put(t, p.path(which), "replaced")
		if ReadyVersion(p.dir, nodeNext) == nil || nodeState(t, p.dir) != s {
			t.Fatal("activated after replacement of", which)
		}
		put(t, p.path(nodeNow), "old")
		put(t, p.path(nodeNext), "new")
	}
	if err := ReadyVersion(p.dir, nodeNext); err != nil {
		t.Fatal(err)
	}
	got := nodeState(t, p.dir)
	if got.Current != nodeNext || got.CurrentDigest != digest("new") || got.Previous != nodeNow ||
		got.PreviousDigest != digest("old") || got.PriorID != s.ID || got.Attempted || got.Error != "" {
		t.Fatalf("unexpected commit %+v", got)
	}
	if _, err := os.Lstat(p.path(nodeOld)); !os.IsNotExist(err) {
		t.Fatal("old managed release left on disk", err)
	}
	// Replaying a committed deletion must spare a manual replacement.
	writeNodeProgram(t, p.path(nodeOld), "different")
	p.collect(got)
	checkFile(t, p.path(nodeOld), "different")
	checkFile(t, p.path("v2.0.0"), "manual")
	checkFile(t, filepath.Join(p.dir, "node.db"), "untouched")
}

func TestNodeStageFromV210(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("production update guard requires Linux")
	}
	t.Setenv("HOPAXIS_MANAGED_CHILD", "1")
	t.Setenv(supervisorEnv, "")
	p := programs{dir: fixture(t)}
	packages := t.TempDir()
	const legacy = `{"Current":"v2.2.0","Previous":"v2.3.0","Candidate":"","ID":"prior","PriorID":"prior","Error":""}`
	put(t, filepath.Join(p.dir, "update.json"), legacy)
	writeNodeProgram(t, p.path(nodeNow), "already downloaded")
	original := writeNodeProgram(t, p.path(nodeNext), "previous build")
	// Reapply the version we rolled back from. A fresh package with the
	// same release number MUST NOT replace the only known-good fallback.
	localNodeRelease(t, packages, nodeNext)
	stage := func(action, current, v string) error {
		return Stage(t.Context(), p.dir, packages, current, spec.Maintenance{ID: action + v, Action: action, Version: v}, "direct")
	}
	if err := stage("upgrade", nodeNow, nodeNext); err != nil {
		t.Fatal(err)
	}
	s := nodeState(t, p.dir)
	if s.Candidate != nodeNext || s.CandidateDigest != original || s.PreviousDigest != original ||
		s.CurrentDigest != digest("already downloaded") || s.Format != 1 {
		t.Fatal("lost original pins on migration", s)
	}
	checkFile(t, p.path(nodeNext), "previous build")
	if err := p.finish(s, "failed"); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.path(nodeNext), "previous build")
	put(t, p.path(nodeNext), "changed")
	if stage("upgrade", nodeNow, nodeNext) == nil || stage("rollback", nodeNow, "") == nil {
		t.Fatal("replaced a pinned release")
	}
	checkFile(t, p.path(nodeNext), "changed")
	put(t, p.path(nodeNext), "previous build")
	if err := stage("rollback", nodeNow, ""); err != nil {
		t.Fatal(err)
	}
	if err := ReadyVersion(p.dir, nodeNext); err != nil {
		t.Fatal(err)
	}
	const latest = "v2.4.0"
	data := localNodeRelease(t, packages, latest)
	// Simulate interruption after a download before the journal write.
	writeNodeProgram(t, p.path(latest), "manual")
	if stage("upgrade", nodeNext, latest) == nil {
		t.Fatal("overwrote a file not owned by the updater")
	}
	checkFile(t, p.path(latest), "manual")
	put(t, p.path(latest), data)
	if err := stage("upgrade", nodeNext, latest); err != nil {
		t.Fatal("could not adopt a verified pre-existing download", err)
	}
	if err := ReadyVersion(p.dir, latest); err != nil {
		t.Fatal(err)
	}
	s = nodeState(t, p.dir)
	if s.Previous != nodeNext || s.PreviousDigest != original || s.Current != latest || s.CurrentDigest != digest(data) {
		t.Fatal("invalid final release pair", s)
	}
	if _, err := os.Lstat(p.path(nodeNow)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("obsolete managed binary still on disk")
	}
}

func TestNodeReplacedBase(t *testing.T) {
	p := programs{dir: fixture(t), base: filepath.Join(t.TempDir(), "base")}
	starts := filepath.Join(p.dir, "starts")
	s := state{Format: 1, Current: nodeNow, Previous: baseProgram, BaseVersion: nodeOld, Candidate: baseProgram, ID: "rollback"}
	s.CurrentDigest = writeNodeProgram(t, p.path(nodeNow), "#!/bin/sh\necho kept > \"$2\"\n")
	s.PreviousDigest = writeNodeProgram(t, p.base, "original")
	s.CandidateDigest = s.PreviousDigest
	saveNodeState(t, p.dir, s)
	const manual = "#!/bin/sh\necho unexpected > \"$2\"\n"
	put(t, p.base, manual)
	if err := p.supervise(t.Context(), []string{"node", starts}, time.Second); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.base, manual)
	checkFile(t, starts, "kept\n")
	got := nodeState(t, p.dir)
	if got.PreviousDigest != digest("original") || got.Previous != baseProgram || got.Candidate != "" || got.Error == "" {
		t.Fatal("silently adopted a new base", got)
	}
	got.Current, got.CurrentDigest = baseProgram, s.PreviousDigest
	got.Previous, got.PreviousDigest = s.Current, s.CurrentDigest
	saveNodeState(t, p.dir, got)
	if err := p.supervise(t.Context(), []string{"node", starts}, time.Second); err == nil {
		t.Fatal("started a changed base")
	}
	checkFile(t, p.base, manual)
	checkFile(t, starts, "kept\n")
}

// Use a real child for the Linux executable identity checks. It is a test
// binary with no listeners or database. Its next target is an offline script
// that passes the version check but fails to start as a Node.
func TestNodeDownloadedChild(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("production update guard requires Linux")
	}
	if dir := os.Getenv("HOPAXIS_TEST_DOWNLOADED_DIR"); dir != "" && Managed() {
		s := nodeState(t, dir)
		if s.Candidate == "" {
			if msg, ok := Outcome(dir, "second"); !ok || msg == "" {
				t.Fatal("failed update not withdrawn", msg)
			}
			return
		}
		if s.Candidate != nodeNow || !s.Attempted {
			t.Fatal("candidate wasn't journaled before launch", s)
		}
		if err := ReadyVersion(dir, nodeNow); err != nil {
			t.Fatal(err)
		}
		if err := Stage(t.Context(), dir, filepath.Join(dir, "packages"), nodeNow,
			spec.Maintenance{ID: "second", Action: "upgrade", Version: nodeNext}, "direct"); err != nil {
			t.Fatal(err)
		}
		os.Exit(ExitCode())
	}
	p := programs{dir: fixture(t), base: filepath.Join(t.TempDir(), "base")}
	writeNodeProgram(t, p.base, "#!/bin/sh\nexit 1\n")
	localNodeRelease(t, filepath.Join(p.dir, "packages"), nodeNext)
	src, err := os.Open("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(p.path(nodeNow), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(dst, src)
	if err = errors.Join(err, dst.Close()); err != nil {
		t.Fatal(err)
	}
	// Start with the six fields produced by a v2.1.0 parent.
	put(t, filepath.Join(p.dir, "update.json"), fmt.Sprintf(`{"Current":"base","Previous":"","Candidate":%q,"ID":"first","PriorID":"","Error":""}`, nodeNow))
	t.Setenv("HOPAXIS_TEST_DOWNLOADED_DIR", p.dir)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := p.supervise(ctx, []string{"-test.run=^TestNodeDownloadedChild$"}, 5*time.Second); err != nil || ctx.Err() != nil {
		t.Fatal("real child restart failed", err, ctx.Err())
	}
	got := nodeState(t, p.dir)
	if got.Current != nodeNow || got.Previous != baseProgram || got.PreviousDigest != digest("#!/bin/sh\nexit 1\n") ||
		got.PriorID != "second" || got.Candidate != "" || got.Error == "" {
		t.Fatal("wrong version recovered", got)
	}
}

// A deliberately small, isolated tmpfs allows checking actual free space
// without filling a developer's disk. Only the offline package takes blocks.
func TestNodeLowSpace(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("HOPAXIS_TEST_RECOVERY_TMPFS") != "1" {
		t.Skip("requires a dedicated small Linux test tmpfs")
	}
	t.Setenv(supervisorEnv, "")
	p := programs{dir: fixture(t)}
	packages := t.TempDir()
	src := filepath.Join(packages, nodeNext)
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	name := "hopaxis-linux-" + runtime.GOARCH
	if runtime.GOARCH == "arm" {
		name += "v7"
	}
	data := "#!/bin/sh\necho " + nodeNext + "\nexit 0\n#" + strings.Repeat("x", 2<<20)
	put(t, filepath.Join(src, name), data)
	put(t, filepath.Join(src, sumsName), digest(data)+"  "+name+"\n")
	s := state{Current: nodeNow, Previous: nodeOld, Format: 1}
	s.PreviousDigest = writeNodeProgram(t, p.path(nodeOld), "previous")
	writeNodeProgram(t, p.path(nodeNow), "current")
	var fs unix.Statfs_t
	if err := unix.Statfs(p.dir, &fs); err != nil {
		t.Fatal(err)
	}
	free := int64(fs.Bavail) * int64(fs.Bsize)
	if free < 16<<20 || free > 120<<20 {
		t.Fatalf("unexpected test filesystem free space %d", free)
	}
	// Allow one MiB above the reserve before staging the two MiB release.
	if err := os.Truncate(p.path(nodeNow), free-(9<<20)); err != nil {
		t.Fatal(err)
	}
	var err error
	s.CurrentDigest, err = programDigest(p.path(nodeNow), false)
	if err != nil {
		t.Fatal(err)
	}
	saveNodeState(t, p.dir, s)
	if err := p.checkSpace(s.Current); err != nil {
		t.Fatal(err)
	}
	err = Stage(t.Context(), p.dir, packages, nodeNow, spec.Maintenance{ID: "next", Action: "upgrade", Version: nodeNext}, "direct")
	if err == nil || !strings.Contains(err.Error(), "空间不足") || nodeState(t, p.dir) != s {
		t.Fatal("failed to protect free space", err)
	}
	if _, err := os.Stat(p.path(nodeNext)); !os.IsNotExist(err) {
		t.Fatal("rejected download still consumes rollback space")
	}
	if err := p.verify(nodeNow, s.CurrentDigest); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.path(nodeOld), "previous")
}
