package driver

import (
	"net"

	"golang.org/x/sys/unix"
)

// Give short bursts a little headroom without lowering larger configured
// buffers. Linux doubles SO_RCVBUF for bookkeeping and caps the request at
// rmem_max. The queue consumes memory only while packets are outstanding.
func tuneUDPReceive(c *net.UDPConn) {
	const request = 208 << 10
	raw, err := c.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(fd uintptr) {
		current, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF)
		if err == nil && current < 2*request {
			_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF, request)
		}
	})
}

// Only a connected kernel UDP socket can be written without involving
// name resolution, a transport codec or the poller's wait-for-write path.
// The caller serializes attempts. Never retain the listener's read buffer.
func newUDPAttempt(remote net.Conn, expiry *udpExpiry) func([]byte) bool {
	c, ok := remote.(*net.UDPConn)
	if !ok {
		return nil
	}
	tuneUDPReceive(c)
	raw, err := c.SyscallConn()
	if err != nil {
		return nil
	}
	var packet []byte
	var sent bool
	attempt := func(fd uintptr) bool {
		n, err := unix.SendmsgN(int(fd), packet, nil, nil, unix.MSG_DONTWAIT)
		sent = err == nil && n == len(packet)
		return true // even on EAGAIN: the session queue handles backpressure
	}
	return func(b []byte) bool {
		expiry.update(c.SetDeadline)
		packet, sent = b, false
		_ = raw.Write(attempt)
		packet = nil
		return sent
	}
}
