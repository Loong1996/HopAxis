package driver

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A disconnected node must lose its permission to collect even when all
// sockets are idle. Renew only on an authenticated controller reply.
const sourceLease = 15 * time.Second

type sourceKey struct {
	ip       netip.Addr
	listener string
}

type sourceCounts struct{ rx, tx uint64 }
type sourceMeter struct {
	kernel   kernelSnapshot
	lastWake time.Time
	active   atomic.Bool
	mu       sync.Mutex
	policy   spec.SourcePolicy
	until    time.Time
	timer    *time.Timer
	rows     map[sourceKey]sourceCounts
	limited  bool
}

func (m *sourceMeter) clear() {
	m.active.Store(false)
	m.rows = nil
	m.kernel = kernelSnapshot{}
	m.policy = spec.SourcePolicy{}
	m.limited = false
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
}

func (m *sourceMeter) expire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !time.Now().Before(m.until) {
		m.clear()
	}
}

func (d *Manager) SetSourcePolicy(p *spec.SourcePolicy) {
	m := &d.slots.sources
	if p == nil && !m.active.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p == nil || p.Session == "" || p.Ticket == "" {
		m.clear()
		return
	}
	if m.policy.Session != p.Session || !time.Now().Before(m.until) {
		m.clear()
		m.rows = make(map[sourceKey]sourceCounts)
	}
	m.policy = *p
	m.until = time.Now().Add(sourceLease)
	if m.timer == nil {
		m.timer = time.AfterFunc(sourceLease, m.expire)
	} else {
		m.timer.Reset(sourceLease)
	}
	m.active.Store(true)
}

// Best effort, single use. Never retry or spill IP addresses to disk.
func (d *Manager) SourceReport() *spec.SourceReport {
	m := &d.slots.sources
	if !m.active.Load() {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !time.Now().Before(m.until) {
		m.clear()
		return nil
	}
	if len(m.rows) == 0 && !m.limited || m.policy.Ticket == "" {
		return nil
	}
	r := &spec.SourceReport{Ticket: m.policy.Ticket, Limited: m.limited, Rows: make([]spec.SourceRow, 0, len(m.rows))}
	for k, v := range m.rows {
		r.Rows = append(r.Rows, spec.SourceRow{IP: k.ip.String(), Listener: k.listener, RX: v.rx, TX: v.tx})
	}
	clear(m.rows)
	m.policy.Ticket, m.limited = "", false
	return r
}

func (w *worker) recordSource(ip netip.Addr, down bool, n int) {
	m := &w.slots.sources
	if !m.active.Load() || n <= 0 || w.cfg.Role != "entry" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active.Load() || !time.Now().Before(m.until) {
		return
	}
	key := sourceKey{ip.Unmap().WithZone(""), w.cfg.ID}
	v, exists := m.rows[key]
	// Start draining before the single-use ticket fills. One wake per
	// second is enough even when many clients arrive at the same time.
	if len(m.rows) >= spec.MaxSourceRows/2 && time.Since(m.lastWake) > time.Second {
		m.lastWake = time.Now()
		select {
		case w.slots.changed <- struct{}{}:
		default:
		}
	}
	if !exists && len(m.rows) >= spec.MaxSourceRows {
		m.limited = true
		return
	}
	if down {
		v.tx += uint64(n)
	} else {
		v.rx += uint64(n)
	}
	m.rows[key] = v
}

// Count successful writes after the existing policy, rate and quota checks.
// Wrapping both destinations also excludes any PROXY and TLS setup bytes.
type sourceWriter struct {
	net.Conn
	w    *worker
	ip   netip.Addr
	down bool
}

func (c sourceWriter) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.w.recordSource(c.ip, c.down, n)
	return n, err
}

func (c sourceWriter) CloseWrite() error {
	if h, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return h.CloseWrite()
	}
	return nil
}

func (w *worker) pipeSourceTCP(ctx context.Context, client, remote net.Conn, ip netip.Addr, permit *lease, sample *streamSample) {
	if w.slots.sources.active.Load() && w.cfg.Role == "entry" {
		client = sourceWriter{client, w, ip, true}
		remote = sourceWriter{remote, w, ip, false}
	}
	f := w.flow
	f.up.sample, f.down.sample = sample, sample
	f.up.permit = permit
	f.down.permit = permit
	pipeTCP(ctx, client, remote, f)
}
