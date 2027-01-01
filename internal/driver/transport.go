package driver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/coder/websocket"
)

type proxyInfo struct{ from, to netip.AddrPort }

var proxyMagic = []byte("\r\n\r\n\x00\r\nQUIT\n")
var errHeader = errors.New("unsupported or invalid PROXY header")

func prepareTransport(c *config) error {
	t := c.Transport
	if t == nil {
		return nil
	}
	if c.Role != "entry" {
		return errors.New("transport options require entry listener")
	}
	if err := t.Validate(c.Protocol, c.Driver); err != nil {
		return err
	}
	v := *t
	v.ProxyTrusted = slices.Clone(t.ProxyTrusted)
	c.Transport = &v
	if v.FastOpen && !hasTFO() {
		return errors.New("TCP Fast Open server support unavailable")
	}
	for _, src := range v.ProxyTrusted {
		p, err := netip.ParsePrefix(src)
		if err != nil {
			a, e := netip.ParseAddr(src)
			if e != nil {
				return err
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		if p.Addr().BitLen() == c.address.Addr().BitLen() {
			c.trusted = append(c.trusted, p)
		}
	}
	if v.ProxyReceive && len(c.trusted) == 0 {
		return errors.New("no trusted proxy for listener address family")
	}
	return nil
}

func (c *config) trustedPeer(ip netip.Addr) bool {
	if c.Transport == nil || !c.Transport.ProxyReceive {
		return c.accepts(ip)
	}
	for _, prefix := range c.trusted {
		if prefix.Contains(ip.Unmap()) {
			return true
		}
	}
	return false
}
func readProxy(r *bufio.Reader) (proxyInfo, error) {
	var info proxyInfo
	first, e := r.Peek(1)
	if e != nil {
		return info, e
	}
	if first[0] == 'P' {
		b, err := r.ReadSlice('\n')
		if err != nil || len(b) > 107 || !bytes.HasSuffix(b, []byte("\r\n")) {
			return info, errHeader
		}
		parts := strings.Split(string(b[:len(b)-2]), " ")
		if len(parts) != 6 || parts[0] != "PROXY" || parts[1] != "TCP4" && parts[1] != "TCP6" {
			return info, errHeader
		}
		ipPort := func(addr, raw string) (netip.AddrPort, error) {
			ip, e := netip.ParseAddr(addr)
			if e != nil || ip.Zone() != "" || ip.Is4() != (parts[1] == "TCP4") {
				return netip.AddrPort{}, errHeader
			}
			port, e := strconv.ParseUint(raw, 10, 16)
			if e != nil {
				return netip.AddrPort{}, errHeader
			}
			return netip.AddrPortFrom(ip, uint16(port)), nil
		}
		if info.from, err = ipPort(parts[2], parts[4]); err != nil {
			return info, err
		}
		if info.to, err = ipPort(parts[3], parts[5]); err != nil {
			return info, err
		}
	} else {
		var hdr [16]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return info, err
		}
		if !bytes.Equal(hdr[:12], proxyMagic) || hdr[12] != 0x21 || hdr[13] != 0x11 && hdr[13] != 0x21 {
			return info, errHeader
		}
		n := int(binary.BigEndian.Uint16(hdr[14:]))
		size := 4
		if hdr[13] == 0x21 {
			size = 16
		}
		if n < 2*size+4 || n > 520 {
			return info, errHeader
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return info, err
		}
		from, _ := netip.AddrFromSlice(b[:size])
		to, _ := netip.AddrFromSlice(b[size : 2*size])
		info.from = netip.AddrPortFrom(from, binary.BigEndian.Uint16(b[2*size:]))
		info.to = netip.AddrPortFrom(to, binary.BigEndian.Uint16(b[2*size+2:]))
	}
	for _, a := range []netip.AddrPort{info.from, info.to} {
		ip := a.Addr()
		if ip.Is4In6() || ip.IsUnspecified() || ip.IsMulticast() || a.Port() == 0 {
			return info, errHeader
		}
	}
	return info, nil
}
func (p proxyInfo) marshal(version string) []byte {
	from, to := p.from.Addr().WithZone(""), p.to.Addr().WithZone("")
	if version == "v1" {
		return []byte(fmt.Sprintf("PROXY TCP%d %s %s %d %d\r\n", map[bool]int{true: 4, false: 6}[from.Is4()], from, to, p.from.Port(), p.to.Port()))
	}
	fam := byte(0x11)
	if from.Is6() {
		fam = 0x21
	}
	out := append(slices.Clone(proxyMagic), 0x21, fam)
	out = binary.BigEndian.AppendUint16(out, uint16(from.BitLen()/4+4))
	out = append(out, from.AsSlice()...)
	out = append(out, to.AsSlice()...)
	out = binary.BigEndian.AppendUint16(out, p.from.Port())
	return binary.BigEndian.AppendUint16(out, p.to.Port())
}

type bufferedClient struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedClient) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *bufferedClient) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Conn.Close()
}

// Verify the adjacent proxy before reading its declaration, then apply
// client ACLs and IP/connection limits to the declared source address.
func (w *worker) forwardClient(conn net.Conn) {
	defer func() { <-w.slots.tcp }()
	defer conn.Close()
	unhook := context.AfterFunc(w.ctx, func() { conn.Close() })
	defer unhook()
	if w.cfg.Strategy == "reverse-accept" {
		w.acceptReverse(conn)
		return
	}
	if w.cfg.exit() {
		w.serveRelay(conn)
		return
	}
	var audit *observation
	phase := "setup_failed"
	if w.slots.recorder.Load() != nil {
		audit = w.observe("tcp", auditSocket(conn.RemoteAddr()), auditSocket(conn.LocalAddr()))
		defer func() { audit.finish(phase) }()
	}
	var client net.Conn = conn
	if w.cfg.Role == "transit" && w.cfg.FXP != nil && w.cfg.FXP.Routed && w.cfg.Driver != "fxp-v2udp" {
		client = w.routeTCPClient(conn)
		if client == nil {
			return
		}
	}
	p := proxyInfo{conn.RemoteAddr().(*net.TCPAddr).AddrPort(), conn.LocalAddr().(*net.TCPAddr).AddrPort()}
	t := w.cfg.Transport
	if t != nil && t.ProxyReceive {
		r := bufio.NewReaderSize(conn, 536)
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		var e error
		p, e = readProxy(r)
		if e != nil {
			w.tcpStats.failure("protocol")
			return
		}
		if audit != nil {
			audit.event.Declared = p.from.String()
		}
		if !w.policy.Load().accepts(p.from.Addr()) {
			phase = "denied"
			w.reject(p.from.Addr(), "tcp")
			return
		}
		_ = conn.SetReadDeadline(time.Time{})
		client = &bufferedClient{conn, r}
	}
	ctx, permit, accepted := w.admit(p.from.Addr())
	if !accepted {
		phase = "limited"
		w.tcpStats.failure("limit")
		return
	}
	defer permit.close()
	var filter *spec.NodeLimits
	if w.cfg.Role == "entry" {
		filter = w.policy.Load().NodeLimits
		var allowed bool
		client, allowed = w.slots.protocols.screen(client, filter)
		if !allowed {
			phase = "filtered"
			w.tcpStats.failure("protocol")
			return
		}
	}
	sample := w.tcpStats.begin()
	defer sample.finish()
	sample.audit = audit
	remote, err := w.dialTarget(ctx, "tcp", p.from.Addr())
	if err != nil {
		phase = "dial_failed"
		w.tcpStats.failedDial(err)
		return
	}
	rawRemote := remote
	if n, ok := remote.(*nativeConn); ok {
		remote = n.Conn
		closeFlow := context.AfterFunc(n.retire, func() { conn.Close(); n.Close() })
		defer closeFlow()
	}
	defer remote.Close()
	if w.cfg.fxpHTTPHost != "" {
		r := bufio.NewReaderSize(conn, 32<<10)
		if err := fxpRequestHost(conn, r, remote, w.cfg.fxpHTTPHost); err != nil {
			w.tcpStats.failure("setup")
			return
		}
		client = &bufferedClient{conn, r}
	}
	if t != nil {
		if t.TLSServerName != "" {
			stream, e := wrapStream(ctx, remote, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: t.TLSServerName}, t.WebSocketPath)
			if e != nil {
				w.tcpStats.failure("setup")
				return
			}
			remote = stream
			defer stream.Close()
		}
		if t.ProxySend != "" {
			_ = remote.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err = remote.Write(p.marshal(t.ProxySend)); err != nil {
				w.tcpStats.failure("setup")
				return
			}
			_ = remote.SetWriteDeadline(time.Time{})
		}
	}
	if filter != nil && filter.InspectReply {
		remote = &responseStream{Conn: remote, counts: &w.slots.protocols, policy: filter}
	}
	sample.connected()
	audit.connected(rawRemote)
	phase = "closed"
	w.pipeSourceTCP(ctx, client, remote, p.from.Addr(), permit, sample)
}

// Upgrade the *existing* routed connection. Redirects and additional dials
// must never allow a remote server to choose a new forwarding destination.
func wrapStream(ctx context.Context, raw net.Conn, conf *tls.Config, path string) (net.Conn, error) {
	handshake, stop := context.WithTimeout(ctx, dialTimeout)
	defer stop()
	tc := tls.Client(raw, conf)
	if e := tc.HandshakeContext(handshake); e != nil {
		return nil, e
	}
	if path == "" {
		return tc, nil
	}
	ws, e := dialWebSocket(handshake, tc, conf.ServerName, path, 0)
	if e != nil {
		return nil, e
	}
	return websocket.NetConn(ctx, ws, websocket.MessageBinary), nil
}

func dialWebSocket(handshake context.Context, tc *tls.Conn, name, path string, headerLimit int64) (*websocket.Conn, error) {
	var used atomic.Bool
	tr := &http.Transport{DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
		if used.Swap(true) {
			return nil, errors.New("refused redial")
		}
		return tc, nil
	}, MaxResponseHeaderBytes: headerLimit}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if strings.Contains(name, ":") {
		name = "[" + name + "]"
	}
	target := url.URL{Scheme: "wss", Host: name, Path: path}
	ws, _, e := websocket.Dial(handshake, target.String(), &websocket.DialOptions{HTTPClient: client})
	return ws, e
}
