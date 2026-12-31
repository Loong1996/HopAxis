package node

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
	"time"
)

func TestObserveTraceDisabledAndLegacy(t *testing.T) {
	t.Setenv("HOPAXIS_OBSERVE_TRACE", "0")
	var n Node
	n.o.ID = "a"
	n.o.Driver.DataDir = t.TempDir()
	n.applied = spec.Assignment{Generation: 7, Operation: "op", Listeners: []spec.Listener{{ID: "src", NodeID: "a", Role: "entry", Target: "127.0.0.1:8000"}}}
	var old spec.Report
	n.observeReport(&old)
	n.features = []string{spec.TraceFeature}
	task := &spec.ProbeCommand{ID: "job", Kind: "traceroute", Endpoint: "127.0.0.1:8000", ListenerID: "src", Expires: time.Now().Add(10 * time.Second), Trace: &spec.TraceBinding{Generation: 7, Operation: "op", Listener: "dst", Node: "b"}}
	n.observeReply(t.Context(), spec.Reply{Probe: task})
	n.observer.wg.Wait()
	var current spec.Report
	n.observeReport(&current)
	if old.Status.Resources.AppliedGeneration != 0 || current.Status.Resources.AppliedGeneration != 7 || current.Probe == nil || current.Probe.Status != "failed" || current.Probe.Output != "" {
		t.Fatal(current)
	}
	n.observeReply(t.Context(), spec.Reply{ProbeAck: task.ID})
	n.observeReply(t.Context(), spec.Reply{Probe: task})
	n.observer.close()
	n.observeReport(&current)
	if current.Probe != nil {
		t.Fatal("replay")
	}
}
