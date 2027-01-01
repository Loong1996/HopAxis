package driver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Independent of accounting. Updated by the goroutines that already own a
// connection, without per-packet maps, logging, timers or network requests.
type flowStats struct {
	active, opened, ready, long, longest                           atomic.Uint64
	up, down, upPackets, downPackets, dropped                      atomic.Uint64
	acl, limited, capacity, protocol, dial, timeouts, setup, empty atomic.Uint64
	firstUS, dialUS                                                atomic.Uint64
	last                                                           atomic.Int64
	dirty                                                          atomic.Bool
	urgent                                                         atomic.Bool
	lastUp, lastDown                                               uint64    // Manager.mu
	lastReport                                                     time.Time // Manager.mu
}

var flowErrors = [...]string{"", "acl", "limit", "capacity", "protocol", "dial", "timeout", "setup", "queue", "empty"}

func (m *flowStats) failure(code string) {
	switch code {
	case "acl":
		m.acl.Add(1)
	case "limit":
		m.limited.Add(1)
	case "capacity":
		m.capacity.Add(1)
	case "protocol":
		m.protocol.Add(1)
	case "dial":
		m.dial.Add(1)
	case "timeout":
		m.timeouts.Add(1)
	case "setup":
		m.setup.Add(1)
	case "queue":
		m.dropped.Add(1)
	case "empty":
		m.empty.Add(1)
	default:
		return
	}
	m.urgent.Store(true)
	m.last.Store(time.Now().Unix()<<4 | int64(slices.Index(flowErrors[:], code)))
	m.changed()
}
func (m *flowStats) changed() {
	if !m.dirty.Load() {
		m.dirty.Store(true)
	}
}
func (m *flowStats) failedDial(err error) {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
		m.failure("timeout")
	} else if !errors.Is(err, context.Canceled) {
		m.failure("dial")
	}
}

type streamSample struct {
	audit         *observation
	stats         *flowStats
	start         time.Time
	upload, reply atomic.Bool
}

func (m *flowStats) begin() *streamSample {
	m.opened.Add(1)
	m.active.Add(1)
	m.changed()
	return &streamSample{stats: m, start: time.Now()}
}
func (s *streamSample) connected() {
	s.stats.ready.Add(1)
	s.stats.dialUS.Store(uint64(max(1, time.Since(s.start).Microseconds())))
	s.stats.changed()
}
func (s *streamSample) add(down bool, n int) {
	if s == nil || n <= 0 {
		return
	}
	s.audit.add(down, int64(n))
	if down {
		s.stats.down.Add(uint64(n))
		if !s.reply.Load() && s.reply.CompareAndSwap(false, true) {
			s.stats.firstUS.Store(uint64(max(1, time.Since(s.start).Microseconds())))
		}
	} else {
		s.stats.up.Add(uint64(n))
		if !s.upload.Load() {
			s.upload.Store(true)
		}
	}
	s.stats.changed()
}
func (s *streamSample) finish() {
	m := s.stats
	m.active.Add(^uint64(0))
	d := uint64(time.Since(s.start).Milliseconds())
	if d >= 60000 {
		m.long.Add(1)
	}
	for old := m.longest.Load(); d > old && !m.longest.CompareAndSwap(old, d); old = m.longest.Load() {
	}
	if s.upload.Load() && !s.reply.Load() {
		m.failure("empty")
	}
	m.changed()
}

// An idle TCP peer may not send even a single byte. Do not hold one
// streamChunk per direction until the peer writes or disconnects.
var firstChunks = sync.Pool{New: func() any { return new([1024]byte) }}

// Read the first response once to measure latency. Plain, unmetered bulk
// streams continue through the kernel io.Copy path after that first chunk.
func copyObserved(dst, src net.Conn, l lane) error {
	if l.sample != nil {
		buf := firstChunks.Get().(*[1024]byte)
		n, err := src.Read(buf[:])
		if n > 0 {
			written, werr := dst.Write(buf[:n])
			l.sample.add(l.down, written)
			if werr != nil {
				err = werr
			} else if n != written {
				err = io.ErrShortWrite
			}
		}
		clear(buf[:n])
		firstChunks.Put(buf)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
	n, err := io.Copy(dst, src)
	if l.sample != nil && n > 0 {
		l.sample.audit.add(l.down, n)
		if l.down {
			l.sample.stats.down.Add(uint64(n))
		} else {
			l.sample.stats.up.Add(uint64(n))
		}
		l.sample.stats.changed()
	}
	return err
}
func (m *flowStats) priority() bool {
	return m.dirty.Load() && (m.urgent.Load() || m.up.Load() > m.lastUp && m.down.Load() == m.lastDown)
}
func (m *flowStats) row(id, network string, epoch int64, now time.Time, force bool) (spec.FlowRow, bool) {
	busy := m.active.Load() > 0
	if !force && !m.dirty.Load() && (!busy || now.Sub(m.lastReport) < 15*time.Second) {
		return spec.FlowRow{}, false
	}
	m.dirty.Store(false)
	m.urgent.Store(false)
	m.lastUp, m.lastDown = m.up.Load(), m.down.Load()
	m.lastReport = now
	last := m.last.Load()
	return spec.FlowRow{ID: id, Network: network, Epoch: epoch, Active: m.active.Load(), Opened: m.opened.Load(), Ready: m.ready.Load(), Long: m.long.Load(), LongestMS: m.longest.Load(), Up: m.lastUp, Down: m.lastDown, UpPackets: m.upPackets.Load(), DownPackets: m.downPackets.Load(), Dropped: m.dropped.Load(), ACL: m.acl.Load(), Limited: m.limited.Load(), Capacity: m.capacity.Load(), Protocol: m.protocol.Load(), Dial: m.dial.Load(), Timeouts: m.timeouts.Load(), Setup: m.setup.Load(), Empty: m.empty.Load(), FirstUS: m.firstUS.Load(), DialUS: m.dialUS.Load(), LastError: flowErrors[last&15], ErrorAt: last >> 4}, true
}

type flowFocus struct {
	priorityCursor int // protected by Manager.mu, independent of capture lifetime
	enabled        atomic.Bool
	mu             sync.Mutex
	request        spec.FlowRequest
	timer          *time.Timer
	capture        *spec.FlowCapture
}

func (f *flowFocus) clear() {
	f.enabled.Store(false)
	f.request = spec.FlowRequest{}
	f.capture = nil
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
}
func (m *Manager) FocusFlows(req *spec.FlowRequest) {
	f := &m.slots.focus
	if req == nil && !f.enabled.Load() {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if req == nil || req.Until <= now.Unix() || req.Until > now.Unix()+65 || len(req.Ticket) > 96 || len(req.Listeners) > 32 || len(req.Listeners) == 0 {
		f.clear()
		return
	}
	if req.Ticket != f.request.Ticket || req.Generation != f.request.Generation || !slices.Equal(req.Listeners, f.request.Listeners) {
		f.clear()
	}
	f.request = *req
	f.request.Listeners = slices.Clone(req.Listeners)
	f.enabled.Store(true)
	if f.timer != nil {
		f.timer.Stop()
	}
	f.timer = time.AfterFunc(time.Until(time.Unix(req.Until, 0)), func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.request.Until <= time.Now().Unix() {
			f.clear()
		}
	})
}
func (w *worker) reject(addr netip.Addr, network string) {
	if network == "tcp" {
		w.tcpStats.failure("acl")
	} else {
		w.udpStats.failure("acl")
	}
	f := &w.slots.focus
	if !f.enabled.Load() {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now().Unix()
	if f.request.Ticket == "" || now >= f.request.Until || !slices.Contains(f.request.Listeners, w.cfg.ID) || f.capture != nil && now == f.capture.At {
		return
	}
	f.capture = &spec.FlowCapture{Ticket: f.request.Ticket, Listener: w.cfg.ID, IP: addr.Unmap().WithZone("").String(), Network: network, At: now}
}
func (m *Manager) FlowReport(a spec.Assignment, now time.Time) *spec.FlowReport {
	if len(a.Listeners) == 0 {
		return nil
	}
	f := &m.slots.focus
	f.mu.Lock()
	var out spec.FlowReport
	var focus []string
	if f.request.Generation == a.Generation && f.request.Until > now.Unix() {
		focus = f.request.Listeners
		out.Capture = f.capture
	}
	f.mu.Unlock()
	m.mu.Lock()
	// Keep space for ordinary traffic even if a large number of listeners
	// are failing. Both scans advance independently, and only a saturated
	// first page needs the extra pass to prioritize failures.
	seen := map[string]bool{}
	observe := func(id string, force, priority bool) {
		w := m.running[id]
		if w == nil || w.cfg.Driver == "iptables" || w.cfg.Driver == "nftables" || seen[id] {
			return
		}
		if priority && !w.tcpStats.priority() && !w.udpStats.priority() {
			return
		}
		count := len(out.Rows)
		if w.cfg.tcp() {
			if r, ok := w.tcpStats.row(id, "tcp", w.born, now, force); ok {
				out.Rows = append(out.Rows, r)
			}
		}
		if w.cfg.udp() {
			if r, ok := w.udpStats.row(id, "udp", w.born, now, force); ok {
				out.Rows = append(out.Rows, r)
			}
		}
		if len(out.Rows) > count {
			seen[id] = true
		}
	}
	for _, id := range focus {
		observe(id, true, false)
	}
	const limit = spec.MaxFlowRows - 1
	normal := len(a.Listeners)
	scan := func(cursor *int, budget, maxRows int, priority bool) int {
		for budget > 0 && len(out.Rows) < maxRows {
			*cursor %= len(a.Listeners)
			id := a.Listeners[*cursor].ID
			(*cursor)++
			budget--
			observe(id, false, priority)
		}
		return budget
	}
	normal = scan(&m.flowCursor, normal, len(out.Rows)+(limit-len(out.Rows))/2, false)
	if normal > 0 {
		scan(&f.priorityCursor, len(a.Listeners), limit, true)
		scan(&m.flowCursor, normal, limit, false)
	}
	due := !now.Before(m.flowNext)
	if due {
		m.flowNext = now.Add(30 * time.Second)
	}
	m.mu.Unlock()
	if due {
		out.Runtime = m.slots.flowRuntime()
	}
	if out.Runtime == nil && len(out.Rows) == 0 && out.Capture == nil {
		return nil
	}
	return &out
}
func (s *slots) flowRuntime() *spec.FlowRuntime {
	r := &spec.FlowRuntime{Goroutines: runtime.NumGoroutine(), Queue: s.queued.Load(), TCP: len(s.tcp), UDP: len(s.udp)}
	values := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(values)
	if v := values[0].Value; v.Kind() == metrics.KindUint64 {
		r.Heap = v.Uint64()
	}
	if b, err := os.ReadFile("/proc/self/statm"); err == nil {
		if fields := strings.Fields(string(b)); len(fields) > 1 {
			pages, _ := strconv.ParseUint(fields[1], 10, 64)
			r.RSS = pages * uint64(os.Getpagesize())
		}
	}
	if f, err := os.Open("/proc/self/fd"); err == nil {
		for {
			names, e := f.Readdirnames(256)
			r.FDs += len(names)
			if e != nil {
				break
			}
		}
		f.Close()
	}
	return r
}
