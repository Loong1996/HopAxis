package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestHAObserver(t *testing.T) {
	dir := t.TempDir()
	o := control.Options{DataDir: dir, Advertise: "https://127.0.0.1", HAPin: strings.Repeat("a", 64), HAID: "member-1"}
	h, e := newObserver(o)
	if e != nil {
		t.Fatal(e)
	}
	if other, err := newObserver(o); err == nil {
		other.close()
		t.Fatal("duplicate status writer")
	}
	check := func(want string) {
		filename := filepath.Join(dir, "controller-ha.json")
		fi, e := os.Stat(filename)
		if e != nil || fi.Mode().Perm()&0077 != 0 {
			t.Fatal("permissions", e)
		}
		b, e := os.ReadFile(filename)
		var item haRecord
		if e != nil || json.Unmarshal(b, &item) != nil || item.Role != want || item.ID != o.HAID || strings.Contains(string(b), o.HAPin) {
			t.Fatal("wrong diagnostics")
		}
	}
	check("checking")
	h.record("standby")
	check("standby")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if h.retry(ctx, persist.ErrWriterBusy) || h.retry(t.Context(), errors.New("not retryable")) {
		t.Fatal("busy loop")
	}
	h.close()
	check("stopped")
}
func TestHARejectIncompleteStartup(t *testing.T) {
	t.Setenv("HOPAXIS_HA_ID", "alpha")
	t.Setenv("HOPAXIS_HA_PIN", "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dir := t.TempDir()
	if e := Run(ctx, "dev", []string{"controller", "--data", dir}); e == nil {
		t.Fatal("partial config")
	}
	items, _ := os.ReadDir(dir)
	if len(items) != 0 {
		t.Fatal("unexpected state created")
	}
}
