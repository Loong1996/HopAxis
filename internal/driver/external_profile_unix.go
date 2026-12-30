//go:build unix

package driver

import (
	"os"
	"syscall"
)

func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func openExternalFile(path string) (*os.File, error) {
	// Check the opened descriptor, not a path which might be replaced.
	// Non-blocking mode also prevents a FIFO from hanging a Node reload.
	f, err := openNoFollow(path)
	if err != nil {
		return nil, errExternalFile
	}
	info, err := f.Stat()
	if err == nil && (info.Mode() == 0400 || info.Mode() == 0600) && info.Size() <= maxExternalBytes {
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && (stat.Uid == 0 || int(stat.Uid) == os.Geteuid()) {
			return f, nil
		}
	}
	f.Close()
	return nil, errExternalFile
}
