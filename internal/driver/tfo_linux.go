//go:build linux

package driver

import (
	"context"
	"golang.org/x/sys/unix"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func hasTFO() bool {
	raw, err := os.ReadFile("/proc/sys/net/ipv4/tcp_fastopen")
	if err != nil {
		return false
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 0, 32)
	return err == nil && v&2 != 0
}
func fastListen(ctx context.Context, network, address string) (*net.TCPListener, error) {
	lc := net.ListenConfig{Control: func(_, _ string, sc syscall.RawConn) error {
		var e error
		if err := sc.Control(func(fd uintptr) { e = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_FASTOPEN, 128) }); err != nil {
			return err
		}
		return e
	}}
	l, err := lc.Listen(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return l.(*net.TCPListener), nil
}
