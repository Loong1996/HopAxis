package observe

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

const packetSize = spec.SpeedPacketSize

func address(c spec.ProbeCommand, l spec.Listener) string {
	host := l.Bind
	if !c.Receive {
		host, _, _ = net.SplitHostPort(c.Endpoint)
	}
	return net.JoinHostPort(host, strconv.Itoa(c.Port))
}
func result(volume int64, d time.Duration) *spec.Throughput {
	seconds := max(0.001, d.Seconds())
	return &spec.Throughput{Bytes: volume, Seconds: seconds, Mbps: float64(volume) * 8 / seconds / 1e6}
}
func auth(secret string, data []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(data)
	return mac.Sum(nil)
}
func allowed(addr net.Addr, c spec.ProbeCommand) bool {
	remote, e := netip.ParseAddrPort(addr.String())
	peer, err := netip.ParseAddr(c.Peer)
	if e != nil || err != nil {
		return false
	}
	ip := remote.Addr().Unmap()
	if ip == peer.Unmap() {
		return true
	}
	if c.Speed != nil {
		return slices.Contains(c.Speed.ExtraPeers, ip.String())
	}
	return c.Datagram != nil && slices.Contains(c.Datagram.ExtraPeers, ip.String())
}
func tcpHandshake(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func(), beforeAck func() error) (net.Conn, error) {
	return tcpHandshakeWith(ctx, c, l, ready, beforeAck, nil)
}
func tcpHandshakeWith(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func(), beforeAck func() error, private CarrierSockets) (net.Conn, error) {
	var conn net.Conn
	addr := address(c, l)
	client, server := auth(c.Secret, []byte("client")), auth(c.Secret, []byte("server"))
	if c.Receive {
		var ln net.Listener
		var e error
		if private != nil {
			ln, e = private.PrivateListen()
		} else {
			ln, e = (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		}
		if e != nil {
			return nil, e
		}
		defer ln.Close()
		stop := context.AfterFunc(ctx, func() { ln.Close() })
		defer stop()
		ready()
		for {
			peer, e := ln.Accept()
			if e != nil {
				return nil, e
			}
			if !allowed(peer.RemoteAddr(), c) {
				peer.Close()
				continue
			}
			peer.SetDeadline(time.Now().Add(2 * time.Second))
			b := make([]byte, len(client))
			if _, e = io.ReadFull(peer, b); e == nil && hmac.Equal(b, client) {
				if beforeAck != nil {
					if e = beforeAck(); e != nil {
						peer.Close()
						return nil, e
					}
				}
				peer.SetDeadline(time.Now().Add(15 * time.Second))
				if _, e = peer.Write(server); e != nil {
					peer.Close()
					return nil, e
				}
				conn = peer
				break
			}
			peer.Close()
		}
		ln.Close()
	} else {
		var remote net.Conn
		var e error
		if private != nil {
			remote, e = private.PrivateTCP(ctx)
		} else {
			if c.DialIP != "" || c.DialFamily != "" {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ip, err := verifiedAddress(ctx, net.DefaultResolver, host, c.DialFamily, c.DialIP, true)
				if err != nil {
					return nil, err
				}
				addr = net.JoinHostPort(ip.String(), port)
			}
			remote, e = (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", addr)
		}
		if e != nil {
			return nil, e
		}
		conn = remote
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	if !c.Receive {
		if _, e := conn.Write(client); e != nil {
			conn.Close()
			return nil, e
		}
		b := make([]byte, len(server))
		if _, e := io.ReadFull(conn, b); e != nil || !hmac.Equal(b, server) {
			conn.Close()
			return nil, errors.New("测速接收端身份确认失败")
		}
	}
	return conn, nil
}
func testTCP(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func(), meter *speedMeter) (*spec.Throughput, error) {
	conn, e := tcpHandshakeWith(ctx, c, l, ready, nil, meter.private)
	if e == nil && meter.connected != nil {
		meter.connected()
	}
	if e != nil {
		return nil, e
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if c.Receive {
		x, e := meter.tcp(ctx, 'u', conn, nil)
		if e != nil {
			return x, e
		}
		meter.report('u', x)
		_, e = meter.tcp(ctx, 'd', nil, conn)
		return x, e
	}
	if _, e = meter.tcp(ctx, 'u', nil, conn); e != nil {
		return nil, e
	}
	return meter.tcp(ctx, 'd', conn, nil)
}

type datagrams struct {
	meter *speedMeter
	conn  net.PacketConn
	peer  net.Addr
	key   string
}

func (d *datagrams) write(kind byte, seq int, delta time.Duration) error {
	var b [packetSize]byte
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:5], uint32(seq))
	binary.BigEndian.PutUint64(b[5:13], uint64(delta))
	copy(b[13:45], auth(d.key, b[:13]))
	_, err := d.conn.WriteTo(b[:], d.peer)
	return err
}
func (d *datagrams) read() (byte, int, time.Duration, net.Addr, error) {
	var b [packetSize + 1]byte
	for {
		n, addr, err := d.conn.ReadFrom(b[:])
		if err != nil {
			return 0, 0, 0, nil, err
		}
		if n != packetSize || d.peer != nil && addr.String() != d.peer.String() {
			continue
		}
		if !hmac.Equal(b[13:45], auth(d.key, b[:13])) {
			continue
		}
		seq := int(binary.BigEndian.Uint32(b[1:5]))
		delta := time.Duration(binary.BigEndian.Uint64(b[5:13]))
		if seq < 0 || seq >= d.meter.volume/packetSize || delta < 0 || delta > 80*time.Second || !d.meter.extended && delta > 10*time.Second {
			continue
		}
		return b[0], seq, delta, addr, nil
	}
}
func (d *datagrams) send(ctx context.Context, kind byte) error {
	lim := d.limiter()
	begin := time.Now()
	if d.meter.publish != nil {
		lim.AllowN(begin, lim.Burst())
	}
	for i := range d.meter.volume / packetSize {
		if e := lim.Wait(ctx); e != nil {
			return e
		}
		if e := d.write(kind, i, time.Since(begin)); e != nil {
			return e
		}
	}
	return nil
}
func (d *datagrams) limiter() *rate.Limiter {
	pps := float64(d.meter.perSecond) / packetSize
	return rate.NewLimiter(rate.Limit(pps), max(3, int(pps/250)))
}

func (d *datagrams) transfer(ctx context.Context, kind byte, through *datagrams) (*spec.Throughput, error) {
	var last time.Time
	var prev time.Duration
	var jitter float64
	packets := d.meter.volume / packetSize
	seen := make([]bool, packets)
	count := 0
	lim := d.limiter()
	window := d.meter.window()
	record := func(final bool) *spec.Throughput {
		x := window.read(count*packetSize, last, final)
		if x != nil {
			x.Jitter = jitter
			// Loss is only known once the receive window has closed.
			if final {
				x.Loss = 100 * float64(packets-count) / float64(packets)
			}
		}
		return x
	}
	d.conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	for count < packets {
		k, seq, sent, _, e := d.read()
		if e != nil {
			var timeout net.Error
			if count > 0 && errors.As(e, &timeout) && timeout.Timeout() {
				break
			}
			return record(true), e
		}
		if k != kind || seen[seq] {
			continue
		}
		seen[seq] = true
		now := time.Now()
		if count > 0 {
			diff := math.Abs(float64(now.Sub(last)-(sent-prev))) / float64(time.Millisecond)
			jitter += (diff - jitter) / float64(count)
		}
		last, prev = now, sent
		count++
		d.meter.report(kind, record(false))
		if through != nil {
			if err := lim.Wait(ctx); err != nil {
				return record(true), err
			}
			if err := through.write(kind, seq, sent); err != nil {
				return record(true), err
			}
		}
		d.conn.SetReadDeadline(now.Add(600 * time.Millisecond))
	}
	return record(true), nil
}

func udpHandshake(ctx context.Context, c spec.ProbeCommand, l spec.Listener, meter *speedMeter, ready func(), beforeAck func() error) (*datagrams, error) {
	addr := address(c, l)
	bind := addr
	var remote net.Addr
	if !c.Receive {
		// Respect cancellation and the same deadline as the transfer, even
		// when an existing registered dial address uses a DNS name.
		host, _, e := net.SplitHostPort(addr)
		if e != nil || host == "" {
			return nil, errors.New("测速下一跳地址无效")
		}
		peer, e := verifiedAddress(ctx, net.DefaultResolver, host, c.DialFamily, c.DialIP, true)
		if e != nil {
			return nil, e
		}
		remote = net.UDPAddrFromAddrPort(netip.AddrPortFrom(peer, uint16(c.Port)))
		bind = "0.0.0.0:0"
		if peer.Is6() {
			bind = "[::]:0"
		}
	}
	var pc net.PacketConn
	var e error
	if meter.private != nil {
		pc, e = meter.private.PrivateUDP()
	} else {
		pc, e = (&net.ListenConfig{}).ListenPacket(ctx, "udp", bind)
	}
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			pc.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { pc.Close() })
	defer stop()
	d := datagrams{meter: meter, conn: pc, peer: remote, key: c.Secret}
	if c.Receive {
		ready()
		for {
			k, _, _, addr, e := d.read()
			if e != nil {
				return nil, e
			}
			if k == 'h' && allowed(addr, c) {
				d.peer = addr
				break
			}
		}
		if beforeAck != nil {
			if e = beforeAck(); e != nil {
				return nil, e
			}
		}
		if e := d.write('a', 0, 0); e != nil {
			return nil, e
		}
		ok = true
		return &d, nil
	}
	if e := d.write('h', 0, 0); e != nil {
		return nil, e
	}
	pc.SetReadDeadline(time.Now().Add(3 * time.Second))
	k, _, _, _, e := d.read()
	if e != nil || k != 'a' {
		return nil, errors.New("未收到测速接收端的有效确认")
	}
	ok = true
	return &d, nil
}
func testUDP(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func(), meter *speedMeter) (*spec.Throughput, error) {
	d, e := udpHandshake(ctx, c, l, meter, ready, nil)
	if e == nil && meter.connected != nil {
		meter.connected()
	}
	if e != nil {
		return nil, e
	}
	defer d.conn.Close()
	stop := context.AfterFunc(ctx, func() { d.conn.Close() })
	defer stop()
	if c.Receive {
		x, e := d.transfer(ctx, 'u', nil)
		if e != nil {
			return x, e
		}
		meter.report('u', x)
		return x, d.send(ctx, 'd')
	}
	if e = d.send(ctx, 'u'); e != nil {
		return nil, e
	}
	return d.transfer(ctx, 'd', nil)
}
