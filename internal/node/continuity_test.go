package node

import (
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestContinuityQueueAndColdStart(t *testing.T) {
	dir := t.TempDir()
	n := meterNode(t, dir)
	if e := n.restoreContinuity(); e != nil {
		t.Fatal(e)
	}
	if n.sampleInterval() != 5*time.Second {
		t.Fatal("unexpected idle interval")
	}
	n.applied.Generation++
	n.applied.Listeners = []spec.Listener{{Meter: true}}
	if n.sampleInterval() != time.Second {
		t.Fatal("meter not protected")
	}
	p := spec.OfflinePolicy{Mode: "stop", AfterSeconds: 45, CheckpointSeconds: 2}
	reply := spec.Reply{Features: []string{spec.ContinuityFeature}, OfflinePolicy: &p}
	if e := n.acceptContinuity(reply, nil); e != nil || n.driver.OfflineRestricted() || n.sampleInterval() != 2*time.Second {
		t.Fatal(e, n.sampleInterval())
	}
	now := time.Now().UTC()
	data := []spec.Counter{{ID: "a", ServiceID: "a", Epoch: "x", Role: "entry", RX: 93, TX: 27}, {ID: "relay", Epoch: "y", Role: "transit", RX: 22, TX: 18}}
	if err := n.recordSample(now, hostCounters(12, 35), nil, data); err != nil {
		t.Fatal(err)
	}
	b := meterBatch(t, n)
	if b == nil || len(b.Usage) != 2 {
		t.Fatal(b)
	}
	data[0].RX += 77
	data[0].Incomplete = true
	if err := n.recordSample(now.Add(time.Second), hostCounters(50, 57), nil, data); err != nil {
		t.Fatal(err)
	}
	read := func(staged *spec.Batch) *spec.UsageQueue {
		q, e := n.continuity.report(n.db, staged, now, n.driver.OfflineRestricted(), n.sampleInterval())
		if e != nil || !q.Valid() {
			t.Fatalf("invalid queue: %+v %v", q, e)
		}
		return q
	}
	q := read(b)
	if q.Rows != 4 || q.Batches != 2 || !q.Inflight || !q.Gap || q.EntryBytes != 197 || q.TransitBytes != 40 || q.HostBytes != 60 || q.Policy != p {
		t.Fatalf("wrong snapshot: %+v", q)
	}
	if err := n.confirmUsage("different", now); err == nil || *q != *read(nil) {
		t.Fatal("unconfirmed batch removed")
	}
	restart := func() {
		n.driver.Close()
		if err := n.db.Close(); err != nil {
			t.Fatal(err)
		}
		n.db = nil
		n = meterNode(t, dir)
		if e := n.restoreContinuity(); e != nil {
			t.Fatal(e)
		}
	}
	restart()
	q = read(nil)
	if n.allowUpdate("v2.5.1", spec.Reply{}) == nil || n.allowUpdate(spec.ContinuityVersion, spec.Reply{}) != nil {
		t.Fatal("local rollback check")
	}
	if !q.Restricted || !q.Inflight || q.Policy != p || meterBatch(t, n).ID != b.ID {
		t.Fatal("lost policy or batch", q)
	}
	if e := n.acceptContinuity(spec.Reply{Diverged: true, Features: reply.Features}, nil); e != nil || !n.driver.OfflineRestricted() {
		t.Fatal("divergent server unblocked")
	}
	if e := n.acceptContinuity(spec.Reply{}, nil); e != nil || !n.driver.OfflineRestricted() {
		t.Fatal("legacy server unblocked")
	}
	if e := n.confirmUsage(b.ID, now); e != nil {
		t.Fatal(e)
	}
	restart()
	if q = read(nil); q.LastAck != now.UnixMilli() || q.Rows != 2 || q.Inflight || q.EntryBytes != 77 || q.TransitBytes != 0 || q.HostBytes != 60 {
		t.Fatal(q)
	}
	if e := n.acceptContinuity(reply, nil); e != nil || n.driver.OfflineRestricted() {
		t.Fatal("reconnect failed", e)
	}
	b = meterBatch(t, n)
	if e := n.confirmUsage(b.ID, now); e != nil {
		t.Fatal(e)
	}
	if read(nil).Rows != 0 {
		t.Fatal("queue not drained")
	}
	n.features = nil
	var r spec.Report
	n.queueReport(&r, now)
	if r.Queue != nil {
		t.Fatal("extensions sent before negotiation")
	}
	n.features = reply.Features
	r = spec.Report{}
	n.queueReport(&r, now)
	if r.Queue == nil || !r.Queue.Valid() {
		t.Fatal("missing snapshot")
	}
}
