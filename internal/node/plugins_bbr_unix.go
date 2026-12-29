//go:build unix

package node

import (
	"os"
	"syscall"
)

// Privileged nodes must not publish a *.conf in a directory owned by a
// different local user. Non-blocking reads also guard against a file being
// swapped for a FIFO between the initial stat and the descriptor check.
func trustedBBRPath(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && (stat.Uid == 0 || int(stat.Uid) == os.Geteuid()) && info.Mode().Perm()&0022 == 0
}

const bbrReadFlags = os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
