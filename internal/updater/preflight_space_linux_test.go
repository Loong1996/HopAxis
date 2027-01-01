package updater

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

// Reproduce a volume with room for preparation, final staging and the
// rollback reserve, but not a fourth copy. Never fill a developer's disk.
func TestPreparedLowSpaceSkipsOptionalCache(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_RECOVERY_TMPFS") != "1" {
		t.Skip("requires a dedicated small Linux tmpfs")
	}
	dir := fixture(t)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	stat, e := os.Stat(exe)
	if e != nil {
		t.Fatal(e)
	}
	size := stat.Size()
	free := func() int64 {
		var f unix.Statfs_t
		if e := unix.Statfs(dir, &f); e != nil || f.Type != unix.TMPFS_MAGIC || uint64(f.Blocks)*uint64(f.Bsize) > 128<<20 {
			t.Fatal("require isolated 112 MiB tmpfs", e)
		}
		return int64(f.Bavail) * int64(f.Bsize)
	}
	start := free()
	if start < 4*size+(9<<20) {
		t.Fatalf("test volume too small %d, binary %d", start, size)
	}
	if e := os.WriteFile(filepath.Join(dir, "reserve.bin"), make([]byte, start-3*size-(9<<20)), 0600); e != nil {
		t.Fatal(e)
	}
	const target = "v2.11.0"
	prog := "#!/bin/sh\necho " + target + "\nexit 0\n#"
	prog += strings.Repeat(" ", int(size)-len(prog))
	name := "hopaxis-linux-" + nativeArch()
	manifest := digest(prog) + "  " + name + "\n"
	t.Setenv("HOPAXIS_SUMS_SHA256", digest(manifest))
	d := Delivery{ID: "test", Panel: func(_ context.Context, n string) (PanelFile, error) {
		b := prog
		if n == sumsName {
			b = manifest
		} else if n != name {
			return PanelFile{}, os.ErrNotExist
		}
		return PanelFile{ReadCloser: io.NopCloser(strings.NewReader(b)), Size: int64(len(b))}, nil
	}}
	task := spec.Maintenance{ID: d.ID, Action: "upgrade", Version: target}
	if state, err := Preflight(dir); err != nil || state != "ok" {
		t.Fatal(state, err)
	}
	t.Log("remaining before download", free(), "running size", size)
	p, err := Prepare(t.Context(), dir, "", task, "direct", d)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err = os.Stat(filepath.Join(dir, "update-cache", target, name)); !os.IsNotExist(err) {
		t.Fatal("cache would consume switch reserve", err)
	}
	if err = Stage(p.Context(t.Context()), dir, "", "v2.10.0", task, "direct"); err != nil {
		t.Fatal(err)
	}
	if free() < size+(8<<20) {
		t.Fatal("lost rollback space")
	}
	t.Log("remaining after stage", free())
}
