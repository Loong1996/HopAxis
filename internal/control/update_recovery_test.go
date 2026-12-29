package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// Mirror the actual queued request so the preparation checks see exactly the
// session-approved version, action and host generation.
func recoveryPrepare(t *testing.T, s *Server, c webClient, h updatecenter.Status, ticket string) updatecenter.Status {
	t.Helper()
	c.call(t, "POST /updates/apply", requestJSON(t, map[string]any{
		"ticket": ticket, "password": "testing-credential-2026", "confirm": true,
	}), 200)
	raw, err := os.ReadFile(filepath.Join(s.options.UpdateBridge, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &h.Task); err != nil || h.Task == nil || h.Task.ID != ticket {
		t.Fatal("missing approved request", err)
	}
	h.Phase, h.Challenge, h.Updated = updatecenter.Prepare, identity.Random(), time.Now().UTC()
	setTestHost(t, s, h, h.Updated)
	return h
}

func TestUpdateRecoveryRechecksMaintenance(t *testing.T) {
	s, _, admin, h := updateFixture(t)
	expired := previewUpgrade(t, admin)
	h.Generation = identity.Random()
	setTestHost(t, s, h, time.Now())
	admin.call(t, "POST /updates/apply", requestJSON(t, map[string]any{
		"ticket": expired.Ticket, "password": "testing-credential-2026", "confirm": true,
	}), 409)
	if _, err := os.Stat(filepath.Join(s.options.UpdateBridge, "request.json")); !os.IsNotExist(err) {
		t.Fatal("obsolete host generation queued a request")
	}
	h = recoveryPrepare(t, s, admin, h, previewUpgrade(t, admin).Ticket)
	// Maintenance may start while the host retrieves the package.
	now := time.Now()
	if _, err := s.db.Exec("INSERT INTO maintenance(id,node,action,version,created,expires,status,request) VALUES(?,?,?,?,?,?,'pending',?)",
		"pending01", "edge", "upgrade", "v2.3.0", now.Unix(), now.Add(time.Minute).Unix(), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if name, err := s.prepareRestart(t.Context(), h); err == nil || name != "" || s.updates.draining {
		t.Fatal("pending maintenance should abort the switch and resume workers", err)
	}
	if _, err := os.Stat(filepath.Join(s.options.DataDir, "update-backups")); !os.IsNotExist(err) {
		t.Fatal("snapshot created during node maintenance")
	}
	admin.call(t, "GET /state", "", 200)
	admin.call(t, "POST /updates/settings", `{"automatic":false,"revision":1}`, 200)
}

func TestUpdateRecoveryResumesWithoutRestoringSnapshot(t *testing.T) {
	s, _, admin, h := updateFixture(t)
	raw, _ := admin.call(t, "POST /updates/preview", `{"action":"rollback","version":"v2.1.0","current":"v2.2.0","revision":0}`, 200)
	var plan updateIntent
	if err := json.Unmarshal(raw, &plan); err != nil || plan.Action != "rollback" || plan.Target != h.Previous {
		t.Fatal("invalid rollback preview", err)
	}
	h = recoveryPrepare(t, s, admin, h, plan.Ticket)
	name, err := s.prepareRestart(t.Context(), h)
	if err != nil || name != "controller-"+plan.Ticket+".db" {
		t.Fatalf("rollback snapshot %q: %v", name, err)
	}
	admin.call(t, "POST /updates/settings", `{"automatic":false,"revision":1}`, 503)

	// A failed replacement can leave the original controller running.
	// Its watcher must release the write fence and wait for real readiness.
	h.Phase, h.Challenge, h.Updated = updatecenter.Recover, identity.Random(), time.Now().UTC()
	setTestHost(t, s, h, h.Updated)
	ctx, cancel := context.WithCancel(t.Context())
	probed, done := make(chan struct{}, 1), make(chan struct{})
	var healthy atomic.Bool
	go func() {
		defer close(done)
		s.WatchUpdates(ctx, func() bool {
			ok := healthy.Load()
			select {
			case probed <- struct{}{}:
			default:
			}
			return ok
		})
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-probed:
	case <-time.After(5 * time.Second):
		t.Fatal("missing recovery health probe")
	}
	if !h.CanProve(s.options.UpdateBridge, h.Version) {
		t.Fatal("recovery acknowledged before healthy")
	}
	healthy.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for h.CanProve(s.options.UpdateBridge, h.Version) {
		if time.Now().After(deadline) {
			t.Fatal("healthy controller did not confirm recovery")
		}
		time.Sleep(20 * time.Millisecond)
	}
	admin.call(t, "POST /updates/settings", `{"automatic":false,"revision":1}`, 200)
	admin.call(t, "GET /state", "", 200)
	snapshot, err := sql.Open("sqlite", filepath.Join(s.options.DataDir, "update-backups", name)+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	for db, want := range map[persist.DB]int64{snapshot: 1, s.db: 2} {
		settings, err := loadUpdateSettings(db)
		if err != nil || settings.Revision != want {
			t.Fatalf("settings revision = %d, want %d: %v", settings.Revision, want, err)
		}
		var auth credentials
		if err := persist.Load(db, "auth", &auth); err != nil || auth.Server != s.auth.Server || auth.Root != s.auth.Root {
			t.Fatal("controller identity changed", err)
		}
	}
}
