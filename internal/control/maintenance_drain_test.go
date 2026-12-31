package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Model a DNS task that reaches its final read just as a writer enters.
// TryRLock is bounded so a regression reports a failure instead of hanging
// the test suite. An actual accessBatch and monitorForward follow the probe.
func pendingMaintenanceReader(t *testing.T, s *Server, update bool, after func()) {
	t.Helper()
	ctx := s.remote.context
	s.workers.Go(func() {
		<-ctx.Done()
		end := time.Now().Add(2 * time.Second)
		for !s.handoff.gate.TryRLock() {
			if time.Now().After(end) {
				t.Error("maintenance waits for a reader while holding the writer gate")
				return
			}
			time.Sleep(time.Millisecond)
		}
		blocked := s.updates.draining || s.handoff.stopped
		s.handoff.gate.RUnlock()
		if !blocked {
			t.Error("workers drained without a write fence")
			return
		}
		if s.accessBatch(ctx, time.Now()) {
			t.Error("DNS refreshed during maintenance")
		}
		if err := s.monitorForward(time.Now()); err != nil {
			t.Error(err)
		}
		h := s.withHandoff(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
		check := func(method, path string, want int) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if w.Code != want {
				t.Errorf("%s %s: got %d, want %d", method, path, w.Code, want)
			}
		}
		check("POST", "/api/v2/plans", 503)
		check("POST", "/api/v2/node/exchange", 503)
		if update {
			check("GET", "/healthz", 204)
			check("GET", "/api/v2/updates", 204)
		} else {
			check("GET", "/healthz", 503)
		}
		if after != nil {
			after()
		}
	})
}

func TestUpdateDrainPermitsFinalReader(t *testing.T) {
	s, _, admin, h := updateFixture(t)
	h = recoveryPrepare(t, s, admin, h, previewUpgrade(t, admin).Ticket)
	pendingMaintenanceReader(t, s, true, nil)
	name, e := s.prepareRestart(t.Context(), h)
	if e != nil || name == "" || !s.updates.draining {
		t.Fatal("missing backup or update fence", e)
	}
}

func TestUpdateDrainRevalidatesApproval(t *testing.T) {
	s, _, admin, h := updateFixture(t)
	h = recoveryPrepare(t, s, admin, h, previewUpgrade(t, admin).Ticket)
	changed := h
	changed.Challenge = identity.Random()
	// The worker marks completion only after publishing a different
	// supervisor challenge. No backup should consume the old file name.
	next := []byte(requestJSON(t, changed))
	pendingMaintenanceReader(t, s, true, func() {
		if e := os.WriteFile(filepath.Join(s.options.UpdateBridge, "status.json"), next, 0600); e != nil {
			t.Error(e)
		}
	})
	name, e := s.prepareRestart(context.Background(), h)
	if e == nil || name != "" || s.updates.draining || s.remote.context.Err() != nil {
		t.Fatal("stale approval not aborted cleanly", e)
	}
	if _, e := os.Stat(filepath.Join(s.options.DataDir, "update-backups")); !os.IsNotExist(e) {
		t.Fatal("stale task created a backup")
	}
	admin.call(t, "GET /state", "", 200)
}

func TestHandoffDrainPermitsFinalReader(t *testing.T) {
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	v := int64(1)
	req := HandoffRequest{Retire: true, Revision: &v, Fingerprint: s.Fingerprint(), Passphrase: "test-only-receiver-password"}
	pendingMaintenanceReader(t, s, false, nil)
	admin.call(t, "POST /handoff", requestJSON(t, req), 200)
	admin.call(t, "GET /state", "", 503)
}
