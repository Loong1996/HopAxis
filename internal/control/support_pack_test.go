package control

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSupportPackPrivacy(t *testing.T) {
	s, _ := fixture(t)
	now := time.Now()
	secret := "customer-ORDER-45678 203.0.113.22 Cookie: bearer-34567 -----BEGIN PRIVATE KEY-----"
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.SupportFeature, "native", secret}, Error: secret, MeterError: secret, Version: secret,
		Resources: &spec.Resources{SampledAt: now, Addresses: []string{"203.0.113.22"}, Public: []string{"203.0.113.22"}}}}
	b := &supportBatch{owner: "session", nodes: map[string]int{"a": 0}, keys: map[string]string{"a": "peer"}, details: map[string]supportDetail{}, data: supportView{ID: identity.Random(), Started: now.Unix(), Until: now.Unix() + 10, Expires: now.Unix() + 1800, Rows: []supportRow{{"a", "node-01", "waiting"}, {"b", "node-02", "waiting"}, {"c", "node-03", "requested"}}}}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[b.owner] = now.Add(time.Hour)
	s.support = b
	if e := s.db.Update(func(tx *sql.Tx) error {
		obj := probeRun{Summary: probeSummary{Steps: []probeStep{{Node: "a", Target: secret, Result: spec.ProbeResult{Error: secret, Output: secret, Status: "failed"}}}}}
		raw, e := json.Marshal(obj)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO observe_tasks VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET active=excluded.active,body=excluded.body", "qa", now.Unix(), 0, raw); e != nil {
			return e
		}
		if e = audit(tx, secret, "login", secret); e != nil {
			return e
		}
		b.head, e = s.supportHead(tx, now)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	var reply spec.Reply
	s.captureSupport(report, &reply, "peer", now)
	if reply.Support == nil || reply.Support.ID != b.data.ID {
		t.Fatal("not dispatched")
	}
	got := spec.SupportSnapshot(b.data.ID)
	got.Events = []spec.SupportEvent{{At: now.Unix(), Code: secret}}
	report.Support = &got
	s.captureSupport(report, &reply, "peer", now)
	if b.data.Rows[0].State != "failed" {
		t.Fatal("unknown log code accepted")
	}
	b.data.Rows[0].State = "requested"
	got.Events[0].Code = "apply"
	s.captureSupport(report, &reply, "peer", now)
	raw, e := b.zip(now.Add(11 * time.Second))
	if e != nil {
		t.Fatal(e)
	}
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil || len(z.File) != 2 {
		t.Fatal(e)
	}
	for _, f := range z.File {
		r, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		payload, e := io.ReadAll(r)
		r.Close()
		if e != nil {
			t.Fatal(e)
		}
		for _, sensitive := range []string{"customer-ORDER", "Cookie", "203.0.113.22", "bearer-", "PRIVATE KEY", b.data.ID, "peer"} {
			if strings.Contains(f.Name+string(payload), sensitive) {
				t.Fatal("private values reached ZIP", f.Name)
			}
		}
	}
	if states := b.head.States; states["node-01"] != "done" || states["node-02"] != "unresponsive" || states["node-03"] != "timeout" || b.head.Probes["failed"] != 1 {
		t.Fatal(states, b.head.Probes)
	}
}
