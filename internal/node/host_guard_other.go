//go:build !unix

package node

import "os"

func guardOwner(os.FileInfo) bool { return false }
