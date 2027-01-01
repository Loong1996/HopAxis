package node

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func auditTestNode(t *testing.T, h http.HandlerFunc) *Node {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	m, e := driver.New(driver.Options{})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = m.Close() })
	n := &Node{driver: m, client: s.Client(), features: []string{spec.AuditFeature, spec.AuditCollect, spec.AuditWireFeature}}
	n.o.ID = "sample"
	n.o.Controller = s.URL
	n.o.Driver.DataDir = t.TempDir()
	n.auth.Pair.Key = "test-key"
	t.Cleanup(func() { n.features = nil; n.auditLink(nil) })
	return n
}

func readUpload(t *testing.T, r *http.Request) spec.AuditUpload {
	t.Helper()
	var b spec.AuditUpload
	raw, e := io.ReadAll(r.Body)
	if e == nil {
		if r.Header.Get("Content-Type") == spec.AuditBinaryType {
			b, e = spec.DecodeAuditUpload(raw)
		} else {
			e = json.Unmarshal(raw, &b)
		}
	}
	if e != nil {
		t.Error(e)
	}
	return b
}

func TestAuditStopFlushesTail(t *testing.T) {
	for _, local := range []bool{false, true} {
		name := "stop"
		if local {
			name = "switch-to-local"
		}
		t.Run(name, func(t *testing.T) {
			up := make(chan spec.AuditUpload, 6)
			n := auditTestNode(t, func(w http.ResponseWriter, r *http.Request) {
				b := readUpload(t, r)
				if b.Batch != "" {
					up <- b
				}
				_ = json.NewEncoder(w).Encode(spec.AuditAck{Enabled: true, Received: b.Batch})
			})
			n.auditLink(&spec.AuditLease{Months: 6})
			n.recorder.submit(spec.ConnectionEvent{Session: "last-central", At: time.Now().UnixMilli()})
			if local {
				n.auditLink(&spec.AuditLease{Months: 6, Local: true})
			} else {
				n.features = []string{spec.AuditFeature, spec.AuditWireFeature}
				n.auditLink(nil)
			}
			select {
			case b := <-up:
				if len(b.Events) != 1 || b.Events[0].Session != "last-central" {
					t.Fatalf("wrong tail batch %#v", b)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("in-memory tail was never uploaded")
			}
		})
	}
}

func TestAuditLocalMutationRetry(t *testing.T) {
	var calls atomic.Int32
	replies := make(chan bool, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reply struct{ Failed bool }
		if e := json.NewDecoder(r.Body).Decode(&reply); e != nil {
			t.Error(e)
		}
		replies <- reply.Failed
		if calls.Add(1)%2 != 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer s.Close()
	dir := filepath.Join(t.TempDir(), "archive")
	open := func() *auditQueue {
		a, e := evidence.Open(dir, "key")
		if e != nil {
			t.Fatal(e)
		}
		return &auditQueue{node: "sample", local: a}
	}
	q := open()
	defer func() { q.local.Close() }()
	at := time.Now().UnixMilli()
	if e := q.writeLocal(spec.AuditUpload{Batch: "one", Events: []spec.ConnectionEvent{{Session: "sample", Start: at, At: at}}}); e != nil {
		t.Fatal(e)
	}
	link := &auditLink{addr: s.URL, client: s.Client()}
	for _, action := range []string{"hold", "release"} {
		job := &spec.AuditRead{ID: "test-" + action, Action: action, IDs: []int64{1}, Ref: "sample-case", Deadline: at + 15000}
		if q.queryLocal(context.Background(), link, job) == nil {
			t.Fatal("unexpected delivery success")
		}
		if failed := <-replies; failed {
			t.Fatal(action, "first attempt failed")
		}
		if e := q.local.Close(); e != nil {
			t.Fatal(e)
		}
		q = open()
		if e := q.queryLocal(context.Background(), link, job); e != nil {
			t.Fatal(e)
		}
		if failed := <-replies; failed {
			t.Fatal(action, "retry attempted to execute the same mutation again")
		}
	}
}

func TestAuditRestartDrainsCentralWhileLocal(t *testing.T) {
	sent := make(chan spec.AuditUpload, 4)
	n := auditTestNode(t, func(w http.ResponseWriter, r *http.Request) {
		b := readUpload(t, r)
		if b.Batch != "" {
			sent <- b
		}
		_ = json.NewEncoder(w).Encode(spec.AuditAck{Enabled: b.Local, Received: b.Batch})
	})
	old := &auditQueue{}
	if e := old.start(n.o.Driver.DataDir, n.auth.Pair.Key, n.driver); e != nil {
		t.Fatal(e)
	}
	old.submit(spec.ConnectionEvent{Session: "previous-policy"})
	old.close()
	n.auditPending = true
	lease := &spec.AuditLease{Months: 6, Local: true}
	n.auditLink(lease)
	if n.localRecorder == nil {
		t.Fatal("local mode unavailable")
	}
	at := time.Now().UnixMilli()
	n.localRecorder.submit(spec.ConnectionEvent{Session: "local-only", Start: at, At: at})
	select {
	case b := <-sent:
		if len(b.Events) != 1 || b.Events[0].Session != "previous-policy" {
			t.Fatal("wrong batch", b)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old backlog did not drain")
	}
	end := time.Now().Add(2 * time.Second)
	for time.Now().Before(end) {
		n.auditLink(lease)
		if n.recorder == nil && n.localRecorder.buffered.Load() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n.recorder != nil || n.auditPending {
		t.Fatal("completed central worker left running")
	}
	found, e := n.localRecorder.local.Search(evidence.Filter{From: at - 10, Until: at + 100}, 5)
	if e != nil || len(found) != 1 || found[0].Event.Session != "local-only" {
		t.Fatal("local record missing", e, found)
	}
	if len(sent) > 0 {
		t.Fatal("local records uploaded during drain")
	}
}

func TestAuditCloseWithBlockedUpload(t *testing.T) {
	connected := make(chan struct{}, 1)
	release := make(chan struct{})
	n := auditTestNode(t, func(w http.ResponseWriter, r *http.Request) {
		b := readUpload(t, r)
		if b.Batch != "" {
			connected <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}
		_ = json.NewEncoder(w).Encode(spec.AuditAck{Enabled: true, Received: b.Batch})
	})
	// A regression must fail within a bounded interval instead of
	// blocking the cleanup path on a deliberately silent peer.
	timer := time.AfterFunc(4*time.Second, func() { close(release) })
	defer func() {
		if timer.Stop() {
			close(release)
		}
	}()
	n.auditLink(&spec.AuditLease{Months: 6})
	for range 256 {
		n.recorder.submit(spec.ConnectionEvent{Session: "central"})
	}
	select {
	case <-connected:
	case <-time.After(3 * time.Second):
		t.Fatal("uploader not started")
	}
	start := time.Now()
	n.auditLink(&spec.AuditLease{Months: 6, Local: true})
	if time.Since(start) > time.Second || n.localRecorder == nil {
		t.Fatal("switchover blocked on upload")
	}
	n.features = nil
	closed := make(chan struct{})
	go func() { n.auditLink(nil); close(closed) }()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		if timer.Stop() {
			close(release)
		}
		<-closed
		t.Fatal("uninstall failed to cancel network wait")
	}
	if !n.auditPending {
		t.Fatal("unacknowledged records lost on uninstall")
	}
}

func TestAuditThrottleCancellation(t *testing.T) {
	q := &auditQueue{nextSend: time.Now().Add(time.Hour)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- q.throttle(ctx, &auditLink{lease: spec.AuditLease{LimitKbps: 1}}, 100) }()
	cancel()
	select {
	case e := <-done:
		if e != context.Canceled {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("throttled upload did not cancel")
	}
}

func TestAuditLostReadAndPurgeResponses(t *testing.T) {
	dir := t.TempDir()
	a, e := evidence.Open(dir, "test-key")
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	q := auditQueue{node: "fixture", local: a}
	at := time.Now().UnixMilli()
	push := func(id string) {
		if err := q.writeLocal(spec.AuditUpload{Batch: id, Events: []spec.ConnectionEvent{{Session: id, At: at, Start: at}}}); err != nil {
			t.Fatal(err)
		}
	}
	link := &auditLink{}
	filter, _ := json.Marshal(evidence.Filter{Node: q.node, From: at - 1, Until: at + 100})
	read := &spec.AuditRead{Action: "export", Filter: filter, Deadline: at + 16000, ID: "search-1"}
	push("one")
	first, e := q.localReply(link, read)
	if e != nil {
		t.Fatal(e)
	}
	push("two")
	second, e := q.localReply(link, read)
	if e != nil || !bytes.Equal(first, second) {
		t.Fatal("retried export changed after new writes", e)
	}
	purge := &spec.AuditRead{Action: "purge", Deadline: at + 16000, Ref: "DELETE", ID: "purge-1"}
	if _, e = q.localReply(link, purge); e != nil {
		t.Fatal(e)
	}
	s, e := a.Summary()
	if e != nil || s.Total != 0 {
		t.Fatal("first purge", s, e)
	}
	push("subsequent")
	q.reply = nil // Reopen/reconnect leaves only the durable mutation result.
	if _, e = q.localReply(link, purge); e != nil {
		t.Fatal(e)
	}
	s, e = a.Summary()
	if e != nil || s.Total != 1 {
		t.Fatal("a duplicate purge removed newer records", s, e)
	}
}
