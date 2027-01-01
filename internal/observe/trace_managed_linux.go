package observe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

// Linux ping sockets also work in a minimal image without any system
// executables. The caller has already checked the one-time assignment,
// exact neighbor, fixed destination and node cooldown. No raw sockets.
func managedTrace(ctx context.Context, id, kind string, ip netip.Addr, tcp ...int) spec.ProbeResult {
	r := spec.ProbeResult{ID: id, Status: "failed"}
	count := 1
	if kind == "mtr" {
		count = 3
	}
	var b strings.Builder
	method := "ICMP"
	probe := managedEcho
	// Debian may disable unprivileged ping sockets. A fixed, assigned TCP
	// endpoint permits an ordinary connect with a hop limit instead. No raw
	// sockets, external commands, arbitrary targets, payload or system changes.
	if len(tcp) == 1 && tcp[0] > 0 && tcp[0] <= 65535 && !pingAvailable(ip) {
		method = "TCP"
		probe = func(cx context.Context, a netip.Addr, hop int, limit time.Duration) (netip.Addr, bool, error) {
			return tcpHop(cx, a, tcp[0], hop, limit)
		}
	}
	fmt.Fprintf(&b, "HopAxis %s - %s  %s\n", method, kind, ip)
	b.WriteString("Hop  Address                                    Sent  Reply   Loss    Avg(ms)\n")
	for hop := 1; hop <= 12; hop++ {
		seen := 0
		reached := false
		var ms float64
		label := "*"
		for i := 0; i < count; i++ {
			if ctx.Err() != nil {
				r.Error = "路由诊断已取消或超时"
				return r
			}
			now := time.Now()
			router, end, err := probe(ctx, ip, hop, time.Second/time.Duration(count))
			if err != nil {
				r.Error = "内置 ICMP 诊断不可用，请检查节点网络及本机 ping 套接字权限"
				if method == "TCP" {
					r.Error = "相邻 TCP 路由诊断未完成，请检查已部署的下一跳及网络"
				}
				return r
			}
			if router.IsValid() {
				seen++
				label = router.String()
				ms += float64(time.Since(now).Microseconds()) / 1000
				reached = reached || end
			}
		}
		if ctx.Err() != nil {
			r.Error = "路由诊断已取消或超时"
			return r
		}
		avg := "-"
		if seen > 0 {
			avg = fmt.Sprintf("%.2f", ms/float64(seen))
		}
		fmt.Fprintf(&b, "%2d   %-40s   %d      %d     %3d%%    %s\n", hop, label, count, seen, 100*(count-seen)/count, avg)
		if reached {
			break
		}
	}
	r.Status = "done"
	r.Output = b.String()
	return r
}

func managedEcho(ctx context.Context, ip netip.Addr, hop int, limit time.Duration) (netip.Addr, bool, error) {
	var none netip.Addr
	family, proto, level, ttl, option := unix.AF_INET, unix.IPPROTO_ICMP, unix.IPPROTO_IP, unix.IP_TTL, unix.IP_RECVERR
	request, answer := byte(8), byte(0)
	var remote unix.Sockaddr
	if ip.Is6() {
		family, proto, level, ttl, option = unix.AF_INET6, unix.IPPROTO_ICMPV6, unix.IPPROTO_IPV6, unix.IPV6_UNICAST_HOPS, unix.IPV6_RECVERR
		request, answer = 128, 129
		remote = &unix.SockaddrInet6{Addr: ip.As16()}
	} else {
		remote = &unix.SockaddrInet4{Addr: ip.As4()}
	}
	fd, err := unix.Socket(family, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return none, false, err
	}
	defer unix.Close(fd)
	if err = unix.SetsockoptInt(fd, level, ttl, hop); err != nil {
		return none, false, err
	}
	if err = unix.SetsockoptInt(fd, level, option, 1); err != nil {
		return none, false, err
	}
	// Linux supplies the ICMP identifier and checksum for datagram sockets.
	var p [24]byte
	p[0] = request
	rand.Read(p[6:])
	if err = unix.Sendto(fd, p[:], 0, remote); err != nil {
		return none, false, err
	}
	var data [128]byte
	var oob [256]byte
	until := time.Now().Add(limit)
	for ctx.Err() == nil && time.Now().Before(until) {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN | unix.POLLERR}}
		if _, err = unix.Poll(fds, min(50, max(1, int(time.Until(until).Milliseconds())))); err == unix.EINTR {
			continue
		}
		if err != nil {
			return none, false, err
		}
		if fds[0].Revents&unix.POLLERR != 0 {
			n, m, _, _, e := unix.Recvmsg(fd, data[:], oob[:], unix.MSG_ERRQUEUE)
			if e != nil || n != len(p) || !bytes.Equal(p[6:], data[6:n]) {
				return none, false, nil
			}
			return expiredHop(oob[:m], ip.Is6()), false, nil
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			continue
		}
		n, from, e := unix.Recvfrom(fd, data[:], 0)
		if e != nil || n != len(p) || data[0] != answer || data[1] != 0 || !bytes.Equal(p[6:], data[6:n]) {
			continue
		}
		var got netip.Addr
		switch a := from.(type) {
		case *unix.SockaddrInet4:
			got = netip.AddrFrom4(a.Addr)
		case *unix.SockaddrInet6:
			got = netip.AddrFrom16(a.Addr)
		}
		if got == ip {
			return ip, true, nil
		}
	}
	return none, false, nil
}

// sock_extended_err is followed by the reporting router's sockaddr.
// Only TTL exceeded in transit can identify an intermediate hop.
func expiredHop(oob []byte, ipv6 bool) netip.Addr {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return netip.Addr{}
	}
	for _, msg := range msgs {
		d := msg.Data
		if len(d) < 24 || d[6] != 0 {
			continue
		}
		family := binary.NativeEndian.Uint16(d[16:18])
		if !ipv6 && msg.Header.Level == unix.IPPROTO_IP && msg.Header.Type == unix.IP_RECVERR && d[4] == 2 && d[5] == 11 && family == unix.AF_INET {
			return netip.AddrFrom4([4]byte(d[20:24]))
		}
		if ipv6 && msg.Header.Level == unix.IPPROTO_IPV6 && msg.Header.Type == unix.IPV6_RECVERR && d[4] == 3 && d[5] == 3 && family == unix.AF_INET6 && len(d) >= 40 {
			return netip.AddrFrom16([16]byte(d[24:40]))
		}
	}
	return netip.Addr{}
}

func pingAvailable(ip netip.Addr) bool {
	family, proto := unix.AF_INET, unix.IPPROTO_ICMP
	if ip.Is6() {
		family, proto = unix.AF_INET6, unix.IPPROTO_ICMPV6
	}
	fd, err := unix.Socket(family, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return false
	}
	unix.Close(fd)
	return true
}

func tcpHop(ctx context.Context, ip netip.Addr, port, hop int, limit time.Duration) (netip.Addr, bool, error) {
	var none netip.Addr
	if ctx.Err() != nil || hop < 1 || hop > 12 || port < 1 || port > 65535 || !ip.IsValid() {
		return none, false, unix.EINVAL
	}
	family, level, ttl, recverr := unix.AF_INET, unix.IPPROTO_IP, unix.IP_TTL, unix.IP_RECVERR
	var peer unix.Sockaddr
	if ip.Is6() {
		family, level, ttl, recverr = unix.AF_INET6, unix.IPPROTO_IPV6, unix.IPV6_UNICAST_HOPS, unix.IPV6_RECVERR
		peer = &unix.SockaddrInet6{Addr: ip.As16(), Port: port}
	} else {
		peer = &unix.SockaddrInet4{Addr: ip.As4(), Port: port}
	}
	fd, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return none, false, err
	}
	defer unix.Close(fd)
	if err = unix.SetsockoptInt(fd, level, ttl, hop); err != nil {
		return none, false, err
	}
	if err = unix.SetsockoptInt(fd, level, recverr, 1); err != nil {
		return none, false, err
	}
	if err = unix.Connect(fd, peer); err == nil {
		return ip, true, nil
	}
	if err != unix.EINPROGRESS {
		return none, false, err
	}
	end := time.Now().Add(limit)
	for ctx.Err() == nil && time.Now().Before(end) {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT | unix.POLLERR}}
		n, e := unix.Poll(fds, min(40, max(1, int(time.Until(end).Milliseconds()))))
		if e == unix.EINTR {
			continue
		}
		if e != nil {
			return none, false, e
		}
		if n == 0 {
			continue
		}
		if fds[0].Revents&unix.POLLERR != 0 {
			var data [96]byte
			var oob [256]byte
			_, m, _, _, e := unix.Recvmsg(fd, data[:], oob[:], unix.MSG_ERRQUEUE)
			if e == nil {
				if v := expiredHop(oob[:m], ip.Is6()); v.IsValid() {
					return v, false, nil
				}
			}
			return none, false, nil
		}
		if fds[0].Revents&unix.POLLOUT != 0 {
			if code, e := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR); e == nil && code == 0 {
				return ip, true, nil
			}
			return none, false, nil
		}
	}
	return none, false, ctx.Err()
}
