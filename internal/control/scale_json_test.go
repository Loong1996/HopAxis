package control

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestLargeStateJSON(t *testing.T) {
	rows := make([]spec.Usage, stateUsageThreshold+stateUsageChunk+1)
	for i := range rows {
		rows[i] = spec.Usage{Day: "2026-01-02", Role: "entry", NodeID: "node", ServiceID: "svc",
			ListenerID: "line <&>\n\"usage\":[]", RX: uint64(i), TX: 1 << 60, Incomplete: i%2 == 0}
	}
	admin := spec.State{Usage: rows, Controller: "https://admin.test", UpdateAvailable: "admin-only",
		Keys: []spec.APIKey{{ID: "admin-only"}}, History: []spec.History{{Actor: "管理", Changes: []string{`"usage":[]`}}}}
	reader := spec.State{Usage: rows[:stateUsageThreshold+1]}
	staff := staffStateResponse{State: spec.State{Usage: rows[:stateUsageThreshold+stateUsageChunk]},
		Staff: &staffProfile{Username: "analyst", Permissions: []string{"usage.read"}}, Operator: &staffOverview{}}
	for name, value := range map[string]any{"admin": admin, "read": reader, "staff": staff, "dashboard": dashboardResponse{State: admin, Refresh: dashboardCursor{Mode: "full", Token: "browser"}}} {
		t.Run(name, func(t *testing.T) {
			var want bytes.Buffer
			if err := json.NewEncoder(&want).Encode(value); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			write(w, value, nil)
			if w.Code != 200 || w.Header().Get("Content-Type") != "application/json; charset=utf-8" ||
				!bytes.Equal(w.Body.Bytes(), want.Bytes()) {
				t.Fatalf("state encoding differed: HTTP %d, got %d bytes, expected %d", w.Code, w.Body.Len(), want.Len())
			}
		})
	}
	for _, n := range []int{0, 1, stateUsageThreshold} {
		if writeLargeState(t.Context(), httptest.NewRecorder(), spec.State{Usage: rows[:n]}) {
			t.Fatal("small state did not use the ordinary encoder")
		}
	}
	w := httptest.NewRecorder()
	write(w, admin, problem(403, "forbidden"))
	if w.Code != 403 || w.Body.String() != "{\"error\":\"forbidden\"}\n" {
		t.Fatal("error response included state")
	}
}

type stoppedStateWriter struct {
	*httptest.ResponseRecorder
	writes int
	stop   func([]byte) (int, error)
}

func (w *stoppedStateWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.stop(p)
}

func TestLargeStateStopsOnWriteFailure(t *testing.T) {
	st := spec.State{Usage: make([]spec.Usage, stateUsageThreshold+1)}
	for _, err := range []error{io.ErrClosedPipe, nil} {
		w := &stoppedStateWriter{ResponseRecorder: httptest.NewRecorder(), stop: func(b []byte) (int, error) {
			return len(b) - 1, err
		}}
		if !writeLargeState(t.Context(), w, st) || w.writes != 1 {
			t.Fatalf("continued after incomplete write: %d writes, err=%v", w.writes, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	if !writeLargeState(ctx, w, st) || w.Body.Len() != 0 {
		t.Fatal("wrote a cancelled response")
	}
}

func scaleStateServer(t *testing.T) *Server {
	t.Helper()
	s := scaleServer(t)
	if _, err := s.db.Exec(`WITH RECURSIVE x(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM x WHERE i<?)
		INSERT INTO usage SELECT date('now'),'node','entry','svc',i,i,0,0 FROM x`, stateUsageThreshold+1); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLargeStateClientCancellation(t *testing.T) {
	s := scaleStateServer(t)
	token := identity.Random()
	s.sessions[identity.Hash(token)] = time.Now().Add(time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/v2/state", nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: token})
	w := &stoppedStateWriter{ResponseRecorder: httptest.NewRecorder(), stop: func(b []byte) (int, error) {
		if !s.mu.TryLock() {
			t.Fatal("state response held the writer lock")
		}
		s.mu.Unlock()
		if s.db.Stats().InUse != 0 {
			t.Fatal("state response held a database cursor")
		}
		cancel()
		if !bytes.HasSuffix(b, []byte(`"usage":[`)) {
			t.Fatal("unexpected first part of response")
		}
		return len(b), nil
	}}
	s.Handler().ServeHTTP(w, r)
	if w.writes != 1 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("response did not stop or lost its headers: writes=%d, headers=%v", w.writes, w.Header())
	}
}

func TestLargeStateRoleChanges(t *testing.T) {
	s := scaleStateServer(t)
	h := s.Handler()
	notice := "admin-only"
	s.updates.notice.Store(&notice)
	admin, reader, staff := identity.Random(), identity.Random(), "staff.analyst."+identity.Random()
	expires := time.Now().Add(time.Minute)
	s.sessions[identity.Hash(admin)] = expires
	s.sessions[staffSessionKey("analyst", staff)] = expires
	if _, err := s.db.Exec("INSERT INTO api_keys VALUES(?,?,?)", "test", identity.Hash(reader),
		[]byte(`{"id":"test","name":"admin-only","scope":"read"}`)); err != nil {
		t.Fatal(err)
	}
	check := func(cookie, key string, wantUsage, wantAdmin bool) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v2/state", nil)
		r.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := &scaleResponse{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(w, r)
		var got staffStateResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || (got.Staff != nil) != (cookie == staff) ||
			(got.UpdateAvailable == notice) != wantAdmin || (len(got.Keys) > 0) != wantAdmin ||
			(got.Fingerprint != "") != wantAdmin || (w.writes > 1) != wantUsage {
			t.Fatalf("wrong state view: HTTP %d, writes=%d", w.Code, w.writes)
		}
		if wantUsage && len(got.Usage) != stateUsageThreshold+1 || !wantUsage && got.Usage != nil {
			t.Fatalf("wrong usage projection: got %d rows", len(got.Usage))
		}
	}
	check(admin, "", true, true)
	check(admin, reader, true, false)
	u := staffProfile{Username: "analyst", Role: "custom", Version: 1, Permissions: []string{"usage.read"}}
	for _, allowed := range []bool{true, false} {
		if !allowed {
			u.Permissions = nil
			u.Version++
		}
		if err := persist.Save(s.db, staffKey, map[string]staffAccount{u.Username: {Profile: u, Hash: s.auth.PasswordHash}}); err != nil {
			t.Fatal(err)
		}
		check(staff, "", allowed, false)
	}
}
