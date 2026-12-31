// Package nodechannel transports only the pinned HopAxis management TLS
// connection over a standard, separately verified HTTPS WebSocket.
package nodechannel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	MinimumVersion = "v2.7.0"
	Path           = "/api/v2/node/channel"
	Protocol       = "hopaxis.node.v1"
	Auto           = "auto"
	Direct         = "direct"
	WSS            = "wss"
	MaxMessage     = 64 << 10
	ClaimPrefix    = "hopaxis-claim:"
)

func Valid(mode string) bool { return mode == Auto || mode == Direct || mode == WSS }

// A NetConn message wraps one TLS write, not an entire API response. Always
// set the limit AFTER NetConn, which disables the library's default limit.
func Stream(ctx context.Context, ws *websocket.Conn) net.Conn {
	c := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	ws.SetReadLimit(MaxMessage)
	return &stream{Conn: c, ws: ws}
}

type stream struct {
	net.Conn
	ws     *websocket.Conn
	remote net.Addr
}

// Carried reports the actual negotiated route, including auto mode.
func Carried(conn net.Conn) bool {
	inner, ok := conn.(*tls.Conn)
	if !ok {
		return false
	}
	_, ok = inner.NetConn().(*stream)
	return ok
}

func (s *stream) RemoteAddr() net.Addr {
	if s.remote != nil {
		return s.remote
	}
	return s.Conn.RemoteAddr()
}
func (s *stream) Close() error {
	// TLS closes the application stream. Do not hold a connection slot while
	// waiting for a nonresponsive peer to complete a second close handshake.
	s.ws.CloseNow()
	return s.Conn.Close()
}

// Configure is called after proxy selection and before the transport is used.
// The HTTP client above it never sends the body on the outer connection.
func Configure(t *http.Transport, origin, mode string, roots *x509.CertPool) error {
	return ConfigureBootstrap(t, origin, mode, roots, nil)
}

// ConfigureBootstrap optionally returns the public trust root actually used
// by the host. This allows a Docker Node to trust the same private CA.
func ConfigureBootstrap(t *http.Transport, origin, mode string, roots *x509.CertPool, remember func(*x509.Certificate)) error {
	if mode == "" || mode == Direct {
		return nil
	}
	u, err := url.Parse(origin)
	if !Valid(mode) || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || t.TLSClientConfig == nil || t.TLSClientConfig.VerifyConnection == nil {
		return errors.New("管理通道地址、模式或控制器身份无效")
	}
	pin := t.TLSClientConfig.Clone()
	pin.ServerName = u.Hostname()
	pin.NextProtos = []string{"h2", "http/1.1"}
	dial := t.DialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	// A separate transport is essential here: never present the Node key or
	// the inner pin policy to the proxy, or nest the wire counters.
	outer := &http.Transport{Proxy: t.Proxy, DialContext: dial, DisableCompression: true,
		TLSClientConfig:        &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}},
		MaxResponseHeaderBytes: 16384, ResponseHeaderTimeout: 8 * time.Second, TLSHandshakeTimeout: 6 * time.Second,
		MaxConnsPerHost: 6, IdleConnTimeout: 10 * time.Second}
	if remember != nil {
		outer.TLSClientConfig.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.VerifiedChains) > 0 && len(cs.VerifiedChains[0]) > 1 {
				chain := cs.VerifiedChains[0]
				remember(chain[len(chain)-1])
			}
			return nil
		}
	}
	client := &http.Client{Transport: outer, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var preferWS atomic.Bool
	address := u.Host
	if u.Port() == "" {
		address = net.JoinHostPort(u.Hostname(), "443")
	}
	t.Proxy = nil
	t.ForceAttemptHTTP2 = true
	t.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != address {
			return nil, errors.New("管理通道不能更换目标地址")
		}
		ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
		defer cancel()
		direct := func() (net.Conn, error) {
			attempt, stop := context.WithTimeout(ctx, 3500*time.Millisecond)
			defer stop()
			raw, e := dial(attempt, network, addr)
			if e != nil {
				return nil, e
			}
			conn := tls.Client(raw, pin)
			if e = conn.HandshakeContext(attempt); e != nil {
				raw.Close()
				return nil, e
			}
			return conn, nil
		}
		// Prefer a direct, pinned handshake when no explicit forward proxy is
		// configured. Only a handshake is attempted, never duplicate enrollment.
		first := mode == Auto && outer.Proxy == nil && !preferWS.Load()
		var directErr error
		if first {
			c, e := direct()
			if e == nil {
				return c, nil
			}
			directErr = e
		}
		c, e := upgrade(ctx, client, u.Host, pin)
		if e == nil {
			preferWS.Store(true)
			return c, nil
		}
		if mode == Auto && outer.Proxy == nil && !first && ctx.Err() == nil {
			if raw, err := direct(); err == nil {
				preferWS.Store(false)
				return raw, nil
			} else {
				directErr = err
			}
		}
		if directErr != nil {
			return nil, fmt.Errorf("直连验证失败 (%v)，%w", directErr, e)
		}
		return nil, e
	}
	return nil
}

func upgrade(ctx context.Context, client *http.Client, host string, pin *tls.Config) (net.Conn, error) {
	// Replace the caller's trace; an outer connection must never be mistaken
	// for the authenticated HTTP/2 socket by request timeout retirement.
	var remote net.Addr
	probe, stop := context.WithCancel(context.Background())
	defer stop()
	cancel := context.AfterFunc(ctx, stop)
	defer cancel()
	probe = httptrace.WithClientTrace(probe, &httptrace.ClientTrace{GotConn: func(v httptrace.GotConnInfo) { remote = v.Conn.RemoteAddr() }})
	ws, resp, err := websocket.Dial(probe, "wss://"+host+Path, &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{Protocol}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		if resp != nil {
			stage := "ws-upgrade"
			switch resp.StatusCode {
			case 403, 404, 502:
				stage = fmt.Sprintf("ws-%d", resp.StatusCode)
			}
			return nil, &Failure{stage, fmt.Errorf("WebSocket %s 返回 HTTP %d，请检查反代升级、站点登录拦截和上游状态", Path, resp.StatusCode)}
		}
		var verify *tls.CertificateVerificationError
		if errors.As(err, &verify) {
			return nil, &Failure{"outer-tls", fmt.Errorf("外层 HTTPS 证书校验失败，请核对域名、证书链和时间 (%s)", Path)}
		}
		return nil, fmt.Errorf("无法连接 HTTPS 反代 %s，请核对 DNS、端口与 WebSocket", Path)
	}
	if ws.Subprotocol() != Protocol {
		ws.CloseNow()
		return nil, &Failure{"ws-upgrade", errors.New("管理通道协议不匹配，请核对控制器版本和 " + Path)}
	}
	// Only the handshake uses the dial timeout. The resulting connection can
	// outlive this request and carry both the event stream and many pulses.
	raw := Stream(context.Background(), ws)
	raw.(*stream).remote = remote
	cfg := pin.Clone()
	cfg.NextProtos = []string{"h2"}
	conn := tls.Client(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, fmt.Errorf("内层控制器身份校验失败: %w", err)
	}
	if conn.ConnectionState().NegotiatedProtocol != "h2" {
		raw.Close()
		return nil, &Failure{"version", errors.New("管理通道未协商 HTTP/2")}
	}
	return conn, nil
}
