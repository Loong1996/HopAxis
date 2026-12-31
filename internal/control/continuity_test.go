package control

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestContinuityPolicyReceiptAndIsolation(t *testing.T) {
	s, _ := fixture(t)
	peer, p := trafficPeer(t, s, "a")
	admin := testConsole(t, s).login(t)
	const endpoint = "POST /management-traffic/offline"
	const cmd = `{"revision":1,"nodes":["a"],"policy":{"mode":"limit","after_seconds":90,"mbps":3,"checkpoint_seconds":2}}`
	admin.call(t, endpoint, cmd, 409)
	p.Base.Status.Drivers = append(p.Base.Status.Drivers, spec.ContinuityFeature)
	reply, e := s.processPulse(peer, p)
	if e != nil || reply.Changed == nil || !slices.Contains(reply.Changed.Features, spec.ContinuityFeature) || reply.Changed.OfflinePolicy != nil {
		t.Fatal("capability missing", reply, e)
	}
	p.Known = reply.Changed.Digest()
	p.Base = nil
	admin.call(t, endpoint, `{"revision":1,"nodes":["a","a"],"policy":{"mode":"stop","after_seconds":30}}`, 422)
	admin.call(t, endpoint, `{"revision":1,"nodes":["a","ix"],"policy":{"mode":"stop","after_seconds":30}}`, 409)
	admin.call(t, endpoint, `{"revision":1,"nodes":["a"],"policy":{"mode":"stop","after_seconds":28}}`, 422)
	admin.call(t, endpoint, cmd, 200)
	if guardControllerTarget(s.db, "v2.5.1") == nil || guardNodeTarget(s.db, "a", "v2.5.1", new(maintenanceChecks)) == nil || guardNodeTarget(s.db, "ix", "v2.5.1", new(maintenanceChecks)) != nil {
		t.Fatal("legacy compatibility check")
	}
	admin.call(t, endpoint, cmd, 409)
	want := spec.OfflinePolicy{Mode: "limit", AfterSeconds: 90, Mbps: 3, CheckpointSeconds: 2}
	reply, e = s.processPulse(peer, p)
	if e != nil || reply.Changed == nil || reply.Changed.OfflinePolicy == nil || *reply.Changed.OfflinePolicy != want {
		t.Fatal("policy missing", reply, e)
	}
	p.Known = reply.Changed.Digest()
	q := &spec.UsageQueue{At: time.Now().UnixMilli(), Policy: want, Rows: 2, Batches: 2, Inflight: true, EntryBytes: 9918, HostBytes: 89, CheckpointSeconds: 2}
	p.Queue = q
	today := time.Now().UTC().Format(time.DateOnly)
	p.Usage = spec.CompactUsage(&spec.Batch{ID: "queue-replay", Usage: []spec.Usage{{NodeID: "a", Day: today, Role: "entry", ServiceID: "s", ListenerID: "meter", RX: 90, TX: 3}}})
	// Pretend the first response was lost. The queue summary is diagnostic
	// only and must never enter the usage ledger, even once.
	for range 2 {
		reply, e = s.processPulse(peer, p)
		if e != nil || reply.Delta == nil || reply.Delta.Ack != "queue-replay" || reply.Changed != nil {
			t.Fatal(reply, e)
		}
	}
	usage, e := stateUsageDay(s.db, today)
	if e != nil || len(usage) != 1 || usage[0].RX != 90 || usage[0].TX != 3 {
		t.Fatal("replay or tampered accounting", usage, e)
	}
	p.Usage = nil
	bad := *q
	bad.Batches = 3
	p.Queue = &bad
	if _, e = s.processPulse(peer, p); e == nil {
		t.Fatal("invalid queue accepted")
	}
	s.mu.Lock()
	s.traffic.queues = nil
	s.mu.Unlock()
	raw, _ := admin.call(t, "GET /management-traffic", "", 200)
	var view trafficOverview
	if e = json.Unmarshal(raw, &view); e != nil || len(view.Nodes) != 2 || view.Nodes[0].Queue == nil || *view.Nodes[0].Queue != *q || view.Nodes[0].Offline != want || view.Nodes[1].Offline.Restricted() || view.Nodes[1].Queue != nil {
		t.Fatalf("invalid snapshot %+v %v", view, e)
	}
	e = guardOfflineRoutes(view.Config, spec.Plan{Listeners: []spec.Listener{{Driver: "iptables", NodeID: "a"}}})
	if e == nil {
		t.Fatal("conflicting NAT permitted")
	}
	admin.call(t, endpoint, `{"revision":2,"nodes":["a"],"policy":{"mode":"continue"}}`, 200)
	p.Queue = nil
	reply, e = s.processPulse(peer, p)
	if e != nil || reply.Changed == nil || reply.Changed.OfflinePolicy != nil {
		t.Fatal("policy reset", reply, e)
	}
	if guardControllerTarget(s.db, "v2.5.1") == nil {
		t.Fatal("reset before receipt")
	}
	q.Policy = spec.OfflinePolicy{Mode: "continue"}
	p.Queue = q
	if _, e = s.processPulse(peer, p); e != nil {
		t.Fatal(e)
	}
	if e = guardControllerTarget(s.db, "v2.5.1"); e != nil {
		t.Fatal("reset not confirmed", e)
	}
}
