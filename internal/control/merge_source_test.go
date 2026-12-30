package control

import (
	"bytes"
	"database/sql"
	"errors"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolatedMergeSite(t *testing.T) *Server {
	t.Helper()
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasPrefix(name, "HOPAXIS_") {
			t.Setenv(name, "")
		}
	}
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	return s
}
func mergePlainInput(t *testing.T, s *Server) ([]byte, MergeRequest) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.db")
	_, e := s.db.Exec("VACUUM INTO ?", path)
	settlementCheck(t, e)
	raw, e := os.ReadFile(path)
	settlementCheck(t, e)
	return raw, MergeRequest{Format: "backup", Plain: true, Fingerprint: s.fingerprint, SHA256: identity.Hash(string(raw))}
}
func TestMergeSourceSafety(t *testing.T) {
	from := isolatedMergeSite(t)
	target := isolatedMergeSite(t)
	data, req := mergePlainInput(t, from)
	ctx := t.Context()
	bad := req
	bad.Plain = false
	if _, e := target.openMergeSource(ctx, bytes.NewReader(data), bad); e == nil {
		t.Fatal("plaintext accepted without opt-in")
	}
	bad = req
	bad.SHA256 = identity.Hash("invalid")
	if _, e := target.openMergeSource(ctx, bytes.NewReader(data), bad); e == nil {
		t.Fatal("invalid digest was accepted")
	}
	bad = req
	bad.Fingerprint = target.fingerprint
	if _, e := target.openMergeSource(ctx, bytes.NewReader(data), bad); e == nil {
		t.Fatal("wrong origin pin was accepted")
	}
	if _, e := from.openMergeSource(ctx, bytes.NewReader(data), req); e == nil {
		t.Fatal("same controller root accepted")
	}
	source, e := target.openMergeSource(ctx, bytes.NewReader(data), req)
	settlementCheck(t, e)
	defer source.close()
	if source.snap.Revision != 1 || source.origin.Fingerprint != from.fingerprint {
		t.Fatal("invalid source revision")
	}
	if _, e = source.db.Exec("DELETE FROM kv"); e == nil {
		t.Fatal("source was writable")
	}
	var info MergeBackup
	abort := errors.New("deliberate failure after target write")
	e = target.withMergeBackup(ctx, func(tx *sql.Tx, v MergeBackup) error {
		info = v
		if err := persist.Save(tx, "synthetic-merge-marker", true); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(e, abort) {
		t.Fatal("unexpected failure", e)
	}
	var stored bool
	if e = persist.Load(target.db, "synthetic-merge-marker", &stored); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("rollback failed")
	}
	path := filepath.Join(target.options.DataDir, "merge-backups", info.Name)
	encrypted, e := os.ReadFile(path)
	settlementCheck(t, e)
	if identity.Hash(string(encrypted)) != info.SHA256 || bytes.Contains(encrypted, []byte(target.auth.Root.Key)) {
		t.Fatal("unsafe target backup")
	}
	secret, e := updateBackupKey(target.options.DataDir)
	settlementCheck(t, e)
	sealed := MergeRequest{Format: "backup", Passphrase: secret, Fingerprint: target.fingerprint}
	protected, e := from.openMergeSource(ctx, bytes.NewReader(encrypted), sealed)
	settlementCheck(t, e)
	defer protected.close()
	if !protected.origin.Encrypted || protected.snap.Revision != info.Revision {
		t.Fatal("backup could not be verified")
	}
	dir := t.TempDir()
	settlementCheck(t, RestoreProtected(path, dir, secret))
	b, e := mergeSQLite(filepath.Join(dir, "controller.db"), true)
	settlementCheck(t, e)
	defer b.Close()
	saved, e := current(b)
	settlementCheck(t, e)
	if saved.Revision != info.Revision {
		t.Fatal("restored backup revision")
	}
}
