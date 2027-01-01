package persist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestConsolePrimaryDSN(t *testing.T) {
	for _, driver := range []string{"mysql", "postgres"} {
		for _, host := range []string{"db.example.org", "database", "192.168.1.20", "::1", "127.0.0.1"} {
			p, e := NewConsolePrimary("next", driver, host, "", "test", "unit", "t:@/a?b# c%", false)
			if e != nil || !safePrimaryDSN(driver, p.dsn) {
				t.Fatal(driver, host, e)
			}
			want := "tls=true"
			if driver == "postgres" {
				want = "sslmode=verify-full"
			}
			if !strings.Contains(p.dsn, want) {
				t.Fatal("missing TLS verification")
			}
			if _, _, e := selectProfile(t.TempDir(), p.Profile().Name, nil); e == nil {
				t.Fatal("web target inferred from browser name")
			}
			if _, d, e := selectProfile(t.TempDir(), p.Profile().Name, []ConsolePrimary{p}); e != nil || d != p.dsn {
				t.Fatal("recognized target rejected")
			}
		}
		for _, host := range []string{"/tmp/pg.sock", "localhost?sslmode=disable", "db.example.org/sslcert=/tmp/x", "127.0.0.1:1800", "169.254.169.254", "0.0.0.0", "[::]", "::ffff:127.0.0.1", "a,b", "127.1", "fe80::1%eth0"} {
			if _, e := NewConsolePrimary("next", driver, host, "", "test", "unit", "test-only", false); e == nil {
				t.Error("accepted host", host)
			}
		}
		if _, e := NewConsolePrimary("next", driver, "db.example.org", "", "test", "unit", "test-only", true); e == nil {
			t.Error("plaintext remote")
		}
		if _, e := NewConsolePrimary("../config", driver, "127.0.0.1", "", "test", "unit", "test-only", true); e == nil {
			t.Error("path alias")
		}
		if _, e := NewConsolePrimary("next", driver, "127.0.0.1", "", "db?sslkey=/tmp/key", "unit", "test-only", true); e == nil {
			t.Fatal("embedded option")
		}
	}
}

func TestConsolePrimaryBootCredential(t *testing.T) {
	dir := t.TempDir()
	c, e := NewConsolePrimary("main", "postgres", "127.0.0.1", "", "primary", "unit", "dummy-do-not-log", true)
	if e != nil {
		t.Fatal(e)
	}
	p := c.Profile()
	p.ID = identity.Random()
	sealed, e := bindConsolePrimary(dir, p, c.dsn)
	if e != nil || strings.Contains(sealed, "dummy-do-not-log") {
		t.Fatal("seal")
	}
	if _, v, e := boundProfile(dir, p, sealed); e != nil || v != c.dsn {
		t.Fatal("opening")
	}
	b := primaryBinding{Target: p, Job: identity.Random(), Environment: originalEnv(), LocalSecret: sealed}
	if !b.valid() {
		t.Fatal("binding")
	}
	if e = publishRecord(filepath.Join(dir, "controller.db.primary"), b); e != nil {
		t.Fatal(e)
	}
	if actual, digest, e := ActiveConsolePrimary(dir); e != nil || actual != p.Name || digest != c.Digest() {
		t.Fatal("active profile")
	}
	changed := p
	changed.ID = identity.Random()
	if _, _, e = boundProfile(dir, changed, sealed); e == nil {
		t.Fatal("cross-install credential")
	}
	if _, _, e = boundProfile(t.TempDir(), p, sealed); e == nil {
		t.Fatal("cross-directory credential")
	}
	key := filepath.Join(dir, "database-private", "active.key")
	if e = os.Chmod(key, 0644); e != nil {
		t.Fatal(e)
	}
	if _, _, e = boundProfile(dir, p, sealed); e == nil {
		t.Fatal("world readable key accepted")
	}
	other := t.TempDir()
	if e = os.Symlink(t.TempDir(), filepath.Join(other, "database-private")); e != nil {
		t.Fatal(e)
	}
	if _, e = bindConsolePrimary(other, p, c.dsn); e == nil {
		t.Fatal("symlinked credential store")
	}
}
