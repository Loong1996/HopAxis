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
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

const (
	tcpVolume  = 8 << 20
	udpPackets = 1000
	packetSize = 1200
)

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
	return e == nil && err == nil && remote.Addr().Unmap() == peer.Unmap()
}
func tcpHandshake(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func(), beforeAck func() error) (net.Conn, error) {
	var conn net.Conn
	addr := address(c, l)
	client, server := auth(c.Secret, []byte("client")), auth(c.Secret, []byte("server"))
	if c.Receive {
		ln, e := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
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
		remote, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", addr)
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
func testTCP(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func()) (*spec.Throughput, error) {
	conn, e := tcpHandshake(ctx, c, l, ready, nil)
	if e != nil {
		return nil, e
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	send := func() error {
		b := make([]byte, 32<<10)
		lim := rate.NewLimiter(12500000, len(b))
		for sent := 0; sent < tcpVolume; sent += len(b) {
			if e := lim.WaitN(ctx, len(b)); e != nil {
				return e
			}
			if _, e := conn.Write(b); e != nil {
				return e
			}
		}
		return nil
	}
	recv := func() (*spec.Throughput, error) {
		start := time.Now()
		n, e := io.CopyN(io.Discard, conn, tcpVolume)
		if e != nil {
			return nil, e
		}
		return result(n, time.Since(start)), nil
	}
	if c.Receive {
		x, e := recv()
		if e != nil {
			return nil, e
		}
		return x, send()
	}
	if e := send(); e != nil {
		return nil, e
	}
	return recv()
}

type datagrams struct {
	conn net.PacketConn
	peer net.Addr
	key  string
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
		if seq < 0 || seq >= udpPackets || delta < 0 || delta > 10*time.Second {
			continue
		}
		return b[0], seq, delta, addr, nil
	}
}
func (d *datagrams) send(ctx context.Context, kind byte) error {
	lim := rate.NewLimiter(1000, 3)
	begin := time.Now()
	for i := range udpPackets {
		if e := lim.Wait(ctx); e != nil {
			return e
		}
		if e := d.write(kind, i, time.Since(begin)); e != nil {
			return e
		}
	}
	return nil
}
func (d *datagrams) recv(kind byte) (*spec.Throughput, error) { return d.transfer(kind, nil) }
func (d *datagrams) transfer(kind byte, through *datagrams) (*spec.Throughput, error) {
	var first, last time.Time
	var prev time.Duration
	var jitter float64
	var seen [udpPackets]bool
	count := 0
	d.conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	for count < udpPackets {
		k, seq, sent, _, e := d.read()
		if e != nil {
			var timeout net.Error
			if count > 0 && errors.As(e, &timeout) && timeout.Timeout() {
				break
			}
			return nil, e
		}
		if k != kind || seen[seq] {
			continue
		}
		seen[seq] = true
		if through != nil {
			if err := through.write(kind, seq, sent); err != nil {
				return nil, err
			}
		}
		now := time.Now()
		if count == 0 {
			first = now
		} else {
			diff := math.Abs(float64(now.Sub(last)-(sent-prev))) / float64(time.Millisecond)
			jitter += (diff - jitter) / float64(count)
		}
		last = now
		prev = sent
		count++
		d.conn.SetReadDeadline(now.Add(600 * time.Millisecond))
	}
	// Account for lost leading/trailing packets with the intended one-second window.
	x := result(int64(count*packetSize), max(time.Second, last.Sub(first)))
	x.Loss = 100 * float64(udpPackets-count) / udpPackets
	x.Jitter = jitter
	return x, nil
}
func udpHandshake(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func(), beforeAck func() error) (*datagrams, error) {
	addr := address(c, l)
	bind := addr
	var remote net.Addr
	if !c.Receive {
		peer, e := net.ResolveUDPAddr("udp", addr)
		if e != nil {
			return nil, e
		}
		remote = peer
		bind = "0.0.0.0:0"
		if peer.IP.To4() == nil {
			bind = "[::]:0"
		}
	}
	pc, e := (&net.ListenConfig{}).ListenPacket(ctx, "udp", bind)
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
	d := datagrams{conn: pc, peer: remote, key: c.Secret}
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
func testUDP(ctx context.Context, c spec.ProbeCommand, l spec.Listener, ready func()) (*spec.Throughput, error) {
	d, e := udpHandshake(ctx, c, l, ready, nil)
	if e != nil {
		return nil, e
	}
	defer d.conn.Close()
	stop := context.AfterFunc(ctx, func() { d.conn.Close() })
	defer stop()
	if c.Receive {
		x, e := d.recv('u')
		if e != nil {
			return nil, e
		}
		return x, d.send(ctx, 'd')
	}
	if e = d.send(ctx, 'u'); e != nil {
		return nil, e
	}
	return d.recv('d')
}
