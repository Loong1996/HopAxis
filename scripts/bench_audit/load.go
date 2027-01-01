//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type observation struct {
	Opened, Closed, Unmatched int
	Upload, Download          uint64
	LagMS                     int64
}
type mix struct {
	BulkBytes    uint64
	BulkSeconds  float64
	ShortSuccess int
	ShortP95us   int64
}
type checkpoint struct {
	Seconds                               float64
	Persisted, Pending, Gaps, ArchiveLive int64
}
type sample struct {
	Before, After             map[string]flow
	Checkpoints               []checkpoint `json:",omitempty"`
	Mixed                     *mix         `json:",omitempty"`
	Name, Protocol            string
	StartMS                   int64
	Seconds, DrainSeconds     float64
	Sessions, Success, Failed int
	Bytes                     uint64
	P50us, P95us, P99us       int64
	Start, End, Peak, Settled snapshot
	Observed                  map[string]observation
}
type load struct {
	name, network            string
	parallel, block, n, rate int
	duration                 time.Duration
	reconnect                bool
}
type response struct {
	sessions, success, failed int
	us                        []int64
}

func (p load) measure(batch *sample) {
	start := time.Now()
	batch.StartMS = start.UnixMilli()
	var counter atomic.Int64
	var wg sync.WaitGroup
	all := make([]response, p.parallel)
	for i := range p.parallel {
		wg.Go(func() {
			r := &all[i]
			var c net.Conn
			defer func() {
				if c != nil {
					c.Close()
				}
			}()
			buf, got := make([]byte, p.block), make([]byte, p.block)
			for j := range buf {
				buf[j] = byte(j + i)
			}
			for {
				k := counter.Add(1) - 1
				if p.n > 0 && int(k) >= p.n || p.n == 0 && time.Since(start) >= p.duration {
					break
				}
				if p.rate > 0 {
					at := start.Add(time.Duration(k) * time.Second / time.Duration(p.rate))
					if left := time.Until(at); left > 0 {
						time.Sleep(left)
					}
				}
				binary.LittleEndian.PutUint64(buf, uint64(k))
				began := time.Now()
				if c == nil {
					var e error
					c, e = net.DialTimeout(p.network+"4", entry, 2*time.Second)
					if e != nil {
						r.failed++
						continue
					}
					r.sessions++
				}
				if p.network == "udp" {
					c.SetDeadline(time.Now().Add(250 * time.Millisecond))
				} else {
					c.SetDeadline(time.Now().Add(4 * time.Second))
				}
				n, e := c.Write(buf)
				if e == nil && n == len(buf) {
					if p.network == "tcp" {
						n, e = io.ReadFull(c, got)
					} else {
						n, e = c.Read(got)
					}
				}
				elapsed := time.Since(began)
				if e != nil || n != p.block || !bytes.Equal(buf, got) {
					r.failed++
					c.Close()
					c = nil
					continue
				}
				r.success++
				r.us = append(r.us, elapsed.Microseconds())
				if p.reconnect {
					c.Close()
					c = nil
				}
			}
		})
	}
	wg.Wait()
	batch.Seconds = time.Since(start).Seconds()
	var us []int64
	for _, r := range all {
		batch.Sessions += r.sessions
		batch.Success += r.success
		batch.Failed += r.failed
		us = append(us, r.us...)
	}
	batch.Bytes = uint64(p.block) * uint64(batch.Success)
	require(len(us) > 0, "no echoes")
	slices.Sort(us)
	pct := func(v float64) int64 { return us[int(math.Ceil(v*float64(len(us))))-1] }
	batch.P50us, batch.P95us, batch.P99us = pct(.5), pct(.95), pct(.99)
}
func short(name string, count, rate int) load {
	return load{name, "tcp", 32, 1024, count, rate, 0, true}
}
func profileSteps(profile string) []load {
	warm := short("warm", 200, 500)
	if profile == "wire-mtls" || profile == "wire-tcp" {
		return []load{warm, short("cps100", 1000, 100), short("cps1000", 6000, 1000), short("cps10", 100, 10)}
	}
	if profile == "mixed" {
		return []load{warm, {"mixed", "tcp", 4, 128 << 10, 0, 0, 6 * time.Second, false}}
	}
	if profile == "offline" {
		return []load{warm, short("paused", 8000, 800)}
	}
	if profile == "steady" {
		return []load{warm, short("steady", 60000, 1000)}
	}
	if profile == "ramp" {
		steps := []load{warm}
		for _, rate := range []int{250, 500, 1000, 2000, 4000} {
			steps = append(steps, short(fmt.Sprintf("cps%d", rate), 8*rate, rate))
		}
		return steps
	}
	d, burst := 4, 12000
	if profile == "smoke" {
		d, burst = 1, 900
	}
	return []load{
		warm, {"tcp-rtt", "tcp", 1, 256, 4000 * d, 0, 0, false},
		{"bulk", "tcp", 8, 128 << 10, 0, 0, time.Duration(d) * time.Second, false},
		short("cps500", 500*d, 500), short("cps2000", 2000*d, 2000),
		short("burst", burst, 0),
		{"udp", "udp", 12, 1200, 10000 * d, 10000, 0, false},
	}
}

func (l *lab) run(profile string) {
	var expected int64
	for _, p := range profileSteps(profile) {
		time.Sleep(150 * time.Millisecond)
		s := &sample{Name: p.name, Protocol: p.network, Observed: map[string]observation{}}
		l.phases = append(l.phases, s)
		offline := p.name == "paused"
		s.Start = l.snapshot()
		s.Peak = s.Start
		s.Before = takeWire()
		if offline {
			check(l.ctl.Process.Signal(syscall.SIGSTOP))
		}
		done := make(chan struct{})
		joined := make(chan struct{})
		go func() {
			defer close(joined)
			began := time.Now()
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					v := l.snapshot()
					s.Peak.merge(v)
					if p.name == "steady" && time.Since(began) >= time.Duration(len(s.Checkpoints)+1)*10*time.Second {
						s.Checkpoints = append(s.Checkpoints, checkpoint{
							Seconds: time.Since(began).Seconds(), Persisted: v.Persisted - s.Start.Persisted,
							Pending: v.Pending, Gaps: v.Gaps - s.Start.Gaps, ArchiveLive: v.Archive.Live,
						})
					}
				case <-done:
					return
				}
			}
		}()
		if p.name == "mixed" {
			// The byte and session cross-check covers both simultaneous loads.
			// Keep their latency distributions separate.
			var extra sample
			var wg sync.WaitGroup
			wg.Go(func() { short("mixed-short", 6000, 1000).measure(&extra) })
			p.measure(s)
			wg.Wait()
			s.Mixed = &mix{s.Bytes, s.Seconds, extra.Success, extra.P95us}
			s.StartMS = min(s.StartMS, extra.StartMS)
			s.Seconds = max(s.Seconds, extra.Seconds)
			s.Sessions += extra.Sessions
			s.Bytes += extra.Bytes
			s.Failed += extra.Failed
		} else {
			p.measure(s)
		}
		end := time.Now()
		s.End = l.snapshot()
		expected += int64(2 * s.Sessions * len(l.sites))
		if offline {
			check(l.ctl.Process.Signal(syscall.SIGCONT))
		}
		if p.network == "udp" {
			// Releasing the rule closes the otherwise idle UDP sessions.
			l.cfg.Services[0].Disabled = true
			l.apply()
		}
		if l.db != nil {
			for {
				totals := l.snapshot()
				if totals.Persisted >= expected && totals.Pending == 0 {
					break
				}
				if time.Since(end) > 90*time.Second {
					break
				}
				if time.Since(end) > 2*time.Second && totals.Pending == 0 && totals.Gaps > 0 {
					break
				}
				time.Sleep(80 * time.Millisecond)
			}
		}
		s.DrainSeconds = time.Since(end).Seconds()
		if left := time.Until(end.Add(750 * time.Millisecond)); len(probes) > 0 && left > 0 {
			time.Sleep(left)
		}
		s.After = takeWire()
		close(done)
		<-joined
		s.Settled = l.snapshot()
		s.Peak.merge(s.End)
		s.Peak.merge(s.Settled)
		ops, p95 := s.Success, s.P95us
		if s.Mixed != nil {
			ops, p95 = s.Mixed.ShortSuccess, s.Mixed.ShortP95us
		}
		fmt.Fprintf(os.Stderr, "%s/%s %.3fs %.1f ops/s RTT95=%d us fail=%d backlog=%d drain=%.2fs saved=%d/%d db=%.1fMiB\n",
			l.mode, p.name, s.Seconds, float64(ops)/s.Seconds, p95, s.Failed, s.Peak.Pending,
			s.DrainSeconds, s.Settled.Persisted, expected, float64(s.Settled.Archive.Live)/(1<<20))
		require(s.Settled.Persisted >= expected || s.Settled.Gaps > 0, "unaccounted events")
	}
}
