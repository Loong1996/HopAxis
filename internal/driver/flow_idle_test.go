package driver

import (
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"io"
	"net"
	"testing"
	"time"
)

// Simulate an idle peer. The buffer passed to Read is retained for the whole
// idle interval. Check its capacity without relying on noisy process RSS.
type idleFlowConn struct {
	net.Conn
	window  chan int
	release chan struct{}
}

func (c *idleFlowConn) Read(b []byte) (int, error) {
	c.window <- cap(b)
	<-c.release
	return 0, io.EOF
}
func TestFlowIdleReadBound(t *testing.T) {
	const sessions = 128
	c := &idleFlowConn{window: make(chan int, sessions*2), release: make(chan struct{})}
	done := make(chan error, sessions*2)
	var stats flowStats
	for range sessions {
		sample := stats.begin()
		for _, down := range []bool{false, true} {
			go func() { done <- copyObserved(c, c, lane{sample: sample, down: down}) }()
		}
	}
	var held int
	for range sessions * 2 {
		held += <-c.window
	}
	close(c.release)
	for range sessions * 2 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	t.Logf("%d idle TCP sessions retained %d bytes at first read (%d bytes per session)", sessions, held, held/sessions)
	if held > sessions*2*1024 {
		t.Fatal("idle TCP waiting for the first byte retained bulk buffers")
	}
}
func TestFlowReportFairWithFaults(t *testing.T) {
	now := time.Now()
	m := &Manager{running: map[string]*worker{}, slots: newSlots(), flowNext: now.Add(time.Minute)}
	var a spec.Assignment
	const n = 3000
	for i := range n {
		l := spec.Listener{ID: fmt.Sprint(i), Driver: "native", Protocol: "both"}
		w := &worker{born: 1, cfg: &config{Listener: l}}
		m.running[l.ID] = w
		a.Listeners = append(a.Listeners, l)
	}
	focus := &spec.FlowRequest{Until: now.Add(time.Minute).Unix()}
	for _, l := range a.Listeners[:32] {
		focus.Listeners = append(focus.Listeners, l.ID)
	}
	m.FocusFlows(focus)
	defer m.FocusFlows(nil)
	for _, w := range m.running {
		w.tcpStats.up.Add(1)
		w.tcpStats.down.Add(1)
		w.tcpStats.changed()
		w.udpStats.up.Add(1)
		w.udpStats.down.Add(1)
		w.udpStats.changed()
	}
	m.running["2998"].tcpStats.failure("acl")
	m.running["2999"].udpStats.failure("dial")
	r := m.FlowReport(a, now)
	if r == nil || len(r.Rows) > spec.MaxFlowRows {
		t.Fatal("unexpected snapshot size")
	}
	seen := map[string]bool{}
	for _, v := range r.Rows {
		k := v.ID + "/" + v.Network
		if seen[k] {
			t.Fatal("duplicate sample", k)
		}
		seen[k] = true
	}
	if !seen["2998/tcp"] || !seen["2999/udp"] || !seen["0/tcp"] || !seen["0/udp"] {
		t.Fatal("ordinary traffic starved diagnostics")
	}
	m.FocusFlows(nil)
	for i := range 140 {
		for _, w := range m.running {
			w.udpStats.failure("capacity")
		}
		r = m.FlowReport(a, now.Add(time.Duration(i+1)*time.Second))
		if r == nil || len(r.Rows) > spec.MaxFlowRows {
			t.Fatal("unbounded report")
		}
		for _, v := range r.Rows {
			seen[v.ID+"/"+v.Network] = true
		}
	}
	if len(seen) != n*2 {
		t.Fatalf("starved %d reports", n*2-len(seen))
	}
}
