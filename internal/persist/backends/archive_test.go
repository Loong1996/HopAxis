package backends

import (
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestOnlineBackupReadsCommittedWAL(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "目录?#")
	store, err := persist.Open(dir, "controller", `
		CREATE TABLE versions(revision INTEGER PRIMARY KEY);
		INSERT INTO versions VALUES(7);
		INSERT INTO kv(rowid,k,v) VALUES(17,'auth',randomblob(1500000));`)
	must(t, err)
	defer store.Close()
	tx, err := store.Begin()
	must(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("INSERT INTO versions VALUES(8); DELETE FROM kv")
	must(t, err)
	path := filepath.Join(t.TempDir(), "快照#?.db")
	must(t, onlineBackup(t.Context(), filepath.Join(dir, "controller.db"), path))
	must(t, tx.Commit())
	rev, err := checkSnapshot(t.Context(), path)
	must(t, err)
	if rev != 7 {
		t.Fatalf("snapshot revision %d, want committed 7", rev)
	}
	db, err := sql.Open("sqlite", fileURI(path)+"?immutable=1")
	must(t, err)
	defer db.Close()
	var id, size int
	must(t, db.QueryRow("SELECT rowid,length(v) FROM kv WHERE k='auth'").Scan(&id, &size))
	if id != 17 || size != 1500000 {
		t.Fatalf("rowid or data changed: %d, %d", id, size)
	}
}

func TestRejectUnsafeInput(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "controller.db")
	if onlineBackup(t.Context(), missing, filepath.Join(t.TempDir(), "archive")) == nil {
		t.Fatal("missing source accepted")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup created a source database: %v", err)
	}
	for _, args := range [][]string{
		{"restore", "--id", "latest"}, {"list", "--limit", "0"}, {"verify", "--id", "' OR 1=1"},
		{"backup", "--data", t.TempDir()}, {"backup", "--passphrase-file", "missing"},
	} {
		if Run(t.Context(), args, io.Discard, io.Discard, nil) == nil {
			t.Errorf("accepted %q", args)
		}
	}
	for _, engine := range []string{"mysql", "postgres"} {
		const invalid = "user:secret_DO_NOT_PRINT@invalid%zz"
		if _, err := connect(t.Context(), engine, invalid); err == nil || strings.Contains(err.Error(), "secret_DO_NOT_PRINT") {
			t.Errorf("bad DSN handling for %s", engine)
		}
	}
}
