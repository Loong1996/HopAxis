package nodetools

import (
	"os"
	"syscall"
)

func trusted(f os.FileInfo) bool {
	st, ok := f.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0 && f.Mode().Perm()&0022 == 0
}
