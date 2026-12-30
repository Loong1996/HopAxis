package node

import (
	"net"

	"golang.org/x/sys/unix"
)

// Verify the server before sending any signed command. Do not trust
// a listener started by an unprivileged local account.
func bbrTrustedHost(sock *net.UnixConn) bool {
	raw, err := sock.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	err = raw.Control(func(fd uintptr) {
		cred, e := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		ok = e == nil && cred.Uid == 0
	})
	return err == nil && ok
}
