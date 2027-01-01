package observe

import (
	"context"
	"crypto/hmac"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

func datagramListener(c spec.ProbeCommand, node string, a spec.Assignment) (spec.Listener, bool) {
	b := c.Datagram
	if c.Kind != spec.DatagramKind || c.ID == "" || b == nil || b.Operation == "" || a.Operation != b.Operation || a.Generation != b.Generation || a.Generation <= 0 ||
		c.Speed != nil || c.Trace != nil || c.NextPort != 0 || c.NextSecret != "" || EffectiveProbePort(node, a.Listeners, c.LocalProbePort) == 0 ||
		c.ListenerID == "" || time.Until(c.Expires) <= 0 || time.Until(c.Expires) > 35*time.Second {
		return spec.Listener{}, false
	}
	for _, l := range a.Listeners {
		if l.ID != c.ListenerID || l.NodeID != node || !l.SpeedAllowed() {
			continue
		}
		if b.External {
			return l, !c.Receive && b.NextListener == "" && b.Family == "" && len(b.ExtraPeers) == 0 && c.Peer == "" && c.Secret == "" && c.Port == 0 && l.UDPDestination(c.Endpoint)
		}
		if len(c.Secret) < 32 || len(c.Secret) > 128 || c.Port < 1024 || c.Port > 65535 {
			break
		}
		if c.Receive {
			return l, c.Endpoint == "" && b.NextListener == "" && b.Family == "" && (c.VerifiedPort || c.IXLease == "" && c.Port == EffectiveProbePort(node, a.Listeners, c.LocalProbePort)) &&
				l.SpeedSource(c.Peer) && l.ProbePeers(b.ExtraPeers) && !slices.ContainsFunc(a.Listeners, func(v spec.Listener) bool { return v.NodeID == node && v.Port == c.Port })
		}
		return l, c.Peer == "" && len(b.ExtraPeers) == 0 && (b.Family == "ipv4" || b.Family == "ipv6") && l.SpeedEndpoint(b.NextListener, c.Endpoint)
	}
	return spec.Listener{}, false
}

// RunDatagram is only reached via a negotiated, expiring command. No
// diagnostic traffic passes through user listeners or their billing path.
func RunDatagram(ctx context.Context, c spec.ProbeCommand, node string, a spec.Assignment, report func(spec.ProbeResult)) {
	l, ok := datagramListener(c, node, a)
	result := spec.ProbeResult{ID: c.ID, Status: "failed"}
	if !ok {
		result.Error = "UDP 任务与本机授权、监听或配置代次不符"
		report(result)
		return
	}
	child, cancel := context.WithDeadline(ctx, c.Expires)
	defer cancel()
	var m spec.DatagramMeasurement
	var err error
	if c.Receive {
		err = receiveDatagrams(child, c, l, &m, func() { report(spec.ProbeResult{ID: c.ID, Status: "ready"}) })
	} else {
		err = sendDatagrams(child, c, l, &m)
	}
	switch {
	case child.Err() != nil:
		result.Error = "UDP 任务已取消或过期"
	case errors.Is(err, unix.EADDRINUSE):
		result.Error = "UDP 诊断端口已占用，请调整节点的测速端口"
	case errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM):
		result.Error = "节点未获系统网络权限"
	case err != nil:
		result.Error = "无法完成 UDP 测量，请核对地址族、网络与防火墙"
	default:
		result.Status = "done"
		result.Datagram = &m
	}
	report(result)
}

// Each sequence number can elicit exactly one same-sized response. Request
// and response tags differ and the key belongs to one hop of one test.
const packetLen = 48

func checkPacket(key string, direction byte, seq int, elapsed time.Duration) []byte {
	b := make([]byte, packetLen)
	b[0], b[1] = direction, byte(seq)
	binary.BigEndian.PutUint64(b[8:], uint64(elapsed.Microseconds()))
	copy(b[16:], auth(key, b[:16]))
	return b
}
func validPacket(b []byte, key string, direction byte) bool {
	return len(b) == packetLen && b[0] == direction && int(b[1]) < spec.DatagramCount &&
		binary.BigEndian.Uint64(b[8:]) <= 35000000 && hmac.Equal(b[16:], auth(key, b[:16]))
}

type arrivals struct {
	seen          [spec.DatagramCount]bool
	last          int
	sent, arrival int64
	jitter        float64
	pairs         int
}

// Mean absolute packet delay variation between successive in-order samples.
// Subtract intervals, never compare wall clocks on different machines.
func (a *arrivals) add(buf []byte, elapsed time.Duration, m *spec.DatagramMeasurement) bool {
	seq := int(buf[1])
	if a.seen[seq] {
		return false
	}
	a.seen[seq] = true
	sent := int64(binary.BigEndian.Uint64(buf[8:]))
	if m.Received > 0 && seq > a.last && sent >= a.sent {
		a.pairs++
		a.jitter += math.Abs(float64(elapsed.Microseconds() - a.arrival - (sent - a.sent)))
		m.Jitter = a.jitter / float64(a.pairs) / 1000
	}
	if m.Received == 0 || seq > a.last {
		a.last, a.sent, a.arrival = seq, sent, elapsed.Microseconds()
	}
	m.Received++
	m.Verdict = "reply"
	return true
}
func receiveDatagrams(ctx context.Context, c spec.ProbeCommand, l spec.Listener, m *spec.DatagramMeasurement, ready func()) error {
	sock, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp", address(c, l))
	if err != nil {
		return err
	}
	defer sock.Close()
	defer context.AfterFunc(ctx, func() { sock.Close() })()
	start := time.Now()
	sock.SetReadDeadline(start.Add(10 * time.Second))
	ready()
	m.Verdict = "silent"
	var received arrivals
	var buf [packetLen + 1]byte
	for range 192 {
		n, peer, e := sock.ReadFrom(buf[:])
		if e != nil {
			if timeoutError(e) {
				return nil
			}
			return e
		}
		if !allowed(peer, c) || !validPacket(buf[:n], c.Secret, 'Q') || !received.add(buf[:n], time.Since(start), m) {
			continue
		}
		if m.Received == 1 {
			sock.SetReadDeadline(time.Now().Add(1800 * time.Millisecond))
		}
		if _, e = sock.WriteTo(checkPacket(c.Secret, 'R', int(buf[1]), time.Since(start)), peer); e != nil {
			return e
		}
		m.Sent++
		if m.Received == spec.DatagramCount {
			return nil
		}
	}
	return errors.New("接收端过忙")
}

func timeoutError(err error) bool {
	var e net.Error
	return errors.As(err, &e) && e.Timeout()
}
func datagramEndpoint(ctx context.Context, c spec.ProbeCommand, l spec.Listener) (netip.AddrPort, error) {
	host, port, e := net.SplitHostPort(c.Endpoint)
	if e != nil {
		return netip.AddrPort{}, e
	}
	family := c.Datagram.Family
	if c.Datagram.External {
		family = l.TargetFamily
	} else {
		port = strconv.Itoa(c.Port)
	}
	v, e := strconv.ParseUint(port, 10, 16)
	if e != nil || v == 0 {
		return netip.AddrPort{}, errors.New("无效端口")
	}
	if c.DialIP != "" {
		if c.Datagram.External {
			return netip.AddrPort{}, errors.New("外部落地不接受相邻地址")
		}
		ip, err := verifiedAddress(ctx, net.DefaultResolver, host, family, c.DialIP, true)
		if err != nil {
			return netip.AddrPort{}, err
		}
		return netip.AddrPortFrom(ip, uint16(v)), nil
	}
	network := "ip"
	if family == "ipv4" {
		network = "ip4"
	} else if family == "ipv6" {
		network = "ip6"
	}
	ips, e := net.DefaultResolver.LookupNetIP(ctx, network, host)
	if e != nil {
		return netip.AddrPort{}, e
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		if ip.Zone() == "" && (ip.IsGlobalUnicast() || ip.IsLoopback()) && (family == "" || ip.Is4() == (family == "ipv4")) {
			return netip.AddrPortFrom(ip, uint16(v)), nil
		}
	}
	return netip.AddrPort{}, errors.New("没有可用单播地址")
}
func sendDatagrams(ctx context.Context, c spec.ProbeCommand, l spec.Listener, m *spec.DatagramMeasurement) error {
	child, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	dest, err := datagramEndpoint(child, c, l)
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{}).DialContext(child, "udp", dest.String())
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(child, func() { conn.Close() })()
	m.Verdict = "silent"
	if c.Datagram.External {
		// A single empty datagram carries no authentication or application
		// material. A successful UDP write is not a positive response.
		conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
		start := time.Now()
		if _, e := conn.Write(nil); e != nil {
			return e
		}
		m.Sent = 1
		var buf [1]byte
		_, e := conn.Read(buf[:])
		switch {
		case e == nil:
			m.Verdict = "reply"
			m.Received = 1
			m.RTT = float64(time.Since(start).Microseconds()) / 1000
		case errors.Is(e, unix.ECONNREFUSED):
			m.Verdict = "refused"
		case !timeoutError(e):
			return e
		}
		return nil
	}
	start := time.Now()
	var sent [spec.DatagramCount]time.Time
	var buf [packetLen + 1]byte
	var received arrivals
	for i := range spec.DatagramCount {
		sent[i] = time.Now()
		if _, e := conn.Write(checkPacket(c.Secret, 'Q', i, time.Since(start))); e != nil {
			if errors.Is(e, unix.ECONNREFUSED) {
				if m.Received == 0 {
					m.Verdict = "refused"
				}
				return nil
			}
			return e
		}
		m.Sent++
		span := 50 * time.Millisecond
		if i+1 == spec.DatagramCount {
			span = 1300 * time.Millisecond
		}
		until := sent[i].Add(span)
		conn.SetReadDeadline(until)
		for time.Now().Before(until) {
			n, e := conn.Read(buf[:])
			if e != nil {
				if timeoutError(e) {
					break
				}
				if errors.Is(e, unix.ECONNREFUSED) {
					if m.Received == 0 {
						m.Verdict = "refused"
					}
					return nil
				}
				return e
			}
			if !validPacket(buf[:n], c.Secret, 'R') || int(buf[1]) > i || !received.add(buf[:n], time.Since(start), m) {
				continue
			}
			rtt := float64(time.Since(sent[buf[1]]).Microseconds()) / 1000
			m.RTT += (rtt - m.RTT) / float64(m.Received)
			if m.Received == spec.DatagramCount {
				return nil
			}
		}
	}
	return nil
}
