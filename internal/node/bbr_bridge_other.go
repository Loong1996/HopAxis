//go:build !linux

package node

import "net"

func bbrTrustedHost(*net.UnixConn) bool { return false }
