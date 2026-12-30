package driver

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// Each reverse service has its own authenticated channel. No remote caller
// can choose another listener or move a stream between separate managers.
type reverseHub struct {
	mu       sync.Mutex
	sessions map[string]*yamux.Session
}

func (h *reverseHub) bind(id string, session *yamux.Session) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[id]; s != nil && !s.IsClosed() {
		return false
	}
	if h.sessions == nil {
		h.sessions = make(map[string]*yamux.Session)
	}
	h.sessions[id] = session
	return true
}
func (h *reverseHub) unbind(id string, session *yamux.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessions[id] == session {
		delete(h.sessions, id)
	}
}
func (h *reverseHub) get(id string) *yamux.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions[id]
}
func (h *reverseHub) connected(id string) bool {
	s := h.get(id)
	return s != nil && !s.IsClosed()
}
func yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.StreamOpenTimeout = dialTimeout
	cfg.StreamCloseTimeout = time.Minute
	cfg.KeepAliveInterval = 12 * time.Second
	return cfg
}

type reverseStream struct{ *yamux.Stream }

// yamux sends FIN on Close while retaining the peer's half of the stream.
func (c reverseStream) CloseWrite() error { return c.Stream.Close() }
func (c reverseStream) Close() error {
	// Unlike a normal TCP close, yamux Close alone can leave Read waiting
	// for the peer. Cancel outstanding reads when a listener is retired.
	_ = c.Stream.SetDeadline(time.Now())
	return c.Stream.Close()
}
func (w *worker) dialReverse(ctx context.Context, network, target string) (net.Conn, error) {
	t := w.cfg.Tunnel
	session := w.slots.reverse.get(t.RelayID)
	if session == nil {
		return nil, errors.New("waiting for reverse connector")
	}
	stream, err := session.OpenStream()
	if err != nil {
		return nil, err
	}
	return w.cfg.openRelay(ctx, reverseStream{stream}, network, target)
}
func (w *worker) acceptReverse(raw net.Conn) {
	t := w.cfg.Tunnel
	tc := tls.Server(raw, w.cfg.tls)
	defer tc.Close()
	_ = tc.SetDeadline(time.Now().Add(dialTimeout))
	token := make([]byte, len(t.Password))
	if _, err := io.ReadFull(tc, token); err != nil || subtle.ConstantTimeCompare(token, []byte(t.Password)) != 1 {
		return
	}
	if _, err := tc.Write([]byte{1}); err != nil {
		return
	}
	_ = tc.SetDeadline(time.Time{})
	session, err := yamux.Client(tc, yamuxConfig())
	if err != nil {
		return
	}
	defer session.Close()
	hub := &w.slots.reverse
	if !hub.bind(t.RelayID, session) {
		return
	}
	defer hub.unbind(t.RelayID, session)
	// The only allowed stream direction is from the listening front to the
	// outbound connector. A connector opening its own stream loses its session.
	peer, err := session.AcceptStreamWithContext(w.ctx)
	if err == nil {
		peer.Close()
	}
}
func (w *worker) reconnect() {
	delay := 250 * time.Millisecond
	for w.ctx.Err() == nil {
		started := time.Now()
		w.connectBack()
		if time.Since(started) > time.Minute {
			delay = 250 * time.Millisecond
		}
		select {
		case <-w.ctx.Done():
			return
		case <-time.After(delay):
			delay = min(10*time.Second, 2*delay)
		}
	}
}
func (w *worker) connectBack() {
	t := w.cfg.Tunnel
	d := net.Dialer{Timeout: dialTimeout}
	w.reverseState.Store(1)
	ctx, cancel := context.WithTimeout(w.ctx, dialTimeout)
	var raw net.Conn
	var err error
	if w.cfg.wire != nil {
		raw, err = w.cfg.wire.DialContext(ctx, "tcp", t.Endpoint)
	} else {
		raw, err = d.DialContext(ctx, "tcp", t.Endpoint)
	}
	cancel()
	if err != nil {
		w.reverseState.Store(2)
		return
	}
	w.reverseState.Store(3)
	defer raw.Close()
	stop := context.AfterFunc(w.ctx, func() { raw.Close() })
	defer stop()
	f := w.flow
	var conn net.Conn = raw
	if w.cfg.Meter {
		conn = wireMeter{raw, flow{up: lane{count: f.up.count}, down: lane{count: f.down.count}}}
		f.up.count, f.down.count = nil, nil
	}
	tc := tls.Client(conn, w.cfg.tls)
	_ = tc.SetDeadline(time.Now().Add(dialTimeout))
	if _, err = tc.Write([]byte(t.Password)); err != nil {
		return
	}
	var response [1]byte
	if _, err = io.ReadFull(tc, response[:]); err != nil || response[0] != 1 {
		return
	}
	_ = tc.SetDeadline(time.Time{})
	session, err := yamux.Server(tc, yamuxConfig())
	if err != nil {
		return
	}
	w.reverseState.Store(4)
	defer w.reverseState.Store(5)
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
