package control

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func trafficPeer(t *testing.T, s *Server, id string) (*x509.Certificate, spec.Pulse) {
	t.Helper()
	peer := join(t, s, id)
	st := spec.NodeStatus{ID: id, Drivers: []string{"native", spec.CommunicationFeature}}
	response, e := s.exchange(peer, spec.Report{Status: st})
	if e != nil || response.Communication == nil || response.Communication.Policy.Mode != "adaptive" {
		t.Fatalf("capability not agreed: %+v %v", response, e)
	}
	return peer, spec.Pulse{Boot: identity.Random(), Base: &spec.PulseBase{Status: st}}
}
func TestCommunicationPulseCacheUsageAndIdentity(t *testing.T) {
	s, _ := fixture(t)
	peer, p := trafficPeer(t, s, "a")
	p.Rates = &spec.RateSample{At: time.Now().UnixMilli(), RX: 45, TX: 6}
	p.Base.Status.Resources = &spec.Resources{MemoryBytes: 1024, Addresses: []string{"127.0.0.1"}}
	cpu := 0.0
	when := time.Now().UTC()
	p.Resources = &spec.Resources{SampledAt: when, CPU: &cpu}
	p.Usage = spec.CompactUsage(&spec.Batch{ID: "immutable", Usage: []spec.Usage{{NodeID: "a", Day: "2026-12-31", Role: "entry", ServiceID: "first", ListenerID: "entry", RX: 512, TX: 64}}})
	reply, err := s.processPulse(peer, p)
	if err != nil || reply.Changed == nil || reply.Delta == nil || reply.Delta.Ack != "immutable" {
		t.Fatalf("first response %+v %v", reply, err)
	}
	p.Known = reply.Changed.Digest()
	p.Rates = nil
	p.Resources = nil
	if reply, err = s.processPulse(peer, p); err != nil || reply.Delta == nil || reply.Delta.Ack != "immutable" {
		t.Fatal("immutable retry", reply, err)
	}
	rows, err := stateUsageDay(s.db, "2026-12-31")
	if err != nil || len(rows) != 1 || rows[0].RX != 512 || rows[0].TX != 64 {
		t.Fatal("incorrect replay", rows, err)
	}
	p.Usage.Rows[0].RX = 66
	if _, e := s.processPulse(peer, p); e == nil {
		t.Fatal("accepted mutated batch")
	}
	p.Usage = nil
	base := p.Base
	p.Base = nil
	if reply, err = s.processPulse(peer, p); err != nil || reply.Changed != nil || reply.Delta != nil {
		t.Fatal("steady reply not empty", reply, err)
	}
	current, e := status(s.db, "a")
	if e != nil || current.RXRate != 45 || current.Resources == nil || current.Resources.CPU == nil || *current.Resources.CPU != 0 || current.Resources.MemoryBytes != 1024 || !current.Resources.SampledAt.Equal(when) {
		t.Fatal("stale, zero and unknown differ", current, e)
	}
	base.Status.Resources = nil
	p.Base = base
	p.Rates = &spec.RateSample{At: time.Now().UnixMilli()}
	if _, e = s.processPulse(peer, p); e != nil {
		t.Fatal(e)
	}
	current, e = status(s.db, "a")
	if e != nil || current.Resources != nil || current.RXRate != 0 {
		t.Fatal("explicit deletion lost", current, e)
	}
	p.Base = nil
	p.Rates = nil
	newer := p
	newer.Boot = identity.Random()
	if _, e = s.processPulse(peer, newer); e == nil {
		t.Fatal("accepted empty boot baseline")
	}
	newer = p
	newer.Applied++
	if _, e = s.processPulse(peer, newer); e == nil {
		t.Fatal("changed generation without operation")
	}
	forged := p
	forged.Base = &spec.PulseBase{Status: spec.NodeStatus{ID: "ix", Drivers: []string{spec.CommunicationFeature}}}
	if _, e = s.processPulse(peer, forged); e == nil {
		t.Fatal("other node identity")
	}
	_, e = s.registration("a", true)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.processPulse(peer, p); e == nil {
		t.Fatal("revoked peer")
	}
}
func TestCommunicationEventsCommitAndReplacement(t *testing.T) {
	s, _ := fixture(t)
	h := &s.traffic.events
	a, first := h.attach(t.Context(), "a", "HTTP/2")
	_, other := h.attach(t.Context(), "ix", "HTTP/2")
	defer h.detach("ix", other)
	current, second := h.attach(t.Context(), "a", "HTTP/1.1")
	if a.Err() == nil || current.Err() != nil {
		t.Fatal("stream replacement")
	}
	h.detach("a", first)
	expected := errors.New("rollback")
	if e := s.db.Update(func(tx *sql.Tx) error { persist.Notify(tx, "assignment", "a"); return expected }); !errors.Is(e, expected) {
		t.Fatal(e)
	}
	if len(second.notify) != 0 {
		t.Fatal("notified uncommitted assignment")
	}
	if e := s.db.Update(func(tx *sql.Tx) error {
		for range 10000 {
			persist.Notify(tx, "assignment", "a")
		}
		if len(second.notify) != 0 {
			t.Fatal("notified before commit")
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	for range 5000 {
		s.wakeNode("a")
	}
	if len(second.notify) != 1 || len(other.notify) != 0 {
		t.Fatal("incorrect fanout or queue bound")
	}
	v := h.take("a", second)
	if !v.assignment || v.id != 1 || v.ready.IsZero() {
		t.Fatal("overwrote pending assignment")
	}
	s.CloseManagementEvents()
	if current.Err() == nil {
		t.Fatal("shutdown retained open stream")
	}
	if _, stream := h.attach(context.Background(), "a", "HTTP/2"); stream != nil {
		t.Fatal("accepted after shutdown")
	}
}
func TestCommunicationPoliciesAndScope(t *testing.T) {
	s, _ := fixture(t)
	peer, p := trafficPeer(t, s, "a")
	if _, err := s.processPulse(peer, p); err != nil {
		t.Fatal(err)
	}
	guest := testConsole(t, s)
	guest.call(t, "GET /node/events", "", 403)
	guest.call(t, "POST /node/pulse", "{}", 403)
	guest.call(t, "GET /management-traffic", "", 401)
	guest.call(t, "POST /management-traffic/live", `{"nodes":["a"]}`, 401)
	guest.call(t, "POST /portal/service-live", `{"services":["s"]}`, 401)
	admin := guest.login(t)
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	staff := loginStaff(t, guest, staffCredentials)
	staff.call(t, "GET /management-traffic", "", 403)
	staff.call(t, "POST /management-traffic", "{}", 403)
	raw, _ := staff.call(t, "POST /management-traffic/live", `{"nodes":["a"]}`, 200)
	if bytes.Contains(raw, []byte("management")) || bytes.Contains(raw, []byte("drivers")) {
		t.Fatal("staff management data leak")
	}
	admin.call(t, "POST /management-traffic", `{"revision":1,"action":"override","nodes":["a","missing"],"policy":{"mode":"save"}}`, 422)
	admin.call(t, "POST /management-traffic", `{"revision":1,"action":"override","nodes":["a"],"policy":{"mode":"custom","heartbeat":20}}`, 422)
	admin.call(t, "POST /management-traffic", `{"revision":1,"action":"override","nodes":["a"],"policy":{"mode":"save","extra":1}}`, 400)
	admin.call(t, "POST /management-traffic", `{"revision":1,"action":"override","nodes":["a"],"policy":{"mode":"save"}}`, 200)
	admin.call(t, "POST /management-traffic", `{"revision":1,"action":"reset","nodes":["a"]}`, 409)
	admin.call(t, "POST /management-traffic", `{"revision":2,"action":"default","policy":{"mode":"legacy"}}`, 200)
	raw, _ = admin.call(t, "GET /management-traffic", "", 200)
	var view trafficOverview
	if e := json.Unmarshal(raw, &view); e != nil {
		t.Fatal(e)
	}
	if len(view.Nodes) != 2 || view.Nodes[0].Policy.Mode != "save" || !view.Nodes[0].Live || view.Nodes[1].Policy.Mode != "legacy" || view.Nodes[1].Live {
		t.Fatal("policy isolation", view)
	}
	admin.call(t, "POST /management-traffic", `{"revision":3,"action":"reset","nodes":["a"]}`, 200)
	reply, e := s.exchange(peer, spec.Report{Status: p.Base.Status})
	if e != nil || reply.Communication != nil || slices.Contains(reply.Features, spec.CommunicationFeature) {
		t.Fatal("legacy policy failed", reply, e)
	}
}
func TestCommunicationOldDatabaseDefaultsToLegacy(t *testing.T) {
	s, _ := fixture(t)
	if _, e := s.db.Exec("DELETE FROM kv WHERE k=?", communicationKey); e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.traffic.config = communicationConfig{}
	if err := s.ensureCommunication(); err != nil || s.traffic.config.Default.Mode != "legacy" {
		t.Fatal("silent migration", err)
	}
}
func TestCommunicationCompressedBodyLimits(t *testing.T) {
	for _, tc := range []struct {
		body   string
		accept bool
	}{{`{"b":"normal"}`, true}, {`{"bad":true}`, false}, {`{}{}`, false}, {`{"b":"` + strings.Repeat("a", 8<<20) + `"}`, false}} {
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		_, _ = z.Write([]byte(tc.body))
		_ = z.Close()
		r := httptest.NewRequest(http.MethodPost, "/", &buf)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Content-Encoding", "gzip")
		var p spec.Pulse
		err := decodePulse(httptest.NewRecorder(), r, &p)
		if (err == nil) != tc.accept {
			t.Fatal("body length", len(tc.body), err)
		}
	}
}

func TestCommunicationCapabilitiesSelectedPerNode(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	newer := []string{spec.SharedFeature, spec.EntryGateFeature, spec.AccountSessionFeature, spec.BonusFeature, spec.FilterFeature, spec.SelfTargetFeature}
	for _, caps := range [][]string{nil, newer, nil, newer} {
		reply, e := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: append([]string{"native"}, caps...)}})
		if e != nil {
			t.Fatal(e)
		}
		for _, f := range newer {
			if slices.Contains(reply.Features, f) != slices.Contains(caps, f) {
				t.Fatalf("negotiation mismatch %q", f)
			}
		}
	}
}

func TestCommunicationLowBalanceSignalsOnlyScheduling(t *testing.T) {
	rate := meteredRate{Price: 15, Multiplier: 2000}
	for _, v := range []struct {
		balance int64
		want    bool
	}{{0, false}, {1, true}, {30, true}, {31, false}} {
		if lowMeteredBalance(rate, &meteredWallet{enabled: true, balance: v.balance}) != v.want {
			t.Fatal("balance threshold", v)
		}
	}
	var h eventHub
	_, n := h.attach(t.Context(), "a", "HTTP/2")
	defer h.detach("a", n)
	now := time.Now()
	h.expedite("a", now)
	if !h.priorityActive("a", now) || h.priorityActive("b", now) || len(n.notify) != 1 {
		t.Fatal("wrong priority target")
	}
	<-n.notify
	h.expedite("a", now.Add(time.Second))
	if len(n.notify) != 0 || h.priorityActive("a", now.Add(80*time.Second)) {
		t.Fatal("repeated or unbounded priority")
	}
}

func TestCommunicationFullReconciliation(t *testing.T) {
	s, c := fixture(t)
	peer, p := trafficPeer(t, s, "a")
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "t", Target: "127.0.0.1:21212", Port: 21211}}
	submit(t, s, c, 1)
	answer, err := s.processPulse(peer, p)
	if err != nil || answer.Delta == nil || answer.Delta.Target == nil {
		t.Fatal("missing assignment", err)
	}
	a := *answer.Delta.Target
	p.Applied = a.Generation
	p.Base.Operation = a.Operation
	p.Base.Status.Revision = a.Revision
	p.Reconcile = true
	p.Configuration = spec.ConfigurationDigest(a)
	if reply, err := s.processPulse(peer, p); err != nil || reply.Delta != nil && reply.Delta.Diverged {
		t.Fatal("correct snapshot rejected", err)
	}
	a.Listeners[0].Port++
	p.Configuration = spec.ConfigurationDigest(a)
	p.Usage = spec.CompactUsage(&spec.Batch{ID: "guarded-usage", Usage: []spec.Usage{{Day: "2026-12-31", Role: "host", NodeID: "a", RX: 2}}})
	if reply, err := s.processPulse(peer, p); err != nil || reply.Delta == nil || !reply.Delta.Diverged || reply.Delta.Ack != "" {
		t.Fatal("accepted divergent assignment or settled a receipt", err)
	}
}
