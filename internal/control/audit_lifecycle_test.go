package control

import (
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAuditPluginLifecycle(t *testing.T) {
	s, _ := fixture(t)
	base := testConsole(t, s)
	admin := base.login(t)
	const path = "POST /security/records"
	change := func(action string, p recordPolicy) recordPolicy {
		q := recordCommand{lifecycleApproval: lifecycleApproval{Confirm: true, Password: "testing-credential-2026"}, Action: action, Policy: p, Reason: "test policy", Ref: "DELETE"}
		b, _ := json.Marshal(q)
		raw, _ := admin.call(t, path, string(b), 200)
		var next recordPolicy
		if err := json.Unmarshal(raw, &next); err != nil {
			t.Fatal(err)
		}
		return next
	}
	p := s.records.policy.Load()
	if p.Installed || p.Enabled || s.records.archive != nil {
		t.Fatal("initially active")
	}
	base.call(t, path, "{}", 401)
	initial := change("install", *p)
	if !initial.Installed || initial.Enabled {
		t.Fatal("install enabled capture")
	}
	initial.Enabled = true
	initial.Nodes = []string{"a", "ix"}
	initial.Local = []string{"ix"}
	active := change("policy", initial)
	var reply spec.Reply
	s.sendAuditPolicy(&reply, "ix", []string{spec.AuditFeature})
	if reply.Audit != nil || len(reply.Features) > 0 {
		t.Fatal("old node cannot satisfy local-only lease")
	}
	s.sendAuditPolicy(&reply, "ix", []string{spec.AuditFeature, spec.AuditWireFeature})
	if reply.Audit == nil || !reply.Audit.Local {
		t.Fatal("missing local mode")
	}
	now := time.Now().UnixMilli()
	batch := spec.AuditUpload{Batch: "old-test-batch", Stream: "sample", First: 1, Events: []spec.ConnectionEvent{{Session: "abcdefgh", Phase: "open", Listener: "x", Protocol: "tcp", Peer: "127.0.0.1:1000", Local: "127.0.0.1:3000", Start: now, At: now, Revision: 1}}}
	if _, e := s.receiveRecords("a", batch); e != nil {
		t.Fatal(e)
	}
	// Capture must be revocable even when the archive cannot be opened.
	svc := &s.records
	svc.store.Lock()
	svc.closing = true
	svc.store.Unlock()
	active.Enabled = false
	stopped := change("policy", active)
	svc.store.Lock()
	svc.closing = false
	svc.store.Unlock()
	if s.records.permitted("a") {
		t.Fatal("lease not revoked")
	}
	admin = base.login(t)
	purged := change("purge", stopped)
	if purged.PurgedThrough < now {
		t.Fatal("purge boundary")
	}
	batch.Batch = "late-test-batch"
	if _, e := s.receiveRecords("a", batch); e != nil {
		t.Fatal(e)
	}
	a, e := s.archiveDB()
	if e != nil {
		t.Fatal(e)
	}
	if v, e := a.Summary(); e != nil || v.Total != 0 {
		t.Fatal("late retry recreated records", v, e)
	}
	last := change("uninstall", purged)
	if last.Installed || last.Enabled {
		t.Fatal("bad uninstall")
	}
}
func TestPanelNodeListeners(t *testing.T) {
	s, _ := fixture(t)
	stop, err := s.StartNodeListeners(18888)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	view := s.listenerView()
	if view.TCP.Address != "0.0.0.0:18889" || view.HTTP.Address != "127.0.0.1:18890" || view.TCP.Active || view.HTTP.Active {
		t.Fatal(view)
	}
	c := testConsole(t, s)
	c.call(t, "GET /security/listeners", "", 401)
	a := c.login(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	defer l.Close()
	switchTo := func(address string, v int, want int) {
		body := `{"tcp":{"enabled":true,"address":"` + address + `","allow":["127.0.0.1"]},"password":"testing-credential-2026","confirm":true,"version":` + strconv.Itoa(v) + `}`
		a.call(t, "POST /security/listeners", body, want)
	}
	switchTo("127.0.0.1:65536", 0, 422)
	switchTo(addr, 0, 409)
	if s.nodeTCPPort() != 0 {
		t.Fatal("failed bind modified configuration")
	}
	l.Close()
	switchTo(addr, 0, 200)
	if s.nodeTCPPort() == 0 {
		t.Fatal("not listening")
	}
	switchTo(addr, 0, 409)
	stop()
	stopAgain, err := s.StartNodeListeners(22220)
	if err != nil {
		t.Fatal(err)
	}
	defer stopAgain()
	v := s.listenerView()
	if !v.TCP.Active || v.TCP.Address != addr || strings.Contains(v.TCP.Address, "0.0.0.0") {
		t.Fatal(v)
	}
}
