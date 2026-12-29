//go:build !unix

package node

import "os"

func trustedBBRPath(os.FileInfo) bool { return false }

const bbrReadFlags = os.O_RDONLY
