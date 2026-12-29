package cli

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/control"
)

func TestHandoffRestoreRequiresIsolationAndDigest(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	pass := filepath.Join(dir, "key")
	file := filepath.Join(dir, "archive")
	for _, f := range []string{pass, file} {
		if err := os.WriteFile(f, []byte("temporary-test-key-123456"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"handoff", "restore", "--data", filepath.Join(dir, "new"), "--passphrase-file", pass, "--from", file, "--sha256", strings.Repeat("0", 64)}
	if err := Run(ctx, "dev", args); err == nil || !strings.Contains(err.Error(), "source-isolated") {
		t.Fatal(err)
	}
	if err := Run(ctx, "dev", append(args, "--source-isolated")); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new")); !os.IsNotExist(err) {
		t.Fatal("destination touched before verification")
	}
}

// The integration script supplies private, disposable DSNs for each engine.
func TestHandoffExternalPrimary(t *testing.T) {
	if os.Getenv("HOPAXIS_RUNTIME_TEST") != "HandoffExternalPrimary" {
		t.Skip("requires disposable external primaries")
	}
	driver, source := os.Getenv("HOPAXIS_DB_DRIVER"), os.Getenv("HOPAXIS_DB_DSN_FILE")
	dest, recovery := os.Getenv("TEST_HANDOFF_DSN_FILE"), os.Getenv("TEST_RECOVERY_DSN_FILE")
	if driver == "" || source == "" || dest == "" || recovery == "" {
		t.Fatal("missing disposable primaries")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	work := t.TempDir()
	password := "local-handoff-admin-123"
	oldDir := filepath.Join(work, "old")
	old, err := control.Open(control.Options{DataDir: oldDir, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	web := httptest.NewUnstartedServer(old.Handler())
	web.TLS = old.TLSConfig()
	// Prevent httptest from injecting its own certificate for IP clients.
	leaf, err := web.TLS.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	web.TLS.Certificates = []tls.Certificate{*leaf}
	web.StartTLS()
	defer web.Close()
	pin := old.Fingerprint()
	pwd, key := filepath.Join(work, "pwd"), filepath.Join(work, "key")
	if err = os.WriteFile(pwd, []byte(password), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(key, []byte("local-receive-passphrase-87654"), 0600); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(work, "new")
	args := []string{"handoff", "receive", "--controller", web.URL, "--fingerprint", pin, "--password-file", pwd, "--passphrase-file", key, "--data", newDir, "--revision", "0", "--retire-source"}
	// Pointing the target back at the source must fail before retirement.
	if err = Run(ctx, "dev", args); err == nil || !strings.Contains(err.Error(), "写锁") {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_DB_DSN_FILE", dest)
	t.Setenv("HOPAXIS_DB_DRIVER", map[string]string{"mysql": "postgres", "postgres": "mysql"}[driver])
	if err = Run(ctx, "dev", args); err == nil || !strings.Contains(err.Error(), "引擎") {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_DB_DRIVER", driver)
	if err = Run(ctx, "dev", append(args, "--revision", "1")); err == nil {
		t.Fatal("stale revision accepted")
	}
	if _, err = control.RetiredSource(oldDir); err == nil {
		t.Fatal("source retired by failed preflight")
	}
	if err = Run(ctx, "dev", args); err != nil {
		t.Fatal(err)
	}
	rec, err := control.RetiredSource(oldDir)
	if err != nil || rec.Fingerprint != pin || rec.Driver != driver {
		t.Fatal("bad receipt", err)
	}
	web.Close()
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	check := func(dir string) {
		t.Helper()
		next, err := control.Open(control.Options{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		if next.Fingerprint() != pin {
			t.Fatal("lost identity")
		}
		if writer, err := control.Open(control.Options{DataDir: t.TempDir()}); err == nil {
			writer.Close()
			t.Fatal("concurrent writer")
		}
	}
	check(newDir)
	t.Setenv("HOPAXIS_DB_DSN_FILE", recovery)
	ageFile := filepath.Join(oldDir, "handed-off", "controller.db.age")
	b, err := os.ReadFile(ageFile)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != rec.Digest {
		t.Fatal("bad source backup")
	}
	fresh := filepath.Join(work, "fresh")
	if err = Run(ctx, "dev", []string{"handoff", "restore", "--from", ageFile, "--sha256", rec.Digest, "--data", fresh, "--passphrase-file", key, "--source-isolated"}); err != nil {
		t.Fatal(err)
	}
	check(fresh)
}
