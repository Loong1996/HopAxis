package control

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"path"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/coder/websocket"
)

// A peer is set by the authenticated listener, never by an HTTP header.
type securePeerKey struct{}

func nodePeer(r *http.Request) *x509.Certificate {
	if p, ok := r.Context().Value(securePeerKey{}).(*x509.Certificate); ok {
		return p
	}
	if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && len(r.TLS.VerifiedChains[0]) > 0 {
		return r.TLS.VerifiedChains[0][0]
	}
	return nil
}

type oneStream struct {
	net.Conn
	closed   chan struct{}
	once     sync.Once
	accepted bool
}

func (l *oneStream) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}
func (l *oneStream) Addr() net.Addr { return l.LocalAddr() }
func (l *oneStream) Close() error {
	l.once.Do(func() { _ = l.Conn.Close(); close(l.closed) })
	return nil
}

func (s *Server) serveSecure(ctx context.Context, slot *channelSlot, raw net.Conn, next http.Handler) {
	defer s.channels.leave(slot)
	defer raw.Close()
	interrupt := context.AfterFunc(ctx, func() { raw.Close() })
	defer interrupt()
	_ = raw.SetDeadline(time.Now().Add(9 * time.Second))
	config := s.tls
	s.rejoin.mu.Lock()
	open := s.rejoin.w != nil && time.Now().Before(s.rejoin.w.expires)
	s.rejoin.mu.Unlock()
	conn, peer, err := nodechannel.AcceptRecovery(raw, config.Certificates[0], config.ClientCAs, func(id string) string {
		var digest, cert string
		var expiry int64
		if err := s.db.QueryRow("SELECT token,expires,cert FROM nodes WHERE id=?", id).Scan(&digest, &expiry, &cert); err != nil || expiry <= time.Now().Unix() {
			return ""
		}
		return digest
	}, open)
	if err != nil {
		return
	}
	defer conn.Close()
	if peer != nil {
		if authorized(s.db, peer) != nil {
			return
		}
		s.channels.mu.Lock()
		s.channels.pending--
		slot.pending = false
		s.channels.mu.Unlock()
	} else {
		timer := time.AfterFunc(12*time.Second, slot.cancel)
		defer timer.Stop()
	}
	_ = raw.SetDeadline(time.Time{})
	anonymousPath := "/api/v2/node/enroll"
	maxBody := int64(16 << 10)
	if nodechannel.IsRecovery(conn) {
		anonymousPath = "/api/v2/node/rejoin"
		maxBody = 48 << 10
	}
	var used atomic.Bool
	only := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.IsAbs() || path.Clean(r.URL.Path) != r.URL.Path || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			!allowedChannelRequest(r, peer == nil, false) || peer == nil && (r.URL.Path != anonymousPath || used.Swap(true)) {
			write(w, nil, problem(403, "仅允许节点管理请求"))
			return
		}
		if peer == nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			w.Header().Set("Connection", "close")
		} else {
			if time.Now().After(peer.NotAfter) || authorized(s.db, peer) != nil {
				write(w, nil, problem(403, "节点身份失效"))
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), securePeerKey{}, peer))
		}
		next.ServeHTTP(w, r)
	})
	l := &oneStream{Conn: conn, closed: make(chan struct{})}
	srv := &http.Server{Handler: only, ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 45 * time.Second, IdleTimeout: 75 * time.Second, WriteTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10, BaseContext: func(net.Listener) context.Context { return ctx }}
	_ = srv.Serve(l)
}

func (s *Server) upgradeSecure(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if r.Method != "GET" || r.URL.Path != nodechannel.SecurePath || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.ProtoMajor != 1 || r.ContentLength != 0 || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Sec-WebSocket-Protocol") != nodechannel.SecureProtocol {
		http.NotFound(w, r)
		return
	}
	ctx, slot := s.channels.enter(time.Now())
	if slot == nil {
		w.WriteHeader(429)
		return
	}
	ws, e := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{nodechannel.SecureProtocol}, CompressionMode: websocket.CompressionDisabled})
	if e != nil {
		s.channels.leave(slot)
		return
	}
	defer ws.CloseNow()
	mode := "http"
	if r.TLS != nil {
		mode = "https"
	}
	s.serveSecure(context.WithValue(ctx, secureModeKey{}, mode), slot, nodechannel.Stream(ctx, ws), next)
}
