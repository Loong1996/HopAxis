//go:build database_integration

package backends

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/control"
)

func writeSecret(t *testing.T, value string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret")
	must(t, os.WriteFile(path, []byte(value+"\n"), 0600))
	return path
}

// Only run against the disposable databases created by scripts/test_database.sh.
func TestDatabaseRoundTrip(t *testing.T) {
	pwd := os.Getenv("HOPAXIS_TEST_DB_PASSWORD")
	if pwd == "" {
		t.Skip("run scripts/test_database.sh for MySQL and PostgreSQL")
	}
	ctx := t.Context()
	dsns := map[string]string{
		"mysql":    writeSecret(t, "archive:"+pwd+"@tcp(127.0.0.1:3306)/hopaxis_test"),
		"postgres": writeSecret(t, "postgres://archive:"+pwd+"@127.0.0.1:5432/hopaxis_test?sslmode=disable"),
	}
	dir := t.TempDir()
	server, err := control.Open(control.Options{DataDir: dir, Password: "controller test password"})
	must(t, err)
	defer server.Close()
	db, err := sql.Open("sqlite", fileURI(filepath.Join(dir, "controller.db")))
	must(t, err)
	defer db.Close()
	_, err = db.Exec("CREATE TABLE test_extra(body BLOB); INSERT INTO test_extra(rowid,body) VALUES(33,randomblob(1048576))")
	must(t, err)
	var original []byte
	must(t, db.QueryRow("SELECT body FROM test_extra").Scan(&original))
	key := writeSecret(t, "independent backup password")
	run := func(engine, action string, args ...string) ([]byte, error) {
		var buf bytes.Buffer
		cmd := []string{action, "--backend", engine, "--dsn-file", dsns[engine]}
		err := Run(ctx, append(cmd, args...), &buf, io.Discard, control.RestoreProtected)
		return buf.Bytes(), err
	}
	raw, err := run("mysql", "backup", "--data", dir, "--passphrase-file", key)
	must(t, err)
	var s snapshot
	must(t, json.Unmarshal(raw, &s))
	if !validID.MatchString(s.ID) || s.Bytes <= 4*blockSize {
		t.Fatalf("bad snapshot metadata: %+v", s)
	}
	copyArgs := []string{"--id", s.ID, "--target-backend", "postgres", "--target-dsn-file", dsns["postgres"]}
	copied, err := run("mysql", "copy", copyArgs...)
	must(t, err)
	if !bytes.Equal(raw, copied) {
		t.Fatal("copy changed metadata")
	}
	if _, err = run("mysql", "copy", copyArgs...); err == nil {
		t.Fatal("overwrote an existing snapshot")
	}
	for _, engine := range []string{"mysql", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			verified, err := run(engine, "verify", "--id", s.ID)
			must(t, err)
			if !bytes.Equal(raw, verified) {
				t.Fatal("verified different snapshot")
			}
			if _, err = run(engine, "restore", "--id", s.ID, "--data", dir, "--passphrase-file", key); err == nil {
				t.Fatal("restored into live directory")
			}
			dest := t.TempDir()
			if _, err = run(engine, "restore", "--id", s.ID, "--data", dest, "--passphrase-file", writeSecret(t, "invalid passphrase")); err == nil {
				t.Fatal("accepted wrong passphrase")
			}
			_, err = run(engine, "restore", "--id", s.ID, "--data", dest, "--passphrase-file", key)
			must(t, err)
			restored, err := control.Open(control.Options{DataDir: dest})
			must(t, err)
			defer restored.Close()
			if restored.Fingerprint() != server.Fingerprint() {
				t.Fatal("controller identity changed")
			}
			check, err := sql.Open("sqlite", fileURI(filepath.Join(dest, "controller.db"))+"?mode=ro")
			must(t, err)
			defer check.Close()
			var body []byte
			must(t, check.QueryRow("SELECT body FROM test_extra WHERE rowid=33").Scan(&body))
			if !bytes.Equal(body, original) {
				t.Fatal("restored data changed")
			}

			a, err := openArchive(ctx, engine, dsns[engine])
			must(t, err)
			defer a.Close()
			bad := s
			bad.ID = strings.Repeat("0", 64)
			if err = a.put(ctx, bad, bytes.NewReader(original[:blockSize])); !errors.Is(err, io.EOF) {
				t.Fatalf("interrupted upload: %v", err)
			}
			bad.Bytes = int64(len(original))
			if err = a.put(ctx, bad, bytes.NewReader(original)); err == nil || !strings.Contains(err.Error(), "SHA-256") {
				t.Fatalf("bad checksum before commit: %v", err)
			}
			var count int
			must(t, a.QueryRow("SELECT count(*) FROM hopaxis_blocks_v1 WHERE snapshot_id="+a.id, bad.ID).Scan(&count))
			if count != 0 {
				t.Fatal("partial blocks persisted")
			}
			rawList, err := run(engine, "list")
			must(t, err)
			var items []snapshot
			must(t, json.Unmarshal(rawList, &items))
			if len(items) != 1 || items[0] != s {
				t.Fatalf("unexpected manifests: %+v", items)
			}
			// Preserve block lengths and positions. The digest must still fail.
			mutate := "UPDATE hopaxis_blocks_v1 SET payload=? WHERE snapshot_id=? AND block_no=1"
			if engine == "postgres" {
				mutate = "UPDATE hopaxis_blocks_v1 SET payload=$1 WHERE snapshot_id=$2 AND block_no=1"
			}
			_, err = a.Exec(mutate, original[:blockSize], s.ID)
			must(t, err)
			if _, err = run(engine, "verify", "--id", s.ID); err == nil || !strings.Contains(err.Error(), "SHA-256") {
				t.Fatalf("undetected data change: %v", err)
			}
			_, err = a.Exec("DELETE FROM hopaxis_blocks_v1 WHERE block_no=1 AND snapshot_id="+a.id, s.ID)
			must(t, err)
			if _, err = run(engine, "verify", "--id", s.ID); err == nil || !strings.Contains(err.Error(), "分块") {
				t.Fatalf("missing block: %v", err)
			}
		})
	}
	// A new snapshot must still work when earlier snapshots are damaged.
	// Exercise the reverse migration with a direct PostgreSQL backup.
	pgRaw, err := run("postgres", "backup", "--data", dir, "--passphrase-file", key)
	must(t, err)
	var pg snapshot
	must(t, json.Unmarshal(pgRaw, &pg))
	if pg.ID == s.ID {
		t.Fatal("independent backup reused ciphertext")
	}
	_, err = run("postgres", "copy", "--id", pg.ID, "--target-backend", "mysql", "--target-dsn-file", dsns["mysql"])
	must(t, err)
	mysqlRaw, err := run("mysql", "verify", "--id", pg.ID)
	must(t, err)
	if !bytes.Equal(mysqlRaw, pgRaw) {
		t.Fatal("reverse migration changed metadata")
	}
}
