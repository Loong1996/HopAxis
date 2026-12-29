package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestHandoffDrainsWritesAndRejectsSecondReceiver(t *testing.T) {
	s, _ := fixture(t)
	web := testConsole(t, s)
	web.call(t, "POST /handoff", "{}", 403)
	admin := web.login(t)
	// A stale request must not retire an otherwise healthy controller.
	admin.call(t, "POST /handoff", fmt.Sprintf(`{"retire":true,"revision":0,"fingerprint":"%s","passphrase":"test-only-secret-98765"}`, s.Fingerprint()), 409)
	admin.call(t, "GET /state", "", 200)
	queued := make(chan struct{})
	done := make(chan struct{})
	handler := s.withHandoff(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(queued)
		<-done
		if e := audit(s.db, "test", "already-running", "completed"); e != nil {
			t.Error(e)
		}
	}))
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/write", nil))
	}()
	<-queued
	v := int64(1)
	pass := "test-only-receiver-password"
	in, e := json.Marshal(HandoffRequest{Retire: true, Fingerprint: s.Fingerprint(), Revision: &v, Passphrase: pass})
	if e != nil {
		t.Fatal(e)
	}
	results := make(chan int, 2)
	for range 2 {
		go func() {
			request := httptest.NewRequest("POST", "/api/v2/handoff", bytes.NewReader(in))
			request.Header.Set("Content-Type", "application/json")
			request.AddCookie(admin.cookie)
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, request)
			results <- out.Code
		}()
	}
	close(done)
	<-finished
	a, b := <-results, <-results
	if min(a, b) != 200 || max(a, b) != 409 {
		t.Fatal(a, b)
	}
	d := s.options.DataDir
	if checkHandoff(d) == nil {
		t.Fatal("source restart not blocked")
	}
	enc := filepath.Join(d, retiredDir, "controller.db.age")
	dest := t.TempDir()
	if err := RestoreProtected(enc, dest, pass); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(Options{DataDir: dest})
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var count int
	if err := restored.db.QueryRow("SELECT count(*) FROM events WHERE action='already-running'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if restored.Fingerprint() != s.Fingerprint() {
		t.Fatal("lost controller identity")
	}
	admin.call(t, "GET /state", "", 503)
}
func TestHandoffMalformedMarkerBlocksOpen(t *testing.T) {
	d := t.TempDir()
	if e := os.WriteFile(filepath.Join(d, retiredDir), nil, 0600); e != nil {
		t.Fatal(e)
	}
	if s, err := Open(Options{DataDir: d, Password: "test-only-password"}); err == nil {
		s.Close()
		t.Fatal("invalid marker ignored")
	}
}
