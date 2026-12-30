package persist

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
)

func TestPrimaryProfileIsolation(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "database-targets")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	dsn := "test:secret@tcp(db.example.invalid:3306)/test?tls=true"
	path := filepath.Join(base, "test.mysql.dsn")
	if err := os.WriteFile(path, []byte(dsn), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(base, "bad.mysql.dsn")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "public.mysql.dsn"), []byte(dsn), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(base, "public.mysql.dsn"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bad.mysql.dsn", "public.mysql.dsn", "../test.mysql.dsn", "bad.dsn", "test.mysql.dsn/", "/etc/passwd", dsn} {
		if _, _, err := readProfile(dir, name); err == nil {
			t.Fatal("accepted unrestricted profile", name)
		}
	}
	p, secret, err := readProfile(dir, "test.mysql.dsn")
	if err != nil || p.Driver != "mysql" || dsn != secret {
		t.Fatal("valid TLS profile", err)
	}
	if _, err = OpenPrimaryTarget(t.Context(), dir, dir, p.Name, "stale-proof", ""); !errors.Is(err, errProfile) {
		t.Fatal(err)
	}
	if err = os.Chmod(base, 0755); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readProfile(dir, p.Name); err == nil {
		t.Fatal("nonprivate directory")
	}
}

func TestPrimaryDSNPolicy(t *testing.T) {
	for _, tc := range []struct {
		driver, dsn string
		ok          bool
	}{
		{"mysql", "u:p@tcp(db.invalid:3306)/app?tls=true", true},
		{"mysql", "u:p@tcp(db.invalid:3306)/app?tls=skip-verify", false},
		{"mysql", "u:p@tcp(db.invalid:3306)/app?tls=preferred", false},
		{"mysql", "u:p@tcp(127.0.0.1:3306)/app?multiStatements=true", false},
		{"mysql", "u:p@tcp(127.0.0.1:3306)/app?allowAllFiles=true", false},
		{"mysql", "u:p@tcp(127.0.0.1:3306)/app?timeout=5s", true},
		{"postgres", "postgres://u:p@db.invalid/app?sslmode=verify-full", true},
		{"postgres", "postgres://u:p@db.invalid/app?sslmode=require", false},
		{"postgres", "postgres://u:p@db.invalid/app?sslmode=disable", false},
		{"postgres", "postgres://u:p@127.0.0.1/app?sslmode=disable&host=db.invalid", false},
		{"postgres", "postgres://u:p@127.0.0.1/app?sslmode=disable&sslmode=verify-full", false},
		{"postgres", "postgres://u:p@[::1]/app?sslmode=disable", true},
	} {
		if safePrimaryDSN(tc.driver, tc.dsn) != tc.ok {
			t.Fatalf("unexpected profile check for %s", tc.dsn)
		}
	}
}

func TestPrimaryHealthRedaction(t *testing.T) {
	const hidden = "private.host.name"
	for _, tc := range []struct {
		err  error
		code string
	}{
		{context.DeadlineExceeded, "timeout"},
		{&mysql.MySQLError{Number: 1419, Message: hidden}, "access"},
		{&mysql.MySQLError{Number: 1040, Message: hidden}, "capacity"},
		{&pq.Error{Code: "42501", Message: hidden}, "access"},
		{&pq.Error{Code: "53300", Message: hidden}, "capacity"},
		{&pq.Error{Code: "42P01", Message: hidden}, "schema"},
		{errSwitch, "switch"},
		{errors.New("dial tcp " + hidden), "connection"},
	} {
		issue := PrimaryIssue(tc.err)
		if issue.Code != tc.code || strings.Contains(issue.Advice, hidden) {
			t.Fatal(issue)
		}
	}
}
