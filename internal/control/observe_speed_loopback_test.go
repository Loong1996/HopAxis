package control

import (
	"context"
	"net"
	"os"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/observe"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Real temporary GOST carrier and its two authenticated endpoints. All
// three listeners are dynamically allocated on IPv4 loopback only.
func TestSpeedLongGOSTLoopback(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_LONG_SPEED") != "1" {
		t.Skip("set HOPAXIS_TEST_LONG_SPEED=1 for the 60-second loopback test")
	}
	t.Setenv("HOPAXIS_WG_FILE", "")
	var ports []int
	var held []net.Listener
	for range 3 {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		settlementCheck(t, e)
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
		held = append(held, l)
	}
	path := spec.CarrierPath{Template: "local", Driver: "gost", Protocol: "tcp", Sink: ports[2]}
	for i, id := range []string{"entry", "exit"} {
		path.Nodes = append(path.Nodes, spec.CarrierPoint{ID: id, Bind: "127.0.0.1", Address: "127.0.0.1", Source: "127.0.0.1", Port: ports[i]})
	}
	q := carrierRequest{Profile: spec.SpeedProfile{Mbps: 2, Seconds: 30}, Protocol: "tcp", Mode: "speed"}
	summary, e := q.summary(carrierBranch{Path: path, LongSpeed: true}, time.Now())
	settlementCheck(t, e)
	plan, e := planner.CarrierPlan(path, summary.ID, "tcp", 0)
	settlementCheck(t, e)
	settlementCheck(t, prepareCarrierSecrets(&plan))
	ctx, cancel := context.WithDeadline(t.Context(), summary.Expires)
	defer cancel()
	cmd := spec.CarrierCommand{ID: summary.ID, Path: path.Digest(), Protocol: "tcp", Mode: "speed", Profile: q.Profile, Secret: identity.Random() + identity.Random(), Expires: summary.Expires}
	for _, l := range held {
		l.Close()
	}
	start := func(id string) <-chan spec.CarrierResult {
		t.Helper()
		job := cmd
		job.Listeners = planner.CarrierListeners(plan, id)
		m, e := driver.New(driver.Options{DataDir: t.TempDir()})
		settlementCheck(t, e)
		t.Cleanup(func() { m.Close() })
		runtime, e := m.StartCarrier(ctx, id, path, job)
		settlementCheck(t, e)
		t.Cleanup(runtime.Close)
		if !runtime.Ready() {
			t.Fatal("local carrier not ready")
		}
		ch := make(chan spec.CarrierResult, spec.MaxSpeedSamples+4)
		go func() {
			ch <- observe.CarrierTransfer(ctx, id, path, job, runtime, func(v spec.CarrierResult) { ch <- v })
			close(ch)
		}()
		return ch
	}
	exit := start("exit")
	if first := <-exit; first.Phase != "ready" {
		t.Fatalf("receiver startup: %+v", first)
	}
	entry := start("entry")
	flight := carrierFlight{summary: summary, triggered: true}
	for i := range flight.summary.Steps {
		flight.summary.Steps[i].Phase = "ready"
	}
	var outcome string
	for i, ch := range []<-chan spec.CarrierResult{exit, entry} {
		id := []string{"exit", "entry"}[i]
		for result := range ch {
			outcome = flight.accept(id, result)
			if outcome != "" && outcome != "ok" {
				t.Fatalf("%s failed with %s: %+v", id, outcome, result)
			}
		}
	}
	if outcome != "ok" {
		t.Fatal("no complete two-direction receipt")
	}
	for i, v := range []*spec.Throughput{flight.summary.Upload, flight.summary.Download} {
		if v == nil || v.Bytes != int64(summary.Bytes) || v.Seconds < 29 || len(v.Samples) < 60 {
			t.Fatal("incomplete direction", i, v)
		}
		t.Logf("direction %d: %d bytes in %.3f s, %d samples", i, v.Bytes, v.Seconds, len(v.Samples))
	}
}
