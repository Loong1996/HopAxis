package control

import (
	"context"
	"crypto/tls"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/coder/websocket"
	"golang.org/x/net/http2"
)

// The public proxy may represent an entire fleet. Rate and concurrency
// limits are global and independent of all request-supplied IP headers.
type channelContextKey struct{}

func viaNodeChannel(r *http.Request) bool {
	return r.Context().Value(channelContextKey{}) == true
}

type channelPool struct {
	mu      sync.Mutex
	closing bool
	active  map[*channelSlot]bool
	pending int
	credits float64
	last    time.Time
	wait    sync.WaitGroup
}
type channelSlot struct {
	cancel  context.CancelFunc
	pending bool
}

func (p *channelPool) enter(now time.Time) (context.Context, *channelSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing || len(p.active) >= 4096 || p.pending >= 96 {
		return nil, nil
	}
	if p.active == nil {
		p.active = make(map[*channelSlot]bool)
		p.last = now
		p.credits = 256
	}
	p.credits = min(256, p.credits+now.Sub(p.last).Seconds()*48)
	p.last = now
	if p.credits < 1 {
		return nil, nil
	}
	p.credits--
	ctx, cancel := context.WithCancel(context.Background())
	v := &channelSlot{cancel: cancel, pending: true}
	p.active[v] = true
	p.pending++
	p.wait.Add(1)
	return ctx, v
}
func (p *channelPool) leave(slot *channelSlot) {
	slot.cancel()
	p.mu.Lock()
	if slot.pending {
		p.pending--
	}
	delete(p.active, slot)
	p.mu.Unlock()
	p.wait.Done()
}
func (p *channelPool) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closing = true
	for v := range p.active {
		v.cancel()
	}
}

// Hijacking must not retain the database migration gate. Each inner
// request passes the normal handoff and update checks individually.
func (s *Server) nodeChannel(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if r.Method != "GET" || r.TLS == nil || r.ProtoMajor != 1 || r.URL.RawQuery != "" || r.URL.RawPath != "" || r.ContentLength != 0 ||
		r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" ||
		r.Header.Get("Sec-WebSocket-Protocol") != nodechannel.Protocol {
		write(w, nil, problem(403, "仅接受节点管理通道"))
		return
	}
	ctx, slot := s.channels.enter(time.Now())
	if slot == nil {
		write(w, nil, problem(429, "管理通道繁忙，请稍后重试"))
		return
	}
	defer s.channels.leave(slot)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{nodechannel.Protocol}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	stop := context.AfterFunc(ctx, func() { ws.CloseNow() })
	defer stop()
	cfg := s.TLSConfig()
	cfg.MinVersion = tls.VersionTLS13
	cfg.NextProtos = []string{"h2"}
	cfg.SessionTicketsDisabled = true
	raw := nodechannel.Stream(ctx, ws)
	defer raw.Close()
	conn := tls.Server(raw, cfg)
	handshake, cancel := context.WithTimeout(ctx, 6*time.Second)
	err = conn.HandshakeContext(handshake)
	cancel()
	if err != nil {
		return
	}
	state := conn.ConnectionState()
	if state.NegotiatedProtocol != "h2" {
		return
	}
	anonymous := len(state.VerifiedChains) == 0
	claim := false
	if !anonymous {
		peer := state.VerifiedChains[0][0]
		claim = strings.HasPrefix(peer.Subject.CommonName, nodechannel.ClaimPrefix)
		if !claim && authorized(s.db, peer) != nil {
			return
		}
		if !claim {
			s.channels.mu.Lock()
			s.channels.pending--
			slot.pending = false
			s.channels.mu.Unlock()
		}
	}
	anonymousOrClaim := anonymous || claim
	if anonymousOrClaim {
		timer := time.AfterFunc(12*time.Second, slot.cancel)
		defer timer.Stop()
	}
	var used atomic.Bool
	onlyNodes := http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if q.TLS == nil || q.TLS.Version != tls.VersionTLS13 || q.URL.RawQuery != "" || q.URL.RawPath != "" ||
			q.URL.Path != path.Clean(q.URL.Path) || q.Header.Get("Authorization") != "" || q.Header.Get("Cookie") != "" ||
			!allowedChannelRequest(q, anonymous, claim) || anonymousOrClaim && used.Swap(true) {
			write(w, nil, problem(403, "不允许的节点管理请求"))
			return
		}
		if !anonymous {
			if len(q.TLS.VerifiedChains) == 0 || time.Now().After(q.TLS.VerifiedChains[0][0].NotAfter) {
				write(w, nil, problem(403, "节点证书无效"))
				return
			}
			if q.URL.Path == "/healthz" && authorized(s.db, q.TLS.VerifiedChains[0][0]) != nil {
				write(w, nil, problem(403, "节点身份已撤销"))
				return
			}
		}
		if anonymousOrClaim {
			q.RemoteAddr = r.RemoteAddr
			limit := int64(16 << 10)
			if q.URL.Path == "/api/v2/node/rejoin" {
				limit = 48 << 10
			}
			q.Body = http.MaxBytesReader(w, q.Body, limit)
		}
		next.ServeHTTP(w, q)
	})
	config := &http.Server{ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 45 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 16 << 10}
	h2 := &http2.Server{MaxConcurrentStreams: 16, MaxReadFrameSize: 16 << 10, ReadIdleTimeout: 40 * time.Second,
		PingTimeout: 12 * time.Second, WriteByteTimeout: 30 * time.Second, MaxUploadBufferPerConnection: 1 << 20, MaxUploadBufferPerStream: 256 << 10}
	if anonymousOrClaim {
		h2.MaxConcurrentStreams = 1
	}
	h2.ServeConn(conn, &http2.ServeConnOpts{Context: context.WithValue(ctx, channelContextKey{}, true), BaseConfig: config, Handler: onlyNodes})
}

func allowedChannelRequest(r *http.Request, anonymous, claim bool) bool {
	p := r.URL.Path
	if anonymous {
		return r.Method == "POST" && (p == "/api/v2/node/enroll" || p == "/api/v2/node/claim" || p == "/api/v2/node/rejoin")
	}
	if claim {
		return r.Method == "POST" && p == "/api/v2/node/activate"
	}
	switch r.Method {
	case "POST":
		switch p {
		case "/api/v2/node/escrow", "/api/v2/node/link-check", "/api/v2/node/connection-audit", "/api/v2/node/audit-read", "/api/v2/node/exchange", "/api/v2/node/pulse", "/api/v2/node/renew", "/api/v2/node/origin", "/api/v2/node/address-recovery":
			return true
		}
	case "GET":
		if p == "/api/v2/node/events" || p == "/healthz" {
			return true
		}
		if rem, ok := strings.CutPrefix(p, "/api/v2/node/update-packages/"); ok && strings.Count(rem, "/") == 1 {
			return true
		}
		if rem, ok := strings.CutPrefix(p, "/api/v2/node/kernel-packages/"); ok && strings.Count(rem, "/") == 1 {
			return true
		}
	}
	return false
}
