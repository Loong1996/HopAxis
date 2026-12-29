package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestHandoffDriverAndUpdateGuard(t *testing.T) {
	s, _ := fixture(t)
	web := testConsole(t, s)
	web.call(t, "GET /handoff", "", 401)
	admin := web.login(t)
	data, _ := admin.call(t, "GET /handoff", "", 200)
	var info HandoffInfo
	if json.Unmarshal(data, &info) != nil || info.Driver != "sqlite" || info.Revision != 1 || info.Fingerprint != s.Fingerprint() {
		t.Fatal(string(data))
	}
	req := HandoffRequest{Retire: true, Fingerprint: s.Fingerprint(), Revision: &info.Revision, Passphrase: "test-only-secret-98765", Driver: "mysql", Schema: persist.ExternalArchiveSchema()}
	body, _ := json.Marshal(req)
	admin.call(t, "POST /handoff", string(body), 409)
	req.Driver, req.Schema = "", ""
	body, _ = json.Marshal(req)
	s.handoff.gate.Lock()
	s.updates.draining = true
	s.handoff.gate.Unlock()
	admin.call(t, "GET /handoff", "", 503)
	admin.call(t, "POST /handoff", string(body), 409)
	if err := checkHandoff(s.options.DataDir); err != nil {
		t.Fatal(err)
	}
}

func TestExternalBackupKeyPermissions(t *testing.T) {
	dir := t.TempDir()
	key, err := updateBackupKey(dir)
	if err != nil || len(key) < 32 {
		t.Fatal(err)
	}
	if again, err := updateBackupKey(dir); err != nil || again != key {
		t.Fatal("backup key changed")
	}
	path := filepath.Join(dir, "update-backup.key")
	if err = os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = updateBackupKey(dir); err == nil {
		t.Fatal("read non-private key")
	}
	other := t.TempDir()
	if err = os.Symlink(path, filepath.Join(other, "update-backup.key")); err != nil {
		t.Fatal(err)
	}
	if _, err = updateBackupKey(other); err == nil {
		t.Fatal("followed key symlink")
	}
}

// Requires three disposable, empty databases in an isolated test network.
// Never open a primary inherited by a routine go test invocation.
func TestHandoffExternalPrimary(t *testing.T) {
	if os.Getenv("HOPAXIS_RUNTIME_TEST") != "HandoffExternalPrimary" {
		t.Skip("requires disposable external primaries")
	}
	source, driver := os.Getenv("HOPAXIS_DB_DSN_FILE"), os.Getenv("HOPAXIS_DB_DRIVER")
	dest, recoverDB := os.Getenv("TEST_HANDOFF_DSN_FILE"), os.Getenv("TEST_RECOVERY_DSN_FILE")
	if driver == "" || source == "" || dest == "" || recoverDB == "" {
		t.Fatal("missing disposable primaries")
	}
	ctx := t.Context()
	s, cat := fixture(t)
	join(t, s, "a")
	secret := "独立随机交接口令-2026"
	dir := s.options.DataDir
	if _, err := PrepareExternalTarget(ctx); err == nil {
		t.Fatal("source lock not enforced")
	}
	for _, row := range [][]any{{"z", "z@host", []byte{0, 255}, "z-ref", nil, int64(1)}, {"a", "a@host", []byte{}, "a-ref", "z", int64(9007199254740993)}} {
		if _, err := s.db.Exec("INSERT INTO commerce_accounts(id,email,password,enabled,invite,sponsor,created) VALUES(?,?,?,1,?,?,?)", row...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec("INSERT INTO maintenance(id,node,action,version,created,expires,status,request) VALUES(?,?,?,?,?,?,'pending',?)", "m", "a", "upgrade", "v2.0.0", 1, 2, []byte{0, 128}); err != nil {
		t.Fatal(err)
	}
	if err := persist.Save(s.db, "handoff-test", secret); err != nil {
		t.Fatal(err)
	}
	if err := persist.Save(s.db, "handoff-chunks", bytes.Repeat([]byte{0x00, 0xfe, 0x01}, 65536)); err != nil {
		t.Fatal(err)
	}
	admin := testConsole(t, s).login(t)
	infoBody, _ := admin.call(t, "GET /handoff", "", 200)
	var info HandoffInfo
	if json.Unmarshal(infoBody, &info) != nil || info.Driver != driver || info.Schema != persist.ExternalArchiveSchema() || info.Revision != 1 || bytes.Contains(infoBody, []byte(source)) {
		t.Fatal("unexpected primary preflight")
	}
	req := HandoffRequest{Retire: true, Fingerprint: s.Fingerprint(), Revision: &info.Revision, Passphrase: secret, Driver: driver, Schema: "mismatch"}
	data, _ := json.Marshal(req)
	admin.call(t, "POST /handoff", string(data), 409)
	req.Schema = info.Schema
	data, _ = json.Marshal(req)
	s.handoff.gate.Lock()
	s.updates.draining = true
	s.handoff.gate.Unlock()
	admin.call(t, "POST /handoff", string(data), 409)
	s.stop()
	s.workers.Wait()
	if externalSnapshot == nil {
		t.Fatal("update hook missing")
	}
	if _, err := externalSnapshot(s, ctx, "../../../not-allowed"); err == nil {
		t.Fatal("accepted unsafe ticket")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := externalSnapshot(s, cancelled, "safeUpdateID"); err == nil {
		t.Fatal("ignored cancellation")
	}
	name, err := externalSnapshot(s, ctx, "safeUpdateID")
	if err != nil || name != "controller-safeUpdateID.age" {
		t.Fatal(name, err)
	}
	backupPath := filepath.Join(dir, "update-backups", name)
	st, err := os.Lstat(backupPath)
	if err != nil || st.Mode().Perm() != 0600 || !st.Mode().IsRegular() {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(backupPath)
	if err != nil || !bytes.HasPrefix(backup, []byte("age-encryption.org/v1")) || bytes.Contains(backup, []byte(secret)) {
		t.Fatal("unprotected backup")
	}
	if _, err := externalSnapshot(s, ctx, "safeUpdateID"); err == nil {
		t.Fatal("duplicate update overwrote backup")
	}
	key, err := os.ReadFile(filepath.Join(dir, "update-backup.key"))
	if err != nil {
		t.Fatal(err)
	}
	s.handoff.gate.Lock()
	s.updates.draining = false
	s.handoff.gate.Unlock()
	t.Setenv("HOPAXIS_DB_DSN_FILE", dest)
	target, err := PrepareExternalTarget(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err = PrepareExternalTarget(ctx); err == nil {
		t.Fatal("target lock not enforced")
	}
	snapshot, resp := admin.call(t, "POST /handoff", string(data), 200)
	rec, err := RetiredSource(dir)
	if err != nil || rec.Driver != driver || resp.Header.Get("X-HopAxis-Driver") != driver || fmt.Sprintf("%x", sha256.Sum256(snapshot)) != rec.Digest {
		t.Fatal("bad receipt", err)
	}
	admin.call(t, "GET /state", "", 503)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_DB_DSN_FILE", source)
	if old, err := Open(Options{DataDir: t.TempDir()}); err == nil {
		old.Close()
		t.Fatal("retired database reopened")
	}
	if err := checkHandoff(dir); err == nil {
		t.Fatal("retired directory reopened")
	}
	restore := func(target *persist.ExternalTarget, file, dsn, pass string) {
		t.Helper()
		t.Setenv("HOPAXIS_DB_DSN_FILE", dsn)
		dir := t.TempDir()
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err = RestoreExternalBackup(ctx, target, f, pass, dir, s.Fingerprint(), "", "", 1); err != nil {
			t.Fatal(err)
		}
		if err = target.Close(); err != nil {
			t.Fatal(err)
		}
		if other, err := PrepareExternalTarget(ctx); err == nil {
			other.Close()
			t.Fatal("non-empty target accepted")
		}
		next, err := Open(Options{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		if next.Fingerprint() != s.Fingerprint() {
			t.Fatal("lost identity")
		}
		var got string
		if err = persist.Load(next.db, "handoff-test", &got); err != nil || got != secret {
			t.Fatal("lost opaque data")
		}
		state, err := next.state("", true)
		if err != nil || state.Revision != 1 || len(state.Nodes) != 2 || !state.Nodes[0].Enrolled {
			t.Fatal("lost controller state", err)
		}
		cat.Nodes[0].Name = "updated"
		if j := submit(t, next, cat, 1); j.Revision != 2 {
			t.Fatal("lost sequence", j.Revision)
		}
	}
	restore(target, filepath.Join(dir, retiredDir, "controller.db.age"), dest, secret)
	t.Setenv("HOPAXIS_DB_DSN_FILE", recoverDB)
	recovery, err := PrepareExternalTarget(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer recovery.Close()
	bad := filepath.Join(t.TempDir(), "damaged.age")
	backup[len(backup)-1] ^= 1
	if err = os.WriteFile(bad, backup, 0600); err != nil {
		t.Fatal(err)
	}
	broken, err := os.Open(bad)
	if err != nil {
		t.Fatal(err)
	}
	defer broken.Close()
	missing := t.TempDir()
	if _, err = RestoreExternalBackup(ctx, recovery, broken, strings.TrimSpace(string(key)), missing, s.Fingerprint(), "", "", 1); err == nil {
		t.Fatal("damaged last age chunk accepted")
	}
	if _, err = os.Lstat(filepath.Join(missing, "controller.db.external")); !os.IsNotExist(err) {
		t.Fatal("damaged restore published")
	}
	// A complete import after a damaged final chunk also proves rollback.
	restore(recovery, backupPath, recoverDB, strings.TrimSpace(string(key)))
}
