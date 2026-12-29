package updatecenter

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Keep the supervisor's transition tests independent of Docker availability.
type stubRuntime struct {
	active artifact
	starts []string
	bad    string
	stale  bool
	exit   chan struct{}
}

func (p *stubRuntime) identity() string                          { return "test" }
func (p *stubRuntime) current(context.Context) (artifact, error) { return p.active, nil }
func (p *stubRuntime) start(_ context.Context, a artifact) error { p.active = a; return nil }
func (p *stubRuntime) stage(_ context.Context, v string) (artifact, error) {
	if v == "v2.8.8" {
		return artifact{}, errors.New("no release")
	}
	return artifact{v, v}, nil
}
func (p *stubRuntime) replace(ctx context.Context, a artifact) error {
	p.starts = append(p.starts, a.Version)
	if a.Version == p.bad {
		return errors.New("bad startup")
	}
	return p.start(ctx, a)
}
func (p *stubRuntime) check(_ context.Context, a artifact) error {
	if p.stale || p.active != a {
		return ErrStale
	}
	return nil
}
func (p *stubRuntime) exited() <-chan struct{} { return p.exit }
func (p *stubRuntime) close()                  {}
func testHost(t *testing.T) (*Host, *stubRuntime) {
	t.Helper()
	rt := &stubRuntime{active: artifact{"v2.1.0", "v2.1.0"}}
	dir := filepath.Join(t.TempDir(), "private")
	h := &Host{Bridge: t.TempDir(), StateDir: dir, Role: Controller, mode: Docker, platform: rt, clock: 5 * time.Millisecond, timeout: 2 * time.Second}
	return h, rt
}
func runTestHost(t *testing.T, h *Host) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.run(ctx) }()
	return func() {
		cancel()
		select {
		case e := <-done:
			if e != nil && !errors.Is(e, context.Canceled) {
				t.Errorf("supervisor: %v", e)
			}
		case <-time.After(time.Second * 5):
			t.Error("supervisor did not stop")
		}
	}
}
func hostStatus(t *testing.T, h *Host, match func(Status) bool) Status {
	t.Helper()
	until := time.Now().Add(6 * time.Second)
	var st Status
	for time.Now().Before(until) {
		var e error
		if st, e = Read(h.Bridge, h.Role); e == nil && st.Fresh(time.Now()) && match(st) {
			return st
		}
		time.Sleep(6 * time.Millisecond)
	}
	t.Fatalf("wait expired, phase %s, version %s, latest %+v", st.Phase, st.Version, st.History)
	return st
}
func testRequest(t *testing.T, h *Host, action, v string) string {
	t.Helper()
	st := hostStatus(t, h, func(s Status) bool { return s.Phase == Idle })
	id := rand.Text()
	if err := Submit(h.Bridge, h.Role, st.Version, action, v, id, st.Generation); err != nil {
		t.Fatal(err)
	}
	return id
}
func assertOutcome(t *testing.T, h *Host, id, status, current, prev string) Status {
	t.Helper()
	st := hostStatus(t, h, func(s Status) bool { return s.Phase == Idle && len(s.History) > 0 && s.History[0].ID == id })
	if st.History[0].Status != status || st.Version != current || st.Previous != prev {
		t.Fatal(st)
	}
	return st
}
func replyToHost(t *testing.T, h *Host, phase string, failure error) {
	t.Helper()
	st := hostStatus(t, h, func(s Status) bool { return s.Phase == phase })
	if !st.CanProve(h.Bridge, ServiceVersion(st)) || st.CanProve(h.Bridge, "v2.9999.9") {
		t.Fatal("challenge does not bind the program version")
	}
	if e := Acknowledge(h.Bridge, st, ServiceVersion(st), "controller-"+st.Task.ID+".db", failure); e != nil {
		t.Fatal(e)
	}
}

func TestHostLifecycle(t *testing.T) {
	h, rt := testHost(t)
	rt.bad = "v2.1.9"
	stop := runTestHost(t, h)
	defer stop()
	initial := hostStatus(t, h, func(s Status) bool { return s.Phase == Idle })
	if e := Submit(h.Bridge, Node, initial.Version, "upgrade", "v2.1.2", rand.Text(), ""); !errors.Is(e, ErrUnavailable) {
		t.Fatal("cross-role request accepted")
	}
	for _, v := range []string{"v2.1.0", "v2.0.0", "v2.01.2", "v2.2.0-rc.2", "v3.1.0", "latest", "dev"} {
		if e := Submit(h.Bridge, Controller, initial.Version, "upgrade", v, rand.Text(), ""); e == nil {
			t.Fatalf("invalid version accepted: %s", v)
		}
	}
	id := testRequest(t, h, "upgrade", "v2.8.8")
	assertOutcome(t, h, id, "failed", "v2.1.0", "")
	if e := Submit(h.Bridge, Controller, initial.Version, "upgrade", "v2.1.5", id, initial.Generation); e == nil {
		t.Fatal("stale command accepted")
	}
	id = testRequest(t, h, "upgrade", "v2.1.2")
	replyToHost(t, h, Prepare, errors.New("disk full"))
	assertOutcome(t, h, id, "failed", "v2.1.0", "")
	id = testRequest(t, h, "upgrade", "v2.1.2")
	replyToHost(t, h, Prepare, nil)
	replyToHost(t, h, Switch, nil)
	assertOutcome(t, h, id, "succeeded", "v2.1.2", "v2.1.0")
	id = testRequest(t, h, "upgrade", "v2.1.9")
	replyToHost(t, h, Prepare, nil)
	replyToHost(t, h, Recover, nil)
	assertOutcome(t, h, id, "reverted", "v2.1.2", "v2.1.0")
	id = testRequest(t, h, "rollback", "")
	replyToHost(t, h, Prepare, nil)
	replyToHost(t, h, Switch, nil)
	assertOutcome(t, h, id, "succeeded", "v2.1.0", "v2.1.2")
	// The journal is durable, not an in-memory promise or just a UI result.
	var j journal
	if readJSON(h.StateDir, "journal.json", &j) != nil || j.Pending != nil || j.Active.Version != "v2.1.0" || len(j.History) != 5 {
		t.Fatal(j)
	}
	if !slices.Equal(rt.starts, []string{"v2.1.2", "v2.1.9", "v2.1.2", "v2.1.0"}) {
		t.Fatal(rt.starts)
	}
}
func TestHostInterruptedSwitch(t *testing.T) {
	h, rt := testHost(t)
	stop := runTestHost(t, h)
	id := testRequest(t, h, "upgrade", "v2.1.8")
	replyToHost(t, h, Prepare, nil)
	hostStatus(t, h, func(s Status) bool { return s.Phase == Switch })
	stop()
	// Restart without any success receipt. Never infer success from a file.
	second := &Host{Bridge: h.Bridge, StateDir: h.StateDir, Role: h.Role, mode: h.mode, platform: rt, clock: h.clock, timeout: h.timeout}
	defer runTestHost(t, second)()
	replyToHost(t, second, Recover, nil)
	assertOutcome(t, second, id, "reverted", "v2.1.0", "")
}
func TestBridgeBoundaries(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(file, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if e := os.Symlink(file, filepath.Join(dir, proofFile)); e != nil {
		t.Fatal(e)
	}
	if e := readJSON(dir, proofFile, &proof{}); e == nil {
		t.Fatal("symlink accepted")
	}
	if e := writeJSON(dir, proofFile, proof{ID: rand.Text()}, 0644); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(file)
	if e != nil || string(raw) != "unchanged" {
		t.Fatal("file outside mailbox changed")
	}
	if err := os.WriteFile(filepath.Join(dir, requestFile), make([]byte, 65537), 0644); err != nil {
		t.Fatal(err)
	}
	if e := readJSON(dir, requestFile, &Request{}); e == nil {
		t.Fatal("oversized request")
	}
	if unlock, e := lockHost(filepath.Join(dir, "state")); e != nil {
		t.Fatal(e)
	} else {
		defer unlock()
		if cleanup, e := lockHost(filepath.Join(dir, "state")); e == nil {
			cleanup()
			t.Fatal("second authority")
		}
	}
}
