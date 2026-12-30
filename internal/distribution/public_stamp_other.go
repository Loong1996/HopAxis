//go:build !linux && !darwin

package distribution

import "os"

// Without a reliable change timestamp a previous hash is never reused.
func descriptorStamp(*os.File) (fileStamp, bool) { return fileStamp{}, false }
