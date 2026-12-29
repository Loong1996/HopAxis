package driver

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/go-gost/relay"
)

const (
	relayMuxALPN     = "hopaxis-relay-mux/1"
	relayHeaderLimit = 16 << 10
)

func (c *config) multiplexed() bool {
	return c.Tunnel.Carrier == "mux-tls" || c.Tunnel.Carrier == "mux-wss" || c.Tunnel.Carrier == "mux-tcp"
}

func (c *config) carrierPath() string {
	switch c.Tunnel.Carrier {
	case "wss":
		return "/ws"
	case "mux-wss":
		return "/ws/mux"
	}
	return ""
}

// TLS carriers finish verification before sending credentials or upgrading
// the connection. The dial context expires once this connection is ready,
// so it must not own a live carrier, especially one shared by other clients.
func (c *config) clientCarrier(ctx context.Context, raw net.Conn) (net.Conn, error) {
	if c.Tunnel.WireGuardCarrier() {
		if c.wire == nil || !c.wire.CanDialGOST(c.Tunnel.Endpoint) || raw.RemoteAddr().String() != c.Tunnel.Endpoint {
			raw.Close()
			return nil, errors.New("GOST TCP peer mismatch")
		}
		return raw, nil
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	tc := tls.Client(raw, c.tls)
	conn, err := c.establishCarrier(ctx, tc, false)
	if err != nil {
		raw.Close()
	}
	return conn, err
}

func (c *config) serverCarrier(ctx context.Context, raw net.Conn) (net.Conn, error) {
	if c.Tunnel.WireGuardCarrier() {
		if c.wire == nil || !c.privateRelayPeer(raw) {
			return nil, errors.New("GOST TCP requires an authorized WireGuard peer")
		}
		return raw, nil
	}
	tc := tls.Server(raw, c.tls)
	if c.Tunnel.Carrier == "" || c.Tunnel.Carrier == "tls" {
		// The original Relay path shares a deadline for TLS and CONNECT.
		return tc, nil
	}
	return c.establishCarrier(ctx, tc, true)
}

func (c *config) establishCarrier(ctx context.Context, tc *tls.Conn, server bool) (net.Conn, error) {
	deadline := time.Now().Add(dialTimeout)
	_ = tc.SetDeadline(deadline)
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	var expires time.Time
	if c.multiplexed() && !server {
		// No pooled transport may outlive the verified peer certificate or
		// its CA. Parent carriers enforce their own bounds independently.
		chains := tc.ConnectionState().VerifiedChains
		if len(chains) == 0 || len(chains[0]) == 0 {
			return nil, errors.New("unverified GOST relay certificate chain")
		}
		for _, cert := range chains[0] {
			if expires.IsZero() || cert.NotAfter.Before(expires) {
				expires = cert.NotAfter
			}
		}
	}
	if c.Tunnel.Carrier == "mux-tls" && tc.ConnectionState().NegotiatedProtocol != relayMuxALPN {
		return nil, errors.New("GOST relay multiplexing was not negotiated")
	}
	var conn net.Conn = tc
	if path := c.carrierPath(); path != "" {
		var ws *websocket.Conn
		var err error
		if server {
			ws, err = acceptRelayWebSocket(tc, path)
		} else {
			ws, err = dialWebSocket(ctx, tc, c.tls.ServerName, path, relayHeaderLimit)
		}
		if err != nil {
			return nil, err
		}
		// HTTP hijacking clears deadlines. Keep the remaining handshake
		// budget for admission and bound each binary message independently.
		_ = tc.SetDeadline(deadline)
		ws.SetReadLimit(1 << 20)
		conn = &relayWebSocket{Conn: tc, ws: ws}
	}
	if c.multiplexed() {
		if err := c.admitRelayMux(conn, server); err != nil {
			conn.Close()
			return nil, err
		}
	}
	if err := conn.SetDeadline(expires); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// Authenticate the carrier itself before allocating yamux state. This is
// independent of the Relay CONNECT checks on each subsequent stream.
func (c *config) admitRelayMux(conn net.Conn, server bool) error {
	auth := relay.UserAuthFeature{Username: c.Tunnel.Username, Password: c.Tunnel.Password}
	token, err := auth.Encode()
	if err != nil {
		return err
	}
	if server {
		received := make([]byte, len(token))
		if _, err := io.ReadFull(conn, received); err != nil || subtle.ConstantTimeCompare(received, token) != 1 {
			return errors.New("invalid GOST multiplexed carrier credentials")
		}
		_, err = conn.Write([]byte{1})
		return err
	}
	if _, err := conn.Write(token); err != nil {
		return err
	}
	var ack [1]byte
	if _, err := io.ReadFull(conn, ack[:]); err != nil || ack[0] != 1 {
		return errors.New("GOST multiplexed carrier refused")
	}
	return nil
}

// Feed net/http only the already admitted and metered TLS connection. It
// owns the socket up to the upgrade and can neither bind nor accept peers.
type relayHTTPListener struct {
	conn net.Conn
	used bool
}

func (l *relayHTTPListener) Addr() net.Addr { return l.conn.LocalAddr() }
func (l *relayHTTPListener) Close() error   { return nil }
func (l *relayHTTPListener) Accept() (net.Conn, error) {
	if l.used {
		return nil, net.ErrClosed
	}
	l.used = true
	return l.conn, nil
}

func acceptRelayWebSocket(tc *tls.Conn, path string) (*websocket.Conn, error) {
	result := make(chan *websocket.Conn, 1)
	server := &http.Server{
		ReadTimeout: dialTimeout, WriteTimeout: dialTimeout, MaxHeaderBytes: relayHeaderLimit,
		ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.RequestURI != path || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
				http.NotFound(w, r)
				return
			}
			if ws, err := websocket.Accept(w, r, nil); err == nil {
				result <- ws
			}
		}),
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				result <- nil
			}
		},
	}
	server.SetKeepAlivesEnabled(false)
	if err := server.Serve(&relayHTTPListener{conn: tc}); !errors.Is(err, net.ErrClosed) {
		return nil, err
	}
	if ws := <-result; ws != nil {
		return ws, nil
	}
	return nil, errors.New("GOST relay WebSocket upgrade failed")
}

// A message may contain only part of a Relay frame or several frames. Read
// it as a stream, keeping deadlines and half-closes on the verified TLS
// connection rather than tying its lifetime to the HTTP upgrade context.
type relayWebSocket struct {
	*tls.Conn
	ws     *websocket.Conn
	readMu sync.Mutex
	reader io.Reader
}

func (c *relayWebSocket) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	for {
		if c.reader == nil {
			kind, r, err := c.ws.Reader(context.Background())
			if err != nil {
				if errors.Is(err, io.EOF) || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
					return 0, io.EOF
				}
				return 0, err
			}
			if kind != websocket.MessageBinary {
				return 0, errors.New("GOST relay requires binary WebSocket messages")
			}
			c.reader = r
		}
		n, err := c.reader.Read(p)
		if err != io.EOF {
			return n, err
		}
		c.reader = nil
		if n != 0 {
			return n, nil
		}
	}
}

func (c *relayWebSocket) Write(p []byte) (int, error) {
	if err := c.ws.Write(context.Background(), websocket.MessageBinary, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *relayWebSocket) Close() error { return c.ws.CloseNow() }
