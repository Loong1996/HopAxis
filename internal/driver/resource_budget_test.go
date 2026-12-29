//go:build darwin || linux

package driver

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Opt in explicitly. A dedicated test process keeps the process-wide samples
// comparable. See docs/resource-budget.md for the traffic and exit criteria.
func budgetDuration(t *testing.T) time.Duration {
	t.Helper()
	value := os.Getenv("HOPAXIS_RESOURCE_SECONDS")
	if value == "" {
		t.Skip("opt-in loopback resource test")
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 2 || seconds > 900 {
		t.Fatal("HOPAXIS_RESOURCE_SECONDS must be in 2..900")
	}
	procs, limit := runtime.GOMAXPROCS(0), debug.SetMemoryLimit(-1)
	runtime.GOMAXPROCS(min(2, procs))
	debug.SetMemoryLimit(min(96<<20, limit))
	t.Cleanup(func() {
		runtime.GOMAXPROCS(procs)
		debug.SetMemoryLimit(limit)
	})
	for _, key := range []string{"PATH", "HOPAXIS_WG_FILE", "HOPAXIS_FXP", "HOPAXIS_NGINX", "HOPAXIS_SOCAT", "HOPAXIS_TRANSPORT_FILE"} {
		t.Setenv(key, "")
	}
	return time.Duration(seconds) * time.Second
}

func TestResourceBudget(t *testing.T) {
	duration := budgetDuration(t)
	idle := os.Getenv("HOPAXIS_RESOURCE_IDLE")
	if idle != "" && idle != "1" {
		t.Fatal("HOPAXIS_RESOURCE_IDLE must be empty or 1")
	}

	a, ix := tunnelPair(t, "both")
	b := rule(t, "limited", echo(t))
	b.Driver, b.Tunnel = "gost", a.Tunnel
	b.UpMbps, b.DownMbps = 6, 8
	a.NodeID, b.NodeID, ix.NodeID = "a", "b", "ix"
	ix.Tunnel.Targets = append(ix.Tunnel.Targets, b.Target)
	nodes := []*Manager{manager(t, Options{}), manager(t, Options{}), manager(t, Options{})}
	base := budgetSnapshot(t, nodes)
	apply(t, nodes[2], ix)
	apply(t, nodes[0], a)
	apply(t, nodes[1], b)
	ready := budgetSnapshot(t, nodes)
	t.Logf("OS=%s/%s Go=%s GOMAXPROCS=%d duration=%s base=%+v ready=%+v",
		runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.GOMAXPROCS(0), duration, base, ready)

	for _, load := range []budgetLoad{
		{"tcp-short", 1, 4096, 25 * time.Millisecond},
		{"tcp-long", 2, 8192, 5 * time.Millisecond},
		{"udp", 2, 1200, 2 * time.Millisecond},
	} {
		load.run(t, nodes, [2]string{endpoint(a), endpoint(b)}, duration)
		if load.name != "udp" {
			budgetRecover(t, nodes, ready, 3*time.Second, load.name)
		} else {
			t.Logf("udp clients closed %+v", budgetSnapshot(t, nodes))
			if idle == "1" {
				budgetRecover(t, nodes, ready, udpIdle+5*time.Second, "udp-idle")
			}
		}
	}
	for _, m := range nodes {
		apply(t, m)
	}
	budgetRecover(t, nodes, base, 3*time.Second, "listeners-removed")
}

// A single unmetered, unshaped client isolates copies on the native TCP
// path and both ends of the TLS Relay. Keep both cases paced identically.
func TestResourceBudgetTCPControl(t *testing.T) {
	duration := budgetDuration(t)
	for _, path := range []string{"native", "tls"} {
		t.Run(path, func(t *testing.T) {
			front := manager(t, Options{})
			nodes := []*Manager{front}
			var entry spec.Listener
			if path == "tls" {
				var ix spec.Listener
				entry, ix = tunnelPair(t, "tcp")
				ix.Meter = false
				nodes = append(nodes, manager(t, Options{}))
				apply(t, nodes[1], ix)
			} else {
				entry = rule(t, "native", echo(t))
				entry.Protocol = "tcp"
			}
			entry.Meter = false
			apply(t, front, entry)
			ready := budgetSnapshot(t, nodes)
			for _, l := range []budgetLoad{
				{"tcp-short", 1, 4096, 25 * time.Millisecond},
				{"tcp-long", 1, 8192, 5 * time.Millisecond},
			} {
				var a, b runtime.MemStats
				runtime.ReadMemStats(&a)
				cpu := benchCPU(t)
				r, elapsed := l.exchange(t.Context(), endpoint(entry), 1, time.Now(), duration)
				cpu = benchCPU(t) - cpu
				runtime.ReadMemStats(&b)
				if r.Errors != 0 || r.Received != r.Attempted || r.Received == 0 ||
					float64(r.Received) < 0.7*float64(duration/l.period) {
					t.Fatalf("%s %s echo failed: %+v", path, l.name, r)
				}
				t.Logf("%s %s echoes=%d Mbps=%.3f CPU=%.2f%% allocatedKiB=%d bytesPerEcho=%d GC=%d",
					path, l.name, r.Received, float64(l.payloadBytes(r.Received))*8/elapsed.Seconds()/1e6,
					100*cpu.Seconds()/elapsed.Seconds(), (b.TotalAlloc-a.TotalAlloc)/1024,
					(b.TotalAlloc-a.TotalAlloc)/uint64(r.Received), b.NumGC-a.NumGC)
				for _, m := range nodes {
					if err := m.Health(); err != nil || len(m.Stats()) != 0 {
						t.Fatalf("unexpected health error or meter: %v", err)
					}
				}
				budgetRecover(t, nodes, ready, 3*time.Second, l.name)
			}
		})
	}
}

type budgetSample struct {
	RSSKiB, HighWaterKiB, HeapKiB    int64
	FD, PipeFD, Goroutines, TCP, UDP int
	QueuedBytes                      int64
}

func budgetSnapshot(t *testing.T, nodes []*Manager) budgetSample {
	t.Helper()
	var s budgetSample
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	s.HighWaterKiB = int64(usage.Maxrss)
	fdPath := "/proc/self/fd"
	if runtime.GOOS == "darwin" {
		s.HighWaterKiB /= 1024
		fdPath = "/dev/fd"
		// Only inspect this test process. Do not inherit service credentials.
		cmd := exec.Command("/bin/ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid()))
		cmd.Env = []string{"LC_ALL=C"}
		raw, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		s.RSSKiB, err = strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		raw, err := os.ReadFile("/proc/self/statm")
		if err != nil {
			t.Fatal(err)
		}
		var pages int64
		if _, err := fmt.Sscan(string(raw), new(int64), &pages); err != nil {
			t.Fatal(err)
		}
		s.RSSKiB = pages * int64(os.Getpagesize()) / 1024
	}
	// Read names only. On Darwin os.ReadDir may try to stat a /dev/fd
	// entry after a short-lived connection has already closed.
	d, err := os.Open(fdPath)
	if err != nil {
		t.Fatal(err)
	}
	fds, err := d.Readdirnames(-1)
	d.Close()
	if err != nil || len(fds) < 2 || s.RSSKiB <= 0 {
		t.Fatalf("unavailable resource samples: fds=%d err=%v rss=%d", len(fds), err, s.RSSKiB)
	}
	s.FD = len(fds) - 1 // exclude the directory opened to collect this sample
	if runtime.GOOS == "linux" {
		for _, fd := range fds {
			target, err := os.Readlink(fdPath + "/" + fd)
			if err == nil && strings.HasPrefix(target, "pipe:[") {
				s.PipeFD++
			}
		}
	}
	s.Goroutines = runtime.NumGoroutine()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	s.HeapKiB = int64(mem.HeapAlloc / 1024)
	for _, m := range nodes {
		s.TCP += len(m.slots.tcp)
		s.UDP += len(m.slots.udp)
		s.QueuedBytes += m.slots.queued.Load()
	}
	if max(s.HighWaterKiB, s.RSSKiB) > 160*1024 || s.FD > 128 || s.Goroutines > 160 {
		t.Fatalf("resource ceiling exceeded: %+v", s)
	}
	return s
}

func budgetRecover(t *testing.T, nodes []*Manager, base budgetSample, timeout time.Duration, label string) {
	t.Helper()
	maxRSS := base.RSSKiB + 32*1024
	// Race builds keep additional shadow memory outside the Go heap.
	// Keep the same overall process ceiling, FD and session checks.
	if build, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range build.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				maxRSS += 32 * 1024
			}
		}
	}
	start := time.Now()
	flushed := false
	for {
		s := budgetSnapshot(t, nodes)
		if s.TCP == 0 && s.UDP == 0 && s.QueuedBytes == 0 &&
			s.Goroutines <= base.Goroutines+1 && s.RSSKiB <= maxRSS {
			if s.FD <= base.FD {
				t.Logf("%s recovered in %v %+v", label, time.Since(start), s)
				return
			}
			// On Linux TCP-to-TCP io.Copy (including the echo endpoint)
			// caches splice pipes in a sync.Pool. Log actual idle usage,
			// then verify the excess really goes away after pool eviction.
			if !flushed && s.FD-base.FD == s.PipeFD-base.PipeFD {
				t.Logf("%s idle before splice pipe collection %+v", label, s)
				runtime.GC()
				runtime.GC()
				flushed = true
			}
		}
		if time.Since(start) >= timeout {
			t.Fatalf("%s recovery timeout: base=%+v now=%+v", label, base, s)
		}
		time.Sleep(min(250*time.Millisecond, timeout/50))
	}
}

type budgetLoad struct {
	name          string
	streams, size int
	period        time.Duration
}

func (l budgetLoad) payloadBytes(count int) uint64 {
	// A 900 s run can exceed 2 GiB per entry on 32-bit Linux.
	return uint64(count) * uint64(l.size)
}

type budgetResult struct {
	Attempted, Received, Errors               int
	RX, TX                                    uint64
	Mbps, MinWindowMbps, MissingPct, ErrorPct float64
	FirstError                                string `json:",omitempty"`
}

func (r *budgetResult) fail(err error) {
	r.Errors++
	if r.FirstError == "" {
		r.FirstError = err.Error()
	}
}

type budgetPhase struct {
	Name                                          string
	Seconds, WallSeconds, CPUSeconds, CPUPercent  float64
	Samples, Windows, PeakFD, PeakGoroutines      int
	AllocatedKiB                                  uint64
	GCs                                           uint32
	SteadyRSSKiB, PeakRSSKiB, ProcessHighWaterKiB int64
	Entries                                       [2]budgetResult
	IXRX, IXTX                                    uint64
}

func budgetMeters(t *testing.T, nodes []*Manager) []spec.Counter {
	t.Helper()
	out := make([]spec.Counter, len(nodes))
	for i, m := range nodes {
		if err := m.Health(); err != nil {
			t.Fatal(err)
		}
		c := m.Stats()
		if len(c) != 1 || c[0].Epoch == "" || c[0].Incomplete {
			t.Fatalf("node %d missing complete meter", i)
		}
		out[i] = c[0]
	}
	return out
}

func (l budgetLoad) run(t *testing.T, nodes []*Manager, addresses [2]string, duration time.Duration) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	before := budgetMeters(t, nodes)
	p := budgetPhase{Name: l.name}
	type response struct {
		entry int
		budgetResult
		active time.Duration
	}
	done := make(chan response, l.streams*len(addresses))
	var memStart, memEnd runtime.MemStats
	runtime.ReadMemStats(&memStart)
	cpu := benchCPU(t)
	start := time.Now()
	previous, previousAt := before, start
	for i, addr := range addresses {
		for j := range l.streams {
			go func() {
				r, active := l.exchange(ctx, addr, byte(i*l.streams+j), start, duration)
				done <- response{i, r, active}
			}()
		}
	}
	var rss []int64
	// Avoid sampling the same point in every 25 ms connect/close cycle.
	tick := time.NewTicker(247 * time.Millisecond)
	defer tick.Stop()
	for pending := cap(done); pending > 0; {
		select {
		case <-tick.C:
			if time.Since(start) < duration {
				s := budgetSnapshot(t, nodes)
				rss = append(rss, s.RSSKiB)
				p.PeakFD = max(p.PeakFD, s.FD)
				p.PeakGoroutines = max(p.PeakGoroutines, s.Goroutines)
				p.PeakRSSKiB = max(p.PeakRSSKiB, s.RSSKiB)
				if len(rss)%4 == 0 {
					current := budgetMeters(t, nodes)
					now := time.Now()
					for i := range p.Entries {
						if current[i].Epoch != previous[i].Epoch || current[i].TX < previous[i].TX {
							t.Fatalf("%s entry %d meter reset during load", l.name, i)
						}
						mbps := float64(current[i].TX-previous[i].TX) * 8 / now.Sub(previousAt).Seconds() / 1e6
						r := &p.Entries[i]
						if p.Windows == 0 || mbps < r.MinWindowMbps {
							r.MinWindowMbps = mbps
						}
					}
					p.Windows++
					previous, previousAt = current, now
				}
			}
		case result := <-done:
			pending--
			r := &p.Entries[result.entry]
			r.Attempted += result.Attempted
			r.Received += result.Received
			r.Errors += result.Errors
			if r.FirstError == "" {
				r.FirstError = result.FirstError
			}
			p.Seconds = max(p.Seconds, result.active.Seconds())
		}
	}
	p.WallSeconds = time.Since(start).Seconds()
	p.CPUSeconds = (benchCPU(t) - cpu).Seconds()
	p.CPUPercent = 100 * p.CPUSeconds / p.WallSeconds
	runtime.ReadMemStats(&memEnd)
	p.AllocatedKiB = (memEnd.TotalAlloc - memStart.TotalAlloc) / 1024
	p.GCs = memEnd.NumGC - memStart.NumGC
	p.ProcessHighWaterKiB = budgetSnapshot(t, nodes).HighWaterKiB
	p.Samples = len(rss)
	if p.Samples < 4 || p.Seconds <= 0 {
		t.Fatalf("%s insufficient samples: %+v", l.name, p)
	}
	steady := rss[len(rss)/2:]
	slices.Sort(steady)
	p.SteadyRSSKiB = steady[len(steady)/2]

	// The final client read can race with the corresponding meter increment.
	var after []spec.Counter
	for end := time.Now().Add(time.Second); ; {
		after = budgetMeters(t, nodes)
		complete := true
		for i, r := range p.Entries {
			complete = complete && after[i].TX >= before[i].TX+l.payloadBytes(r.Received)
		}
		if complete || time.Now().After(end) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for i, c := range after {
		if c.Epoch != before[i].Epoch || c.RX < before[i].RX || c.TX < before[i].TX {
			t.Fatalf("%s node %d meter reset", l.name, i)
		}
	}
	p.IXRX, p.IXTX = after[2].RX-before[2].RX, after[2].TX-before[2].TX
	for i := range p.Entries {
		r := &p.Entries[i]
		r.RX, r.TX = after[i].RX-before[i].RX, after[i].TX-before[i].TX
		r.Mbps = float64(l.payloadBytes(r.Received)) * 8 / p.Seconds / 1e6
		r.MissingPct = 100 * float64(r.Attempted-r.Received) / float64(max(1, r.Attempted))
		r.ErrorPct = 100 * float64(r.Errors) / float64(max(1, r.Attempted))
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("RESOURCE_PHASE", string(data))
	if p.CPUPercent > 160 || p.IXRX <= p.Entries[0].RX+p.Entries[1].RX || p.IXTX <= p.Entries[0].TX+p.Entries[1].TX {
		t.Errorf("%s CPU or IX accounting outside budget", l.name)
	}
	for i, r := range p.Entries {
		want := l.payloadBytes(r.Received)
		shaped := i == 1 && l.name != "tcp-short"
		if r.Errors != 0 || r.Received == 0 || r.RX != want || r.TX != want ||
			(!(shaped && l.name == "udp") && r.MissingPct != 0) {
			t.Errorf("%s entry %d echo or meter mismatch: %+v", l.name, i, r)
		}
		offered := float64(l.size*l.streams) * 8 / l.period.Seconds() / 1e6
		if shaped {
			offered = 6
			// Account for one full token bucket even on a warm listener.
			if r.Mbps < 4.5 || r.Mbps > 6+float64(maxDatagram)*8/p.Seconds/1e6 ||
				(l.name == "udp" && r.MissingPct <= 0) {
				t.Errorf("%s entry %d shaping outside budget: %+v", l.name, i, r)
			}
		} else if r.Mbps < 0.7*offered {
			t.Errorf("%s entry %d below 70%% of %.2f Mbit/s", l.name, i, offered)
		}
		if r.MinWindowMbps < 0.5*offered {
			t.Errorf("%s entry %d throughput stalled, minimum window %.2f Mbit/s", l.name, i, r.MinWindowMbps)
		}
	}
}

func (l budgetLoad) exchange(ctx context.Context, addr string, id byte, start time.Time, duration time.Duration) (budgetResult, time.Duration) {
	var r budgetResult
	payload := bytes.Repeat([]byte{id}, l.size)
	reply := make([]byte, l.size)
	netw := "tcp4"
	if l.name == "udp" {
		netw = "udp4"
	}
	var conn net.Conn
	var udpDone chan budgetResult
	dialer := net.Dialer{Timeout: 2 * time.Second}
	ticker := time.NewTicker(l.period)
	defer ticker.Stop()
	for time.Since(start) < duration && ctx.Err() == nil {
		r.Attempted++
		if conn == nil {
			var err error
			conn, err = dialer.DialContext(ctx, netw, addr)
			if err != nil {
				r.fail(err)
				break
			}
			if netw == "udp4" {
				udpDone = make(chan budgetResult, 1)
				go l.receiveUDP(conn, id, int(duration/l.period)+2, udpDone)
			}
		}
		binary.BigEndian.PutUint32(payload, uint32(r.Attempted))
		if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			r.fail(err)
			break
		}
		if n, err := conn.Write(payload); err != nil || n != len(payload) {
			r.fail(fmt.Errorf("write %d: %v", n, err))
			break
		}
		if netw == "tcp4" {
			if _, err := io.ReadFull(conn, reply); err != nil {
				r.fail(err)
				break
			}
			if !bytes.Equal(reply, payload) {
				r.fail(fmt.Errorf("incorrect TCP echo"))
				break
			}
			r.Received++
			if l.name == "tcp-short" {
				conn.Close()
				conn = nil
			}
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	active := time.Since(start)
	if udpDone != nil {
		if err := conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
			r.fail(err)
			conn.Close()
		}
		got := <-udpDone
		r.Received = got.Received
		if got.Errors > 0 {
			r.fail(fmt.Errorf("UDP read: %s", got.FirstError))
		}
		if got.Attempted > r.Attempted {
			r.fail(fmt.Errorf("unexpected UDP sequence %d", got.Attempted))
		}
	}
	if conn != nil {
		conn.Close()
	}
	return r, active
}

func (l budgetLoad) receiveUDP(c net.Conn, id byte, count int, done chan<- budgetResult) {
	var r budgetResult
	defer func() { done <- r }()
	seen := make([]bool, count)
	payload := bytes.Repeat([]byte{id}, l.size)
	buf := make([]byte, l.size+1)
	for {
		n, err := c.Read(buf)
		if err != nil {
			if !os.IsTimeout(err) {
				r.fail(err)
			}
			return
		}
		seq := int(binary.BigEndian.Uint32(buf))
		if n != l.size || seq <= 0 || seq >= len(seen) || seen[seq] || !bytes.Equal(payload[4:], buf[4:n]) {
			r.fail(fmt.Errorf("invalid or duplicate UDP echo size=%d seq=%d", n, seq))
			return
		}
		seen[seq] = true
		r.Attempted = max(r.Attempted, seq)
		r.Received++
	}
}
