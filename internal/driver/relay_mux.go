package driver

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// Owned by exactly one prepared hop on one entry. A standby with different
// predecessors is a separate pool even if its RelayID and endpoint match.
type relayMux struct {
	mu       sync.Mutex
	dialing  chan struct{}
	session  *yamux.Session
	lastOpen time.Time
}

func (m *relayMux) acquire(ctx context.Context, connect func() (net.Conn, error)) (*yamux.Session, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if s := m.session; s != nil && !s.IsClosed() {
			m.lastOpen = time.Now()
			m.mu.Unlock()
			return s, nil
		}
		if ready := m.dialing; ready != nil {
			m.mu.Unlock()
			select {
			case <-ready:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		m.dialing = make(chan struct{})
		m.mu.Unlock()
		conn, err := connect()
		var s *yamux.Session
		if err == nil {
			s, err = yamux.Client(conn, yamuxConfig())
			if err != nil {
				conn.Close()
			}
		}
		m.mu.Lock()
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil {
			m.session, m.lastOpen = s, time.Now()
			go m.watch(s)
		}
		close(m.dialing)
		m.dialing = nil
		m.mu.Unlock()
		if err != nil && s != nil {
			s.Close()
		}
		return s, err
	}
}

// The far end may never initiate a stream. Reclaim unused sessions even
// though yamux keepalives would otherwise keep the socket open indefinitely.
func (m *relayMux) watch(s *yamux.Session) {
	defer func() {
		// Drop closed sessions promptly, including their stream buffers.
		// A replacement may already be serving new connections.
		m.mu.Lock()
		if m.session == s {
			m.session = nil
		}
		m.mu.Unlock()
		s.Close()
	}()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_, err := s.AcceptStreamWithContext(ctx)
		cancel()
		if err != context.DeadlineExceeded || s.IsClosed() {
			return
		}
		m.mu.Lock()
		expired := m.session == s && time.Since(m.lastOpen) >= time.Minute && s.NumStreams() == 0
		if expired {
			m.session = nil
		}
		m.mu.Unlock()
		if expired {
			return
		}
	}
}

func (m *relayMux) open(ctx context.Context, connect func() (net.Conn, error)) (net.Conn, error) {
	s, err := m.acquire(ctx, connect)
	if err != nil {
		return nil, err
	}
	// OpenStream has no context argument. Bound waiting for a SYN slot by
	// this attempt's share of the original deadline without closing siblings.
	type result struct {
		stream *yamux.Stream
		err    error
	}
	opened := make(chan result)
	go func() {
		stream, err := s.OpenStream()
		select {
		case opened <- result{stream, err}:
		case <-ctx.Done():
			if stream != nil {
				stream.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-opened:
		if r.err != nil {
			return nil, r.err
		}
		return reverseStream{r.stream}, nil
	}
}

func (c *config) closeRelaySessions() {
	if c.mux == nil {
		return
	}
	// Closing the outer channel first wakes any blocked nested writes.
	for _, hop := range c.relayChain {
		hop.closeRelaySessions()
	}
	c.mux.mu.Lock()
	s := c.mux.session
	c.mux.session = nil
	c.mux.mu.Unlock()
	if s != nil {
		s.Close()
	}
	for _, children := range [][]*config{c.additional, c.relayBackups} {
		for _, child := range children {
			child.closeRelaySessions()
		}
	}
}

func (w *worker) serveRelayMux(conn net.Conn, f flow) {
	session, err := yamux.Server(conn, yamuxConfig())
	if err != nil {
		return
	}
	defer session.Close()
	for {
		stream, err := session.AcceptStreamWithContext(w.ctx)
		if err != nil {
			return
		}
		select {
		case w.slots.tcp <- struct{}{}:
			w.wg.Go(func() {
				defer func() { <-w.slots.tcp }()
				defer stream.Close()
				w.serveRequest(reverseStream{stream}, f)
			})
		default:
			stream.Close()
		}
	}
}
