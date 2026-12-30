package node

import (
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestObserveSpeedNegotiationAndCancellation(t *testing.T) {
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	t.Setenv("HOPAXIS_OBSERVE_PORT", strconv.Itoa(port))
	var n Node
	n.o.ID = "ix"
	n.o.Driver.DataDir = t.TempDir()
	n.applied = spec.Assignment{Generation: 3, Operation: "active", Listeners: []spec.Listener{{ID: "dest", NodeID: "ix", Role: "transit", Bind: "127.0.0.1", Allow: []string{"127.0.0.1/32"}}}}
	defer n.observer.close()
	report := func() spec.Report {
		var report spec.Report
		n.observeReport(&report)
		return report
	}
	wait := func() spec.Report {
		t.Helper()
		select {
		case <-n.observer.wakeup():
			return report()
		case <-time.After(2 * time.Second):
			t.Fatal("management wake timeout")
		}
		return spec.Report{}
	}
	before := report()
	if slices.Contains(before.Status.Drivers, spec.LongSpeedFeature) {
		t.Fatal("advertised long speed before negotiation")
	}
	legacy, _ := json.Marshal(before.Status.Resources)
	if strings.Contains(string(legacy), "speed_v2") {
		t.Fatal("new fields reached legacy controller")
	}
	task := spec.ProbeCommand{ID: "legacy", Kind: "tcp-rate", Receive: true, Port: port, Peer: "127.0.0.1", ListenerID: "dest", Expires: time.Now().Add(10 * time.Second), Secret: strings.Repeat("a", 32), Speed: &spec.SpeedBinding{Generation: 3, Operation: "active"}}
	n.observeReply(t.Context(), spec.Reply{Probe: &task})
	if r := wait(); r.Probe == nil || r.Probe.Status != "failed" {
		t.Fatal(r.Probe)
	}
	n.observer.wg.Wait()
	n.features = []string{spec.SpeedFeature}
	if !slices.Contains(report().Status.Drivers, spec.LongSpeedFeature) {
		t.Fatal("missing long speed capability")
	}
	if st := report().Status.Resources; !st.Speed || st.AppliedGeneration != 3 {
		t.Fatal(st)
	}
	task.ID = "old"
	task.Speed.Operation = "stale"
	n.observeReply(t.Context(), spec.Reply{Probe: &task})
	if r := wait(); r.Probe == nil || r.Probe.Status != "failed" {
		t.Fatal(r.Probe)
	}
	n.observer.wg.Wait()
	task.ID = "accepted"
	task.Speed.Operation = "active"
	n.observeReply(t.Context(), spec.Reply{Probe: &task})
	if r := wait(); r.Probe == nil || r.Probe.Status != "ready" {
		t.Fatal(r.Probe)
	}
	n.observeReply(t.Context(), spec.Reply{ProbeAck: task.ID, Target: &spec.Assignment{Generation: 4}})
	n.observer.wg.Wait()
	if n.observer.wakeup() != nil {
		t.Fatal("wake channel survived cancellation")
	}
	if r := report(); r.Probe == nil || r.Probe.Status != "failed" {
		t.Fatal(r.Probe)
	}
	retry, e := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if e != nil {
		t.Fatal("port not released", e)
	}
	retry.Close()
	n.observeReply(t.Context(), spec.Reply{ProbeAck: task.ID, Probe: &task})
	if r := report(); r.Probe != nil || n.observer.wakeup() != nil {
		t.Fatal("cancelled command replayed")
	}
	task.ID = "long"
	task.Speed.Profile = &spec.SpeedProfile{Seconds: 30, Mbps: 2}
	task.Expires = time.Now().Add(79 * time.Second)
	n.observeReply(t.Context(), spec.Reply{Probe: &task})
	if r := wait(); r.Probe == nil || r.Probe.Status != "ready" {
		t.Fatal("long receiver failed", r.Probe)
	}
	if n.observer.renewal == nil {
		t.Fatal("long receiver missing watchdog")
	}
	n.observeReply(t.Context(), spec.Reply{Probe: &task})
	// Shorten only this test's renewal timer to simulate management loss.
	n.observer.renewal.Reset(10 * time.Millisecond)
	if r := wait(); r.Probe == nil || r.Probe.Status != "failed" {
		t.Fatal("long receiver did not stop", r.Probe)
	}
	n.observer.wg.Wait()
	retry, e = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if e != nil {
		t.Fatal("lost management lease retained port", e)
	}
	retry.Close()
}
