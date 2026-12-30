//go:build linux || darwin

package distribution

import (
	"os"

	"golang.org/x/sys/unix"
)

// ctime detects in-place rewrites even when a deployment tool restores the
// original modification time and file size. Coarse filesystems fall back to
// hashing on every access.
func descriptorStamp(f *os.File) (fileStamp, bool) {
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Ctim.Nsec == 0 || st.Nlink != 1 {
		return fileStamp{}, false
	}
	return fileStamp{
		device: uint64(st.Dev), inode: uint64(st.Ino), size: st.Size,
		modified: int64(st.Mtim.Sec), modifiedNS: int64(st.Mtim.Nsec),
		changed: int64(st.Ctim.Sec), changedNS: int64(st.Ctim.Nsec),
	}, true
}
