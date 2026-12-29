package driver

import (
	"bytes"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

// Unlike an echo transfer, each direction sends a different number of bytes
// without waiting for the other side. A has a tighter upload cap and metering.
// B is limited only by the shared Node bandwidth, with no byte counters.
func TestDuplexShapingAcrossListeners(t *testing.T) {
	m := manager(t, Options{})
	sink, u := localPair(t)
	defer sink.Close()
	defer u.Close()
	if err := sink.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	a := rule(t, "a", sink.Addr().String())
	a.UpMbps, a.DownMbps = 2, 16
	a.NodeUpMbps, a.NodeDownMbps = 8, 4
	apply(t, m, a)
	b := rule(t, "b", a.Target)
	b.UpMbps, b.DownMbps = 16, 16
	b.NodeUpMbps, b.NodeDownMbps = 8, 4
	b.Meter = false
	apply(t, m, a, b)

	type stream struct {
		client, remote net.Conn
		up             int
	}
	streams := make([]stream, 4)
	for i := range streams {
		cfg, n := a, 125000
		if i >= 2 {
			cfg, n = b, 375000
		}
		c := dial(t, "tcp4", endpoint(cfg))
		defer c.Close()
		r, err := sink.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		for _, conn := range []net.Conn{c, r} {
			if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
		}
		streams[i] = stream{c, r, n}
	}
	type result struct {
		index    int
		down     bool
		finished time.Time
		err      error
	}
	done := make(chan result, 8)
	send := func(i int, down bool, from, to net.Conn, n int) {
		data := bytes.Repeat([]byte{byte(i + 1)}, n)
		// Always drain concurrently, even on a runner with small TCP windows.
		written := make(chan error, 1)
		go func() { _, err := io.Copy(from, bytes.NewReader(data)); written <- err }()
		_, err := io.CopyN(io.Discard, to, int64(n))
		if writeErr := <-written; err == nil {
			err = writeErr
		}
		done <- result{i, down, time.Now(), err}
	}
	start := time.Now()
	for i, s := range streams {
		go send(i, false, s.client, s.remote, s.up)
		go send(i, true, s.remote, s.client, 125000)
	}
	var upload, download, narrow time.Duration
	for range 8 {
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		d := r.finished.Sub(start)
		if r.down {
			download = max(download, d)
		} else {
			upload = max(upload, d)
			if r.index < 2 {
				narrow = max(narrow, d)
			}
		}
	}
	t.Logf("Node up %.2f, down %.2f Mbit/s; listener A up %.2f Mbit/s", 8/upload.Seconds(), 4/download.Seconds(), 2/narrow.Seconds())
	// Permit the full configured burst (65,535 B) even if connect took a
	// long time. A slow test runner is bounded by the socket deadlines.
	if upload < 850*time.Millisecond || download < 800*time.Millisecond || narrow < 670*time.Millisecond {
		t.Fatalf("shaping bypassed: upload=%v download=%v A upload=%v", upload, download, narrow)
	}
	waitFor(t, func() bool {
		counters := m.Stats()
		return len(counters) == 1 && counters[0].ID == "a" && counters[0].RX == 250000 && counters[0].TX == 250000
	}, time.Second)
}

// Use a virtual clock for exact drop boundaries. This separates loss caused
// by shaping from OS socket buffers, packet coalescing, and CI scheduling.
func TestUDPShapingIndependentBudgets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := makeCeilings(8, 4)
		a, b := newFlow(limits, 2, 0, nil), newFlow(limits, 0, 0, nil)
		start := time.Now()
		// 10ms initial allowance: Node 10,000/5,000 bytes, A 2,500 up.
		if !a.up.packet(2000) || a.up.packet(1000) || !a.up.packet(500) {
			t.Fatal("listener fails to reject a whole datagram without truncating it")
		}
		if b.up.packet(7501) || !b.up.packet(7500) || b.up.packet(1) {
			t.Fatal("another listener escaped the shared upload cap")
		}
		if !a.down.packet(5000) || b.down.packet(1) || !time.Now().Equal(start) {
			t.Fatal("download budget not independent or an excess datagram blocked")
		}
		time.Sleep(4 * time.Millisecond)
		if !a.up.packet(1000) || a.up.packet(1) || !b.up.packet(3000) || !b.down.packet(2000) || a.down.packet(1) {
			t.Fatal("incorrect refill or no recovery after burst")
		}
	})
}

// Inject a small burst capacity to force a repeatable shortage at the
// real UDP socket. The smaller following marker must still be forwarded.
func TestUDPShapingDropsWholeDatagram(t *testing.T) {
	m := manager(t, Options{})
	a := rule(t, "a", echo(t))
	a.NodeUpMbps, a.DownMbps = 8, 4
	apply(t, m, a)
	c := dial(t, "udp4", endpoint(a))
	defer c.Close()
	if err := roundtrip(c, []byte("warm")); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	f := m.running[a.ID].flow
	m.mu.Unlock()
	const size = 1024
	burst := bytes.Repeat([]byte{'x'}, size)
	check := func(marker string) {
		t.Helper()
		if _, err := c.Write(burst); err != nil {
			t.Fatal(err)
		}
		if err := roundtrip(c, []byte(marker)); err != nil {
			t.Fatal(err)
		}
	}
	f.up.node.SetBurst(128)
	check("up")
	f.up.node.SetBurst(maxDatagram)
	time.Sleep(10 * time.Millisecond) // allow the larger bucket to refill
	f.down.listener.SetBurst(128)
	check("down")
	f.down.listener.SetBurst(maxDatagram)
	time.Sleep(10 * time.Millisecond)
	if err := roundtrip(c, burst); err != nil {
		t.Fatal(err)
	}
	const markers = uint64(len("warm") + len("up") + len("down"))
	waitFor(t, func() bool {
		counts := m.Stats()
		return len(counts) == 1 && counts[0].RX == 2*size+markers && counts[0].TX == size+markers
	}, time.Second)
}
