package driver

import (
	"context"
	"crypto/rand"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Attach the revision to the immutable config, not to the worker. A
// connection already open during a no-restart update keeps its old grant.
type auditRevisionKey struct{}

func AuditRevision(ctx context.Context, revision int64) context.Context {
	return context.WithValue(ctx, auditRevisionKey{}, revision)
}

type connectionSink struct {
	services map[string]bool
	until    time.Time
	send     func(spec.ConnectionEvent)
}

func (m *Manager) RecordConnections(until time.Time, send func(spec.ConnectionEvent), services ...string) {
	if send == nil {
		m.slots.recorder.Store(nil)
		return
	}
	sink := &connectionSink{until: until, send: send}
	if len(services) > 0 {
		sink.services = make(map[string]bool, len(services))
		for _, id := range services {
			sink.services[id] = true
		}
	}
	m.slots.recorder.Store(sink)
}

type observation struct {
	service  string
	shared   bool
	event    spec.ConnectionEvent
	slots    *slots
	up, down atomic.Uint64
	last     atomic.Int64
}

func (w *worker) observe(proto, peer, local string) *observation {
	sink := w.slots.recorder.Load()
	if sink == nil || !time.Now().Before(sink.until) {
		return nil
	}
	c := w.policy.Load()
	// Shared transit listeners cannot prove which service initiated the flow.
	if len(sink.services) > 0 && (!sink.services[c.ServiceID] || len(c.Shared) > 0) {
		return nil
	}
	now := time.Now().UnixMilli()
	return &observation{service: c.ServiceID, shared: len(c.Shared) > 0, slots: w.slots, event: spec.ConnectionEvent{Session: rand.Text(), Start: now, At: now, Revision: c.auditRevision, Listener: c.ID, Protocol: proto, Peer: peer, Local: local}}
}
func (w *worker) rejectObserved(proto string, peer netip.AddrPort, local net.Addr, why string) {
	if w.slots.recorder.Load() == nil {
		return
	}
	if a := w.observe(proto, peer.String(), local.String()); a != nil {
		a.finish(why)
	}
}
func auditSocket(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	switch v := addr.(type) {
	case *net.TCPAddr:
		return v.AddrPort().String()
	case *net.UDPAddr:
		return v.AddrPort().String()
	}
	s := addr.String()
	if _, e := netip.ParseAddrPort(s); e != nil {
		return ""
	}
	return s
}
func (a *observation) connected(remote net.Conn) {
	if a == nil {
		return
	}
	if c, ok := remote.(*nativeConn); ok {
		a.event.Branch = c.branch
	}
	a.event.Outbound = auditSocket(remote.LocalAddr())
	a.event.Remote = auditSocket(remote.RemoteAddr())
	a.finish("open")
}
func (a *observation) add(down bool, n int64) {
	if a == nil || n <= 0 {
		return
	}
	if down {
		a.down.Add(uint64(n))
	} else {
		a.up.Add(uint64(n))
	}
	a.last.Store(time.Now().UnixMilli())
}
func (a *observation) finish(phase string) {
	if a == nil {
		return
	}
	sink := a.slots.recorder.Load()
	if sink == nil || !time.Now().Before(sink.until) {
		return
	}
	if len(sink.services) > 0 && (!sink.services[a.service] || a.shared) {
		return
	}
	e := a.event
	e.Phase = phase
	// A VM clock correction during a short session can make an otherwise
	// valid close precede its open. Clamp to observed session boundaries.
	e.Last = a.last.Load()
	if e.Last != 0 {
		e.Last = max(e.Start, e.Last)
	}
	e.At = max(e.Start, e.Last, time.Now().UnixMilli())
	e.Up, e.Down = a.up.Load(), a.down.Load()
	sink.send(e)
}
