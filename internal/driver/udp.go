package driver

import (
	"context"
	"net/netip"
	"sync"
	"time"
)

const (
	udpIdle        = 60 * time.Second
	udpQueuedBytes = 32 << 20
)

type udpSession struct {
	ctx    context.Context
	permit *lease
	peer   netip.AddrPort
	send   chan *datagram
}

type datagram struct{ b []byte }

var datagrams = sync.Pool{New: func() any { return &datagram{b: make([]byte, 2048)} }}
var packets = sync.Pool{New: func() any { return new([maxDatagram]byte) }}

func (w *worker) release(p *datagram) {
	w.slots.queued.Add(-int64(cap(p.b)))
	if cap(p.b) == 2048 {
		datagrams.Put(p)
	}
}

// Never let a slow DNS lookup, TLS handshake, or client stall all UDP
// sessions sharing a port. Each source gets a bounded, ordered send queue.
func (w *worker) receive() {
	buf := packets.Get().(*[maxDatagram]byte)
	defer packets.Put(buf)
	for {
		n, peer, err := w.udp.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			w.serveError(err)
			return
		}
		if w.ctx.Err() != nil {
			return
		}
		if !w.policy.Load().accepts(peer.Addr()) || !w.flow.up.packet(n) {
			continue
		}
		w.enqueue(peer, buf[:n])
	}
}

func (w *worker) enqueue(peer netip.AddrPort, b []byte) {
	w.sessionsMu.Lock()
	defer w.sessionsMu.Unlock()
	s := w.sessions[peer]
	if s == nil {
		select {
		case w.slots.udp <- struct{}{}:
			ctx, permit, ok := w.admit(peer.Addr())
			if !ok {
				<-w.slots.udp
				return
			}
			s = &udpSession{peer: peer, send: make(chan *datagram, 64), ctx: ctx, permit: permit}
			w.sessions[peer] = s
			w.wg.Go(func() { w.runSession(s) })
		default:
			return
		}
	}
	size := int64(max(len(b), 2048))
	if w.slots.queued.Add(size) > udpQueuedBytes {
		w.slots.queued.Add(-size)
		return
	}
	var p *datagram
	if len(b) > 2048 {
		p = &datagram{b: make([]byte, len(b))}
	} else {
		p = datagrams.Get().(*datagram)
		p.b = p.b[:len(b)]
	}
	copy(p.b, b)
	select {
	case s.send <- p:
	default:
		w.release(p)
	}
}

func (w *worker) runSession(s *udpSession) {
	defer s.permit.close()
	defer func() {
		w.sessionsMu.Lock()
		delete(w.sessions, s.peer)
		close(s.send)
		w.sessionsMu.Unlock()
		for p := range s.send {
			w.release(p)
		}
		<-w.slots.udp
	}()
	remote, err := w.dialTarget(s.ctx, "udp", s.peer.Addr())
	if err != nil {
		return
	}
	stop := context.AfterFunc(s.ctx, func() { remote.Close() })
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer remote.Close()
		buf := packets.Get().(*[maxDatagram]byte)
		defer packets.Put(buf)
		for {
			_ = remote.SetReadDeadline(time.Now().Add(udpIdle))
			n, err := remote.Read(buf[:])
			if err != nil {
				return
			}
			if !w.flow.down.packet(n) {
				continue
			}
			allowed, epoch := n, int64(0)
			if g := w.flow.down.guard; g != nil {
				allowed, epoch = g.grant(time.Now(), true, true, n)
			}
			if allowed != n {
				continue
			}
			sent, err := w.udp.WriteToUDPAddrPort(buf[:n], s.peer)
			if sent < n {
				w.flow.down.guard.refund(epoch, true, n-sent)
			}
			w.flow.down.add(sent)
			w.recordSource(s.peer.Addr(), true, sent)
			if err != nil {
				return
			}
		}
	}()
	defer func() { remote.Close(); <-done }()
	for {
		select {
		case <-done:
			return
		case <-s.ctx.Done():
			return
		case p := <-s.send:
			if w.flow.up.account.paused() {
				w.release(p)
				continue
			}
			_ = remote.SetDeadline(time.Now().Add(udpIdle))
			allowed, epoch := len(p.b), int64(0)
			if g := w.flow.up.guard; g != nil {
				allowed, epoch = g.grant(time.Now(), false, true, len(p.b))
			}
			if allowed != len(p.b) {
				w.release(p)
				continue
			}
			n, err := remote.Write(p.b)
			if n < allowed {
				w.flow.up.guard.refund(epoch, false, allowed-n)
			}
			w.flow.up.add(n)
			w.recordSource(s.peer.Addr(), false, n)
			w.release(p)
			if err != nil {
				return
			}
		}
	}
}
