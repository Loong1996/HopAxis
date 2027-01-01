package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestConnectionAuditDurableRetry(t *testing.T) {
	dir := t.TempDir()
	m, err := driver.New(driver.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	old := &auditQueue{}
	if e := old.start(dir, "key", m); e != nil {
		t.Fatal(e)
	}
	old.submit(spec.ConnectionEvent{Session: "fixture"})
	old.close()
	var sent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b spec.AuditUpload
		if e := json.NewDecoder(r.Body).Decode(&b); e != nil || len(b.Events) != 1 || b.Events[0].Session != "fixture" {
			t.Error(b, e)
			w.WriteHeader(500)
			return
		}
		if sent == "" {
			sent = b.Batch
			w.WriteHeader(503)
			return
		}
		if b.Batch != sent {
			t.Error("batch ID changed")
		}
		json.NewEncoder(w).Encode(spec.AuditAck{Received: b.Batch})
	}))
	defer server.Close()
	q := &auditQueue{}
	if e := q.start(dir, "key", m); e != nil {
		t.Fatal(e)
	}
	defer q.close()
	l := &auditLink{client: server.Client(), addr: server.URL}
	if q.queued.Load() != 1 || q.post(context.Background(), l) == nil || q.queued.Load() != 1 {
		t.Fatal("retry lost")
	}
	if e := q.post(t.Context(), l); e != nil || q.queued.Load() != 0 {
		t.Fatal(e)
	}
}
