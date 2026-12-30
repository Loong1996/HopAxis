//go:build !unix

package driver

import "os"

func openExternalFile(string) (*os.File, error) {
	// Do not presume POSIX file permissions on platforms with other ACLs.
	return nil, errExternalFile
}

func openNoFollow(string) (*os.File, error) { return nil, os.ErrPermission }
