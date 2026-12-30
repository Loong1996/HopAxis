//go:build !linux

package driver

import "net"

func tuneUDPReceive(*net.UDPConn) {}

func newUDPAttempt(net.Conn, *udpExpiry) func([]byte) bool { return nil }
