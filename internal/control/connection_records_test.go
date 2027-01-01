package control

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestConnectionAuditScope(t *testing.T) {
	s, _ := fixture(t)
	now := time.Now().UnixMilli()
	if s.records.permitted("a") || s.records.archive != nil {
		t.Fatal("audit must start disabled")
	}
	guest := testConsole(t, s)
	guest.call(t, "GET /security/records", "", 401)
	guest.call(t, "GET /security/channels", "", 401)
	req := httptest.NewRequest("POST", "https://localhost"+spec.AuditPath, nil)
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != 403 {
		t.Fatal(res.Code)
	}
	p := &recordPolicy{Enabled: true, Months: 6, Version: 1, Nodes: []string{"a"}, Began: now - 500}
	s.records.policy.Store(p)
	if !s.records.permitted("a") || s.records.permitted("ix") {
		t.Fatal("incorrect scope")
	}
	upload := spec.AuditUpload{Batch: "fixture-batch", Events: []spec.ConnectionEvent{{Session: "sample-0001", Phase: "open", Listener: "x", Protocol: "tcp", Revision: 1, Peer: "10.1.0.2:34567", Local: "10.1.0.1:5001", Start: now, At: now}}}
	for range 2 {
		ack, e := s.receiveRecords("ix", upload)
		if e != nil || ack.Enabled {
			t.Fatal(ack, e)
		}
	}
	a, e := s.archiveDB()
	if e != nil {
		t.Fatal(e)
	}
	summary, e := a.Summary()
	if e != nil || summary.Gaps != 1 || summary.Total != 1 {
		t.Fatal(summary, e)
	}
	raw, e := a.Search(evidence.Filter{From: now - 1, Until: now + 5000, IP: "10.1.0.2"}, 2)
	if e != nil || len(raw) != 0 {
		t.Fatal(raw, e)
	}
}
func TestConnectionAuditTime(t *testing.T) {
	d := time.Date(2027, 8, 31, 18, 23, 47, 0, time.UTC)
	if got := time.UnixMilli(recordCutoff(d, 6)).UTC().Format(time.RFC3339); got != "2027-02-28T18:23:47Z" {
		t.Fatal(got)
	}
}
