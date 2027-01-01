package observe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

// A chained entry can reach only its first hop directly. The address in
// Tunnel is the selected exit, reachable only within the fixed prefix.
func nextEndpoint(l spec.Listener, endpoint string) bool {
	if l.Driver == "external" || l.ExternalProfile != "" || l.WireGuard != "" {
		return false
	}
	if l.FXP != nil && l.Role == "entry" {
		return endpoint != "" && l.FXP.Endpoint == endpoint
	}
	if endpoint == "" {
		return false
	}
	if len(l.RelayChain) != 0 {
		return l.RelayChain[0].Endpoint == endpoint
	}
	if l.Tunnel == nil {
		return l.Target == endpoint
	}
	return l.Tunnel.Endpoint == endpoint || l.Tunnel.Endpoint == "" && slices.Contains(l.Tunnel.Targets, endpoint)
}

// Match each job against the Node's active assignment a second time.
// Never accept an arbitrary probe endpoint from a URL or a browser.
func match(c spec.ProbeCommand, node string, listeners []spec.Listener) (spec.Listener, error) {
	for _, l := range listeners {
		if l.ID != c.ListenerID || l.NodeID != node {
			continue
		}
		if l.Driver == "external" || l.ExternalProfile != "" {
			return spec.Listener{}, errors.New("本机传输服务禁止直接探测落地")
		}
		if l.WireGuard != "" {
			return spec.Listener{}, errors.New("WireGuard 监听禁止通过主机网络探测")
		}
		// Legacy commands are limited to the original primary path. Only
		// negotiated commands may name a configured alternative listener.
		allowed := nextEndpoint(l, c.Endpoint)
		if b := c.Speed; b != nil {
			if !l.SpeedAllowed() || c.Trace != nil || b.Operation == "" || b.Generation <= 0 || c.ID == "" {
				break
			}
			allowed = l.SpeedEndpoint(b.NextListener, c.Endpoint)
			if c.Receive && c.NextPort == 0 && b.NextListener != "" {
				break
			}
		}
		if !c.Receive {
			if c.NextPort != 0 || c.NextSecret != "" || c.Peer != "" {
				break
			}
			if allowed {
				return l, nil
			}
			break
		}
		if l.GroupReceiver && c.Speed == nil {
			break
		}
		if c.Speed != nil && !l.ProbePeers(c.Speed.ExtraPeers) {
			break
		}
		if c.IXLease != "" && !c.VerifiedPort || !c.VerifiedPort && c.Port != EffectiveProbePort(node, listeners, c.LocalProbePort) || c.Port < 1024 || c.Port > 65535 || !l.SpeedSource(c.Peer) ||
			slices.ContainsFunc(listeners, func(x spec.Listener) bool { return x.NodeID == node && x.Port == c.Port }) {
			break
		}
		if c.NextPort == 0 {
			if c.Endpoint != "" || c.NextSecret != "" {
				break
			}
		} else {
			canRelay := l.Tunnel == nil || l.RelayHop && l.Tunnel.Protocol == "tcp" && l.Tunnel.Endpoint == ""
			if c.Speed != nil && (l.GroupReceiver || l.StageEndpoint(c.Speed.NextListener, c.Endpoint)) {
				canRelay = allowed
			}
			if c.Kind != "tcp-chain-rate" && c.Kind != "udp-chain-rate" || c.NextPort < 1024 || c.NextPort > 65535 || len(c.NextSecret) < 24 || !canRelay || !allowed {
				break
			}
		}
		return l, nil
	}
	return spec.Listener{}, errors.New("测试目标与当前监听或来源授权不匹配")
}
func Run(ctx context.Context, c spec.ProbeCommand, node string, listeners []spec.Listener, report func(spec.ProbeResult)) {
	r := spec.ProbeResult{ID: c.ID}
	if c.Datagram != nil || c.Kind == spec.DatagramKind {
		r.Status = "failed"
		r.Error = "需要已应用的诊断授权"
		report(r)
		return
	}
	l, e := match(c, node, listeners)
	if e == nil && c.Speed != nil && (c.Kind == "ping" || c.Kind == "tcp") {
		e = errors.New("负载设置仅适用于带宽测试")
	}
	if e == nil {
		switch c.Kind {
		case "ping", "tcp":
			if c.Receive {
				e = errors.New("不能在接收端发起连接")
				break
			}
			e = latency(ctx, c, l, &r)
		case "tcp-rate", "udp-rate", "tcp-chain-rate", "udp-chain-rate":
			if len(c.Secret) < 24 || c.Port < 1024 || c.Port > 65535 {
				e = errors.New("测速授权无效")
				break
			}
			meter, err := newMeter(c, report)
			if err != nil {
				e = err
				break
			}
			ready := func() { report(spec.ProbeResult{ID: c.ID, Status: "ready"}) }
			var x *spec.Throughput
			if c.Receive && c.NextPort != 0 {
				if c.Kind == "tcp-chain-rate" {
					r.Upload, r.Download, e = relayTCP(ctx, c, l, ready, meter)
				} else {
					r.Upload, r.Download, e = relayUDP(ctx, c, l, ready, meter)
				}
				break
			}
			if c.Kind == "tcp-rate" || c.Kind == "tcp-chain-rate" {
				x, e = testTCP(ctx, c, l, ready, meter)
			} else {
				x, e = testUDP(ctx, c, l, ready, meter)
			}
			if c.Receive {
				r.Upload = x
			} else {
				r.Download = x
			}
		default:
			e = errors.New("未知测试类型")
		}
	}
	if e != nil {
		r.Status = "failed"
		r.Error = e.Error()
		if c.Speed != nil {
			switch {
			case errors.Is(e, unix.EADDRINUSE):
				r.Error = "测速端口已被占用，请检查专用端口设置"
			case errors.Is(e, unix.ECONNREFUSED):
				proto := "TCP"
				if c.Kind == "udp-rate" || c.Kind == "udp-chain-rate" {
					proto = "UDP"
				}
				port := c.Port
				if c.NextPort > 0 {
					port = c.NextPort
				}
				r.Error = fmt.Sprintf("%s 测速连接被拒绝，请核验相邻入口端口 %d、接收端映射及防火墙", proto, port)
			case ctx.Err() != nil || errors.Is(e, context.DeadlineExceeded):
				r.Error = "测速已取消或超时，请检查管理连接、来源 IP 和防火墙"
			}
		}
	} else {
		r.Status = "done"
	}
	if len(r.Error) > 500 {
		r.Error = r.Error[:500]
	}
	report(r)
}

func latency(ctx context.Context, c spec.ProbeCommand, l spec.Listener, r *spec.ProbeResult) error {
	protocol := l.Protocol
	if l.Tunnel != nil && l.Tunnel.Endpoint == "" {
		protocol = l.Tunnel.Protocol
	}
	if l.Tunnel != nil && l.Tunnel.Endpoint != "" {
		protocol = "tcp"
	}
	if c.Kind == "tcp" && protocol == "udp" {
		return errors.New("仅 UDP 业务，未发起 TCP 检测")
	}
	host, _, e := net.SplitHostPort(c.Endpoint)
	if e != nil {
		return e
	}
	var last error
	for i := range 3 {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(180 * time.Millisecond):
			}
		}
		test, cancel := context.WithTimeout(ctx, 1300*time.Millisecond)
		start := time.Now()
		var err error
		if c.Kind == "ping" {
			err = ping(test, host)
		} else {
			var conn net.Conn
			conn, err = (&net.Dialer{}).DialContext(test, "tcp", c.Endpoint)
			if err == nil {
				conn.Close()
			}
		}
		ms := float64(time.Since(start)) / float64(time.Millisecond)
		cancel()
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			return fmt.Errorf("系统未授权此项探测 (%v)", err)
		}
		r.Attempts++
		if err != nil {
			last = err
			continue
		}
		r.Received++
		r.Average += (ms - r.Average) / float64(r.Received)
		if r.Received == 1 || ms < r.Min {
			r.Min = ms
		}
		r.Max = max(r.Max, ms)
	}
	if r.Received == 0 {
		return last
	}
	return nil
}

// Use only unprivileged ICMP echo datagram sockets, never raw sockets or a
// shell. Some kernels replace the identifier. Match the source, sequence and nonce.
func ping(ctx context.Context, host string) error {
	list, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return e
	}
	if len(list) == 0 {
		return errors.New("找不到目标 IP")
	}
	ip := list[0].Unmap()
	if (!ip.IsGlobalUnicast() && !ip.IsLoopback()) || ip.Zone() != "" {
		return errors.New("目标并非单播地址")
	}
	family, proto, request, answer := unix.AF_INET, unix.IPPROTO_ICMP, byte(8), byte(0)
	var dst unix.Sockaddr
	if ip.Is6() {
		family, proto, request, answer = unix.AF_INET6, unix.IPPROTO_ICMPV6, 128, 129
		dst = &unix.SockaddrInet6{Addr: ip.As16()}
	} else {
		dst = &unix.SockaddrInet4{Addr: ip.As4()}
	}
	fd, e := unix.Socket(family, unix.SOCK_DGRAM, proto)
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	unix.CloseOnExec(fd)
	if e = unix.SetNonblock(fd, true); e != nil {
		return e
	}
	packet := make([]byte, 24)
	packet[0] = request
	rand.Read(packet[4:])
	if ip.Is4() {
		var sum uint32
		for i := 0; i < len(packet); i += 2 {
			sum += uint32(binary.BigEndian.Uint16(packet[i:]))
		}
		for sum > 65535 {
			sum = (sum >> 16) + (sum & 65535)
		}
		binary.BigEndian.PutUint16(packet[2:4], ^uint16(sum))
	}
	if e = unix.Sendto(fd, packet, 0, dst); e != nil {
		return e
	}
	raw := make([]byte, 256)
	for ctx.Err() == nil {
		n, peer, err := unix.Recvfrom(fd, raw, 0)
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
			_, err = unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 50)
			if err != nil && !errors.Is(err, unix.EINTR) {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		var from netip.Addr
		switch p := peer.(type) {
		case *unix.SockaddrInet4:
			from = netip.AddrFrom4(p.Addr)
		case *unix.SockaddrInet6:
			from = netip.AddrFrom16(p.Addr)
		}
		if from != ip || n < len(packet) {
			continue
		}
		data := raw[:n]
		// Darwin datagram sockets may include a leading IP header.
		if len(data) > len(packet) && data[0]>>4 == 4 {
			size := int(data[0]&15) * 4
			if size > len(data) {
				continue
			}
			data = data[size:]
		}
		if len(data) == len(packet) && data[0] == answer && data[1] == 0 && bytes.Equal(data[6:], packet[6:]) {
			return nil
		}
	}
	return ctx.Err()
}
