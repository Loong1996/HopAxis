//go:build !linux

package nodetools

import "os"

func trusted(os.FileInfo) bool { return false }
