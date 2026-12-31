//go:build darwin || linux

package driver

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	benchBlock  = 32 << 10
	benchPacket = 1200
	benchBatch  = 5 // packets per millisecond
)

// Run explicitly via scripts/bench_forward.py. Keep the usual test suite fast.
func TestForwardBenchmark(t *testing.T) {
	value := os.Getenv("HOPAXIS_BENCH_MS")
	if value == "" {
		t.Skip("opt-in loopback benchmark")
	}
	ms, err := strconv.Atoi(value)
	if err != nil || ms < 100 || ms > 3000 {
		t.Fatal("expected 100..3000 ms")
	}
	// Do not discover external drivers or open a configured private network.
	for _, key := range []string{"PATH", "HOPAXIS_WG_FILE", "HOPAXIS_FXP", "HOPAXIS_NGINX", "HOPAXIS_SOCAT"} {
		t.Setenv(key, "")
	}
	for _, name := range []string{"direct", "native", "meter", "limit", "pool", "gost"} {
		t.Run(name, func(t *testing.T) {
			addr, m := benchRoute(t, name)
			var measured uint64
			for _, network := range []string{"tcp", "udp"} {
				t.Run(network, func(t *testing.T) {
					r := benchExchange(t, addr, network, ms, benchBatch, func() time.Duration { return benchCPU(t) })
					r.Case, r.Network = name, network
					measured += uint64(r.Bytes)
					if m != nil {
						if err := m.Health(); err != nil {
							t.Fatal(err)
						}
						if name == "meter" {
							// The final write may have returned to the client
							// just before the driver increments its counter.
							waitFor(t, func() bool {
								stats := m.Stats()
								return len(stats) == 1 && stats[0].RX >= measured && stats[0].TX >= measured
							}, time.Second)
						} else if len(m.Stats()) != 0 {
							t.Fatal("unexpected meter")
						}
					}
					data, err := json.Marshal(r)
					if err != nil {
						t.Fatal(err)
					}
					fmt.Println("FORWARD_SAMPLE", string(data))
				})
			}
		})
	}
}

func benchExchange(t *testing.T, addr, network string, ms, batch int, cpuNow func() time.Duration) forwardSample {
	return withBenchSession(t, addr, network, ms, func(c net.Conn) forwardSample {
		if network == "tcp" {
			return benchTCP(t, c, time.Duration(ms)*time.Millisecond, cpuNow)
		}
		return benchUDP(t, c, ms, batch, cpuNow)
	})
}

func withBenchSession(t *testing.T, addr, network string, ms int, measure func(net.Conn) forwardSample) forwardSample {
	t.Helper()
	// Use a fresh session for the load. This also exercises the
	// second destination in the round-robin case.
	warm := dial(t, network+"4", addr)
	defer warm.Close()
	if err := roundtrip(warm, []byte("probe")); err != nil {
		t.Fatal(err)
	}
	c := dial(t, network+"4", addr)
	defer c.Close()
	if err := roundtrip(c, []byte("warm")); err != nil {
		t.Fatal(err)
	}
	duration := time.Duration(ms) * time.Millisecond
	if err := c.SetDeadline(time.Now().Add(duration + 5*time.Second)); err != nil {
		t.Fatal(err)
	}
	return measure(c)
}

func benchRoute(t *testing.T, name string) (string, *Manager) {
	if name == "direct" {
		return echo(t), nil
	}
	var entry spec.Listener
	if name == "gost" {
		front, ix := tunnelPair(t, "both")
		ix.Meter = false
		apply(t, manager(t, Options{}), ix)
		entry = front
	} else {
		entry = rule(t, "front", echo(t))
		switch name {
		case "limit":
			entry.UpMbps, entry.DownMbps = 24, 24
		case "pool":
			entry.Targets = &spec.TargetPool{Strategy: "round_robin", Addresses: []string{entry.Target, echo(t)}}
		case "meter", "native":
		default:
			t.Fatal("unknown route", name)
		}
	}
	entry.Meter = name == "meter"
	m := manager(t, Options{})
	apply(t, m, entry)
	return endpoint(entry), m
}

type forwardSample struct {
	Case, Network                          string
	Bytes                                  int64
	SentPackets, ReceivedPackets, RTTCount int
	Seconds, CPUSeconds, P50us, P95us      float64
}

func benchCPU(t *testing.T) time.Duration {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

func (r *forwardSample) latency(samples []time.Duration) {
	slices.Sort(samples)
	r.RTTCount = len(samples)
	r.P50us = float64(samples[(len(samples)*50-1)/100]) / 1000
	r.P95us = float64(samples[(len(samples)*95-1)/100]) / 1000
}

func TestForwardSampleLatency(t *testing.T) {
	var r forwardSample
	var samples []time.Duration
	for i := 20; i > 0; i-- {
		samples = append(samples, time.Duration(i)*time.Microsecond)
	}
	r.latency(samples)
	if r.RTTCount != 20 || r.P50us != 10 || r.P95us != 19 {
		t.Fatal(r)
	}
	r.latency([]time.Duration{500 * time.Nanosecond})
	if r.RTTCount != 1 || r.P50us != 0.5 || r.P95us != 0.5 {
		t.Fatal(r)
	}
}

func benchTCP(t *testing.T, c net.Conn, duration time.Duration, cpuNow func() time.Duration) forwardSample {
	var r forwardSample
	probe := bytes.Repeat([]byte{0x55}, 64)
	latency := make([]time.Duration, 200)
	for i := range latency {
		start := time.Now()
		if err := roundtrip(c, probe); err != nil {
			t.Fatal(err)
		}
		latency[i] = time.Since(start)
	}
	r.latency(latency)
	block := bytes.Repeat([]byte{0xac}, benchBlock)
	buf := make([]byte, len(block))
	// Bound the backlog to eight blocks even when the limiter is active.
	pending := make(chan struct{}, 7)
	var writeErr error
	cpu := cpuNow()
	start := time.Now()
	go func() {
		defer close(pending)
		for time.Since(start) < duration {
			select {
			case pending <- struct{}{}:
			case <-t.Context().Done():
				return
			}
			if _, err := c.Write(block); err != nil {
				writeErr = err
				c.Close()
				return
			}
		}
	}()
	for range pending {
		if _, err := io.ReadFull(c, buf); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(block, buf) {
			t.Fatal("incorrect TCP echo")
		}
		r.Bytes += int64(len(buf))
	}
	r.Seconds = time.Since(start).Seconds()
	r.CPUSeconds = (cpuNow() - cpu).Seconds()
	if writeErr != nil || r.Bytes == 0 {
		t.Fatal("TCP write failed", writeErr)
	}
	return r
}

func benchUDP(t *testing.T, c net.Conn, ms, batch int, cpuNow func() time.Duration) forwardSample {
	r := forwardSample{SentPackets: ms * batch}
	sent := make([]time.Duration, r.SentPackets)
	arrived := make([]time.Duration, r.SentPackets)
	done := make(chan error, 1)
	packet := make([]byte, benchPacket)
	cpu := cpuNow()
	start := time.Now()
	go func() {
		var buf [benchPacket + 1]byte
		var payload [benchPacket - 4]byte
		for {
			n, err := c.Read(buf[:])
			now := time.Since(start)
			if err != nil {
				done <- err
				return
			}
			id := binary.BigEndian.Uint32(buf[:])
			if n != benchPacket || id >= uint32(len(arrived)) || !bytes.Equal(buf[4:n], payload[:]) {
				done <- fmt.Errorf("invalid UDP echo: length %d, id %d", n, id)
				return
			}
			if arrived[id] != 0 {
				done <- fmt.Errorf("duplicate UDP echo: id %d", id)
				return
			}
			arrived[id] = now
		}
	}()
	for i := range sent {
		if i%batch == 0 {
			time.Sleep(time.Until(start.Add(time.Duration(i/batch) * time.Millisecond)))
		}
		binary.BigEndian.PutUint32(packet, uint32(i))
		sent[i] = time.Since(start)
		if _, err := c.Write(packet); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(time.Until(start.Add(time.Duration(ms) * time.Millisecond)))
	r.Seconds = time.Since(start).Seconds()
	r.CPUSeconds = (cpuNow() - cpu).Seconds()
	if err := c.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !os.IsTimeout(err) {
		t.Fatal(err)
	}
	var latency []time.Duration
	for i, at := range arrived {
		if at != 0 {
			latency = append(latency, at-sent[i])
		}
	}
	if len(latency) == 0 {
		t.Fatal("no UDP replies under load")
	}
	r.latency(latency)
	r.ReceivedPackets = len(latency)
	r.Bytes = int64(len(latency)) * benchPacket
	return r
}
