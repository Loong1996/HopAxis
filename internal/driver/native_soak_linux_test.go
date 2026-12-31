package driver

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math/bits"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Opt-in. The parent owns the clients and echo destination. Only the
// forwarding subprocess is included in FD, RSS, goroutine and CPU samples.
type soakReadout struct {
	Port                   int
	RX, TX                 uint64
	TCP, UDP, Goroutines   int
	Queued                 int64
	HeapUsed, HeapReserved uint64
}

func requireLoopback(t *testing.T) {
	t.Helper()
	links, e := net.Interfaces()
	if e != nil || len(links) == 0 || slices.ContainsFunc(links, func(n net.Interface) bool { return n.Flags&net.FlagUp != 0 && n.Flags&net.FlagLoopback == 0 }) {
		t.Fatal("requires a loopback-only test container")
	}
}

func TestNativeSoakWorker(t *testing.T) {
	if os.Getenv("HOPAXIS_SOAK_CHILD") != "meter" {
		t.Skip("subprocess of TestNativeSteadyState")
	}
	requireLoopback(t)
	in := bufio.NewReader(os.Stdin)
	var port int
	if _, e := fmt.Fscan(in, &port); e != nil || port < 1024 || port > 65535 {
		t.Fatal("missing test destination")
	}
	target := "127.0.0.1:" + strconv.Itoa(port)
	a, b := rule(t, "active", target), rule(t, "spare", target)
	m := manager(t, Options{})
	apply(t, m, a)
	for {
		var cmd string
		if _, e := fmt.Fscan(in, &cmd); e == io.EOF {
			return
		} else if e != nil {
			t.Fatal(e)
		}
		switch cmd {
		case "add":
			apply(t, m, a, b)
		case "drop":
			apply(t, m, a)
		case "stats":
		default:
			t.Fatal("unexpected command")
		}
		if e := m.Health(); e != nil {
			t.Fatal(e)
		}
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		v := soakReadout{HeapUsed: mem.HeapAlloc, HeapReserved: mem.HeapSys, Port: a.Port, TCP: len(m.slots.tcp), UDP: len(m.slots.udp), Queued: m.slots.queued.Load(), Goroutines: runtime.NumGoroutine()}
		for _, c := range m.Stats() {
			if c.ID == a.ID {
				v.RX += c.RX
				v.TX += c.TX
			}
		}
		if e := json.NewEncoder(os.Stdout).Encode(v); e != nil {
			t.Fatal(e)
		}
	}
}

type soakFlow struct {
	count, failed atomic.Uint64
	latency       [32]atomic.Uint64
}

func (f *soakFlow) check(c net.Conn, src, dst []byte, short bool) error {
	start := time.Now()
	if e := c.SetDeadline(start.Add(2 * time.Second)); e != nil {
		return e
	}
	n, e := c.Write(src)
	if e != nil {
		return e
	}
	if n != len(src) {
		return io.ErrShortWrite
	}
	if short {
		if e = c.(*net.TCPConn).CloseWrite(); e != nil {
			return e
		}
	}
	if _, udp := c.(*net.UDPConn); udp {
		// One datagram per request. Reading one extra byte exposes truncation
		// and a short packet must never be combined with a following packet.
		n, e = c.Read(dst[:len(src)+1])
		if e != nil {
			return e
		}
		if n != len(src) {
			return fmt.Errorf("datagram length %d, expected %d", n, len(src))
		}
	} else if _, e = io.ReadFull(c, dst); e != nil {
		return e
	}
	if !bytes.Equal(src, dst) {
		return fmt.Errorf("payload mismatch")
	}
	if short {
		if n, e = c.Read(dst[:1]); n != 0 || e != io.EOF {
			return fmt.Errorf("missing EOF after half-close, n=%d err=%v", n, e)
		}
	}
	f.count.Add(1)
	f.latency[min(31, bits.Len64(uint64(time.Since(start).Microseconds())))].Add(1)
	return nil
}

func (f *soakFlow) summary() map[string]uint64 {
	v := map[string]uint64{"verified": f.count.Load(), "errors": f.failed.Load()}
	var n uint64
	for i := range f.latency {
		n += f.latency[i].Load()
		if n*100 >= f.count.Load()*95 {
			v["p95_below_us"] = 1 << i
			break
		}
	}
	return v
}

func TestNativeSteadyState(t *testing.T) {
	raw := os.Getenv("HOPAXIS_NATIVE_SOAK")
	if raw == "" {
		t.Skip("run scripts/test_native_soak.sh")
	}
	requireLoopback(t)
	seconds, e := strconv.Atoi(raw)
	if e != nil || seconds < 10 || seconds > 86400 {
		t.Fatal("duration must be 10..86400 seconds")
	}
	tcpEcho, udpEcho := localPair(t)
	// All 128 sources can reply in the same scheduler tick. Size the
	// destination socket as well as the forwarder, without changing sysctls.
	tuneUDPReceive(udpEcho)
	_, port, _ := net.SplitHostPort(echoOn(t, tcpEcho, udpEcho))
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	child := exec.Command(exe, "-test.run=^TestNativeSoakWorker$", "-test.timeout="+strconv.Itoa(seconds+120)+"s")
	child.Env = []string{"TMPDIR=/tmp", "GOMAXPROCS=2", "HOPAXIS_SOAK_CHILD=meter"}
	child.Stderr = os.Stderr
	writer, e := child.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	pipe, e := child.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	reader := bufio.NewReader(pipe)
	parentDeathSignal(child)
	if e = child.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		writer.Close()
		io.Copy(os.Stderr, reader)
		if e := child.Wait(); e != nil {
			t.Error(e)
		}
	})
	fmt.Fprintln(writer, port)
	pid := child.Process.Pid
	sample := func(cmd string) soakReadout {
		t.Helper()
		if _, e := fmt.Fprintln(writer, cmd); e != nil {
			t.Fatal(e)
		}
		raw, e := reader.ReadBytes('\n')
		var v soakReadout
		if e != nil || json.Unmarshal(raw, &v) != nil || v.Port == 0 {
			t.Fatalf("worker status %q: %v", raw, e)
		}
		return v
	}
	fd := func() int {
		files, e := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
		if e != nil {
			t.Fatal(e)
		}
		return len(files)
	}
	base := sample("stats")
	addr := "127.0.0.1:" + strconv.Itoa(base.Port)
	dest := "127.0.0.1:" + port
	const tcp, udp, churn = 512, 128, 8
	const frame, packet, tiny = 2048, 1200, 128
	var a, b, c soakFlow
	var wg sync.WaitGroup
	stop := make(chan struct{})
	var once sync.Once
	halt := func() { once.Do(func() { close(stop); wg.Wait() }) }
	defer halt()
	startFD := fd()
	hz := comparisonTicks(t)
	initialCPU, _ := comparisonUsage(t, []int{pid})
	start := time.Now()
	var issue sync.Once
	run := func(id, size int, netw string, short bool, f *soakFlow) {
		buf := bytes.Repeat([]byte{byte(id)}, size)
		dst := make([]byte, len(buf), len(buf)+1)
		binary.BigEndian.PutUint64(buf, uint64(id))
		period := 50 * time.Millisecond
		if short {
			period = 100 * time.Millisecond
		}
		// Spread clients across a period to avoid manufacturing a synchronized burst.
		time.Sleep(time.Duration(id*379%50000) * time.Microsecond)
		tick := time.NewTicker(period)
		defer tick.Stop()
		var conn net.Conn
		defer func() {
			if conn != nil {
				conn.Close()
			}
		}()
		for seq := uint64(1); ; seq++ {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			binary.BigEndian.PutUint64(buf[8:], seq)
			var err error
			if conn == nil {
				conn, err = net.DialTimeout(netw, addr, 2*time.Second)
			}
			if err == nil {
				err = f.check(conn, buf, dst, short)
			}
			if short && conn != nil {
				conn.Close()
				conn = nil
			}
			if err != nil {
				f.failed.Add(1)
				issue.Do(func() { t.Logf("first error network=%s short=%v id=%d seq=%d: %v", netw, short, id, seq, err) })
				if !short {
					return
				}
			}
		}
	}
	for id := range tcp {
		wg.Go(func() { run(id, frame, "tcp4", false, &a) })
	}
	for id := range udp {
		wg.Go(func() { run(id, packet, "udp4", false, &b) })
	}
	for id := range churn {
		wg.Go(func() { run(tcp+id, tiny, "tcp4", true, &c) })
	}
	var peakFD, peakGo, changes int
	var peakRSS int64
	var faults bool
	for at := min(seconds, 10); ; at = min(seconds, at+10) {
		time.Sleep(time.Until(start.Add(time.Duration(at) * time.Second)))
		cmd := "stats"
		if at%30 == 0 {
			cmd = "add"
			if changes%2 != 0 {
				cmd = "drop"
			}
			changes++
		}
		v := sample(cmd)
		cpu, rss := comparisonUsage(t, []int{pid})
		descriptors := fd()
		peakFD = max(peakFD, descriptors)
		peakGo = max(peakGo, v.Goroutines)
		peakRSS = max(peakRSS, rss)
		fmt.Printf("SAMPLE seconds=%d tcp=%d udp=%d short_ok=%d fd=%d goroutines=%d rss=%d heap=%d reserved=%d cpu_s=%.2f queued=%d rx=%d tx=%d\n", at, v.TCP, v.UDP, c.count.Load(), descriptors, v.Goroutines, rss, v.HeapUsed, v.HeapReserved, float64(cpu-initialCPU)/hz, v.Queued, v.RX, v.TX)
		if at == min(seconds, 10) || at == seconds || b.failed.Load() > 0 {
			fmt.Println("UDP_SOCKET_DROPS", udpSocketDrops(t, dest, addr, ""))
		}
		if v.TCP < tcp || v.UDP != udp {
			faults = true
		}
		if at == seconds {
			break
		}
	}
	halt()
	elapsed := time.Since(start).Seconds()
	cpu, _ := comparisonUsage(t, []int{pid})
	expected := a.count.Load()*frame + b.count.Load()*packet + c.count.Load()*tiny
	// Allow inactive NAT-style UDP sessions to reach the Node's real expiry.
	until := time.Now().Add(udpIdle + 8*time.Second)
	done := sample("drop")
	for time.Now().Before(until) && (done.TCP != 0 || done.UDP != 0 || done.Queued != 0 || done.RX != expected || done.TX != expected) {
		time.Sleep(time.Second)
		done = sample("stats")
	}
	fds := fd()
	_, finalRSS := comparisonUsage(t, []int{pid})
	result := map[string]any{"seconds": elapsed, "verified_bytes_each_way": expected, "tcp": a.summary(), "udp": b.summary(), "short": c.summary(),
		"final_rss_bytes": finalRSS, "initial_fd": startFD, "peak_fd": peakFD, "final_fd": fds, "peak_rss_bytes": peakRSS, "peak_goroutines": peakGo, "reloads": changes,
		"cpu_s": float64(cpu-initialCPU) / hz, "final": done}
	out, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("RESULT", string(out))
	if faults || a.failed.Load()+b.failed.Load()+c.failed.Load() != 0 || min(a.count.Load(), b.count.Load(), c.count.Load()) == 0 ||
		done.RX != expected || done.TX != expected || done.UDP != 0 || done.TCP != 0 || done.Queued != 0 || fds > startFD+2 || done.Goroutines > base.Goroutines+4 {
		t.Fatal("native soak did not reconcile sessions, resources or bytes")
	}
}
