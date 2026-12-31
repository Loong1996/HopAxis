package driver

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Opt-in loopback comparison. Run the forwarder separately so its CPU
// and RSS exclude both ends of the benchmark, including payload checks.
const comparisonRealm = "/usr/local/bin/realm"

func TestCompareWorker(t *testing.T) {
	mode := os.Getenv("HOPAXIS_COMPARE_WORKER")
	if mode == "" {
		t.Skip("internal subprocess of TestCompareRealm")
	}
	if !slices.Contains([]string{"native", "meter", "managed", "managed-meter"}, mode) {
		t.Fatal("unknown test case")
	}
	var port int
	if n, err := fmt.Fscan(os.Stdin, &port); n != 1 || err != nil || port < 1024 || port > 65535 {
		t.Fatal("invalid loopback destination")
	}
	entry := rule(t, "benchmark", fmt.Sprintf("127.0.0.1:%d", port))
	entry.Meter = strings.HasSuffix(mode, "meter")
	opt := Options{}
	if strings.HasPrefix(mode, "managed") {
		entry.Driver = "realm"
		opt.RealmPath = comparisonRealm
	}
	m := manager(t, opt)
	apply(t, m, entry)
	child := 0
	m.mu.Lock()
	if proc := m.running[entry.ID].child; proc != nil {
		child = proc.cmd.Process.Pid
	}
	m.mu.Unlock()
	if (child != 0) != (entry.Driver == "realm") {
		t.Fatal("unexpected forwarder")
	}
	fmt.Println("READY", entry.Port, child)
	if _, e := io.Copy(io.Discard, os.Stdin); e != nil {
		t.Fatal(e)
	}
	if err := m.Health(); err != nil {
		t.Fatal(err)
	}
	if entry.Meter {
		rows := m.Stats()
		if len(rows) != 1 || rows[0].RX == 0 || rows[0].TX == 0 {
			t.Fatal("missing metering")
		}
	}
}

func compareStart(t *testing.T, mode, dest string) (string, []int) {
	t.Helper()
	if mode == "direct" {
		return dest, nil
	}
	_, targetPort, _ := net.SplitHostPort(dest)
	if mode == "realm" {
		p := freePort(t)
		addr := fmt.Sprintf("127.0.0.1:%d", p)
		cmd := exec.Command(comparisonRealm, "-l", addr, "-r", dest, "--udp-timeout", "60", "-u")
		cmd.Env = []string{"TOKIO_WORKER_THREADS=4"}
		cmd.Stderr = os.Stderr
		parentDeathSignal(cmd)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		waitFor(t, func() bool { return ownsSockets(cmd.Process.Pid, p, true, true) }, 4*time.Second)
		return addr, []int{cmd.Process.Pid}
	}
	name, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(name, "-test.run=^TestCompareWorker$", "-test.timeout=60s")
	cmd.Env = []string{"TMPDIR=/tmp", "GOMAXPROCS=4", "HOPAXIS_COMPARE_WORKER=" + mode}
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	parentDeathSignal(cmd)
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	t.Cleanup(func() {
		stdin.Close()
		io.Copy(os.Stderr, reader)
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	if _, err = fmt.Fprintln(stdin, targetPort); err != nil {
		t.Fatal(err)
	}
	line, err := reader.ReadString('\n')
	var port, extra int
	if n, _ := fmt.Sscanf(line, "READY %d %d", &port, &extra); err != nil || n != 2 || port < 1024 || port > 65535 {
		t.Fatal("worker did not start", err, line)
	}
	pids := []int{cmd.Process.Pid}
	if extra > 0 {
		pids = append(pids, extra)
	}
	return fmt.Sprintf("127.0.0.1:%d", port), pids
}

func comparisonTicks(t *testing.T) float64 {
	// Linux AT_CLKTCK. Do not assume the guest uses the host's tick rate.
	data, err := os.ReadFile("/proc/self/auxv")
	if err != nil {
		t.Fatal(err)
	}
	read := func(raw []byte) uint64 {
		if strconv.IntSize == 32 {
			return uint64(binary.NativeEndian.Uint32(raw))
		}
		return binary.NativeEndian.Uint64(raw)
	}
	const n = strconv.IntSize / 8
	for len(data) >= 2*n {
		if read(data) == 17 && read(data[n:]) > 0 {
			return float64(read(data[n:]))
		}
		data = data[2*n:]
	}
	t.Fatal("no CPU tick frequency")
	return 0
}

func comparisonUsage(t *testing.T, pids []int) (cpu, rss int64) {
	for _, pid := range pids {
		row, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if e != nil {
			t.Fatal(e)
		}
		f := strings.Fields(string(row[strings.LastIndexByte(string(row), ')')+1:]))
		if len(f) < 22 || f[0] == "Z" {
			t.Fatal("forwarder stopped")
		}
		v := func(i int) int64 {
			x, err := strconv.ParseInt(f[i-3], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return x
		}
		cpu += v(14) + v(15)
		rss += v(24) * int64(os.Getpagesize())
	}
	return
}

// Sample the loopback namespace before the benchmark client closes its
// socket. A missing echo is not necessarily a loss at the forwarding node.
// Only the named ports are attributed. Reply sockets and helpers are "other".
func udpSocketDrops(t *testing.T, destination, listener, client string) map[string]uint64 {
	t.Helper()
	roles := make(map[string]string)
	for _, pair := range [][2]string{{client, "client"}, {listener, "listener"}, {destination, "destination"}} {
		if pair[0] == "" {
			continue
		}
		addr, e := netip.ParseAddrPort(pair[0])
		if e != nil || !addr.Addr().IsLoopback() {
			t.Fatalf("unexpected benchmark address %q", pair[0])
		}
		roles[fmt.Sprintf("%04X", addr.Port())] = pair[1]
	}
	result := map[string]uint64{"destination": 0, "listener": 0, "client": 0, "other": 0}
	for _, file := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		data, err := os.ReadFile(file)
		if file == "/proc/net/udp6" && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		rows := strings.Split(strings.TrimSpace(string(data)), "\n")
		if !strings.HasSuffix(strings.TrimSpace(rows[0]), "drops") {
			t.Fatalf("%s: missing socket drop counters", file)
		}
		for _, row := range rows[1:] {
			f := strings.Fields(row)
			if len(f) < 13 {
				t.Fatalf("%s: invalid UDP counters", file)
			}
			_, port, ok := strings.Cut(f[1], ":")
			n, err := strconv.ParseUint(f[len(f)-1], 10, 64)
			if !ok || err != nil {
				t.Fatalf("%s: invalid UDP port or drop count", file)
			}
			role := roles[port]
			if role == "" {
				role = "other"
			}
			result[role] += n
		}
	}
	return result
}

func TestCompareRealm(t *testing.T) {
	raw := os.Getenv("HOPAXIS_COMPARE_MS")
	if raw == "" {
		t.Skip("run scripts/bench_realm.py in an isolated Docker network")
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 100 || ms > 5000 {
		t.Fatal("invalid duration")
	}
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) == 0 || slices.ContainsFunc(interfaces, func(i net.Interface) bool { return i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 }) {
		t.Fatal("requires loopback-only network")
	}
	hz := comparisonTicks(t)
	modes := []string{"direct", "native", "realm", "managed", "meter", "managed-meter"}
	if os.Getenv("HOPAXIS_COMPARE_REVERSE") == "1" {
		slices.Reverse(modes)
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			dest := echo(t)
			endpoint, processes := compareStart(t, mode, dest)
			cpuNow := func() time.Duration {
				ticks, _ := comparisonUsage(t, processes)
				return time.Duration(float64(ticks) * float64(time.Second) / hz)
			}
			for _, network := range []string{"tcp", "tcp16", "udp", "udp20"} {
				var row forwardSample
				var drops map[string]uint64
				switch network {
				case "tcp16":
					row = concurrentTCP(t, endpoint, ms, cpuNow)
				case "udp", "udp20":
					batch := benchBatch
					if network == "udp20" {
						batch = 20
					}
					row = withBenchSession(t, endpoint, "udp", ms, func(c net.Conn) forwardSample {
						read := func() map[string]uint64 {
							return udpSocketDrops(t, dest, endpoint, c.LocalAddr().String())
						}
						before := read()
						v := benchUDP(t, c, ms, batch, cpuNow)
						drops = read()
						for key, n := range before {
							if drops[key] < n {
								t.Fatalf("UDP drop counter reset during measurement: %s", key)
							}
							drops[key] -= n
						}
						return v
					})
				default:
					row = benchExchange(t, endpoint, network, ms, benchBatch, cpuNow)
				}
				_, rss := comparisonUsage(t, processes)
				row.Case, row.Network = mode, network
				out, err := json.Marshal(struct {
					forwardSample
					RSS         int64
					SocketDrops map[string]uint64 `json:",omitempty"`
				}{row, rss, drops})
				if err != nil {
					t.Fatal(err)
				}
				fmt.Println("COMPARE", string(out))
			}
		})
	}
}

func concurrentTCP(t *testing.T, addr string, ms int, cpuNow func() time.Duration) forwardSample {
	const streams = 16
	type result struct {
		bytes   int64
		latency []time.Duration
		err     error
	}
	done := make(chan result, streams)
	begin := make(chan struct{})
	var end time.Time
	var peers [streams]net.Conn
	for id := range streams {
		conn := dial(t, "tcp4", addr)
		peers[id] = conn
		defer conn.Close()
		if e := roundtrip(conn, []byte("ready")); e != nil {
			t.Fatal(e)
		}
	}
	for id, conn := range peers {
		conn.SetDeadline(time.Now().Add(time.Duration(ms)*time.Millisecond + 6*time.Second))
		go func() {
			b := bytes.Repeat([]byte{byte(id + 1)}, benchBlock)
			got := make([]byte, len(b))
			var r result
			defer func() { done <- r }()
			<-begin
			for time.Now().Before(end) {
				then := time.Now()
				if _, e := conn.Write(b); e != nil {
					r.err = e
					return
				}
				if _, e := io.ReadFull(conn, got); e != nil {
					r.err = e
					return
				}
				if !bytes.Equal(got, b) {
					r.err = fmt.Errorf("stream %d received wrong block", id)
					return
				}
				r.bytes += int64(len(b))
				if len(r.latency) < 512 {
					r.latency = append(r.latency, time.Since(then))
				}
			}
		}()
	}
	cpu := cpuNow()
	start := time.Now()
	end = start.Add(time.Duration(ms) * time.Millisecond)
	close(begin)
	var r forwardSample
	var samples []time.Duration
	for range streams {
		a := <-done
		if a.err != nil || a.bytes == 0 {
			t.Fatalf("concurrent TCP: bytes=%d err=%v", a.bytes, a.err)
		}
		r.Bytes += a.bytes
		samples = append(samples, a.latency...)
	}
	r.Seconds = time.Since(start).Seconds()
	r.CPUSeconds = (cpuNow() - cpu).Seconds()
	r.latency(samples)
	return r
}
