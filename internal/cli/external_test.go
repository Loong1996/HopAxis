package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/control"
)

func TestExternalControllerRecoveryGuard(t *testing.T) {
	for _, mode := range []string{"marker", "missing-file", "missing-driver"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			for _, key := range []string{"DB_DRIVER", "DB_DSN_FILE", "ADMIN_PASSWORD", "ADMIN_PASSWORD_FILE"} {
				t.Setenv("HOPAXIS_"+key, "")
			}
			switch mode {
			case "marker":
				if err := os.WriteFile(filepath.Join(dir, "controller.db.external"), []byte("mysql test"), 0600); err != nil {
					t.Fatal(err)
				}
			case "missing-file":
				t.Setenv("HOPAXIS_DB_DRIVER", "mysql")
			case "missing-driver":
				t.Setenv("HOPAXIS_DB_DSN_FILE", filepath.Join(dir, "missing"))
			}
			for _, cmd := range []string{"controller", "restore"} {
				e := Run(t.Context(), "dev", []string{cmd, "--data", dir})
				if e == nil || !strings.Contains(e.Error(), "外部主库") {
					t.Fatal(cmd, e)
				}
			}
			if e := control.ChangePassword(dir, "replacement-password"); e == nil || !strings.Contains(e.Error(), "外部主库") {
				t.Fatal(e)
			}
			for _, file := range []string{"admin-password", "controller.db"} {
				if _, e := os.Lstat(filepath.Join(dir, file)); !errors.Is(e, os.ErrNotExist) {
					t.Fatal(file, "created in native database directory")
				}
			}
		})
	}
}
