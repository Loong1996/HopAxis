package control

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/bcrypt"
)

// A normal go test must not write to a primary inherited from the shell.
// Only scripts/test_database_runtime.sh supplies disposable test databases.
func TestMain(m *testing.M) {
	if os.Getenv("HOPAXIS_RUNTIME_TEST") == "" {
		os.Unsetenv("HOPAXIS_DB_DRIVER")
		os.Unsetenv("HOPAXIS_DB_DSN_FILE")
	}
	os.Exit(m.Run())
}

// This is restricted to the per-test container in test_database_runtime.sh.
// Ordinary runs clear database settings even if the parent shell uses them.
func integrationDBFixture(t *testing.T) bool {
	t.Helper()
	engine := os.Getenv("HOPAXIS_DB_DRIVER")
	return os.Getenv("HOPAXIS_DB_SUITE") == "integration" && "Test"+os.Getenv("HOPAXIS_RUNTIME_TEST") == t.Name() &&
		(engine == "mysql" || engine == "postgres") && os.Getenv("HOPAXIS_DB_DSN_FILE") == "/tmp/"+engine+".dsn"
}

func integrationDBKey(t *testing.T, name string) bool {
	return integrationDBFixture(t) && (name == "HOPAXIS_RUNTIME_TEST" || name == "HOPAXIS_DB_SUITE" || name == "HOPAXIS_DB_DRIVER" || name == "HOPAXIS_DB_DSN_FILE")
}

// Only the isolated integration script supplies a fresh database for the
// exact selected test. Keep local runs independent of operator settings.
func selectFixtureStore(t *testing.T) {
	t.Helper()
	if "Test"+os.Getenv("HOPAXIS_RUNTIME_TEST") != t.Name() {
		t.Setenv("HOPAXIS_DB_DRIVER", "")
		t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	}
}

func TestExternalDBPrimary(t *testing.T) {
	if os.Getenv("HOPAXIS_RUNTIME_TEST") != "ExternalDBPrimary" {
		t.Skip("run scripts/test_database_runtime.sh")
	}
	options := Options{DataDir: t.TempDir(), Password: "testing-credential-2026"}
	s, err := Open(options)
	if err != nil {
		t.Fatal(err)
	}
	if !s.db.External() {
		t.Fatal("silent fallback")
	}
	if _, err = os.Stat(filepath.Join(options.DataDir, "controller.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected SQLite file")
	}
	if second, err := Open(Options{DataDir: t.TempDir(), Password: options.Password}); err == nil {
		second.Close()
		t.Fatal("accepted two writers")
	} else if !strings.Contains(err.Error(), "写锁") {
		t.Fatal(err)
	}
	fingerprint := s.Fingerprint()
	admin := testConsole(t, s).login(t)
	admin.call(t, "GET /backup", "", 409)
	admin.call(t, "POST /backup/encrypted", "{}", 409)
	catalog := spec.Catalog{Nodes: []spec.Node{{ID: "a", Address: "10.1.0.1"}}}
	j := submit(t, s, catalog, 0)
	if j.Revision != 1 || j.Status != "succeeded" {
		t.Fatal(j)
	}
	join(t, s, "a")
	admin.call(t, "GET /state", "", 200)
	if _, err = s.assistantQuery(t.Context(), assistant.Query{Topic: assistant.Overview}); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("rollback")
	if err = s.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, "rollback-check", "discard"); err != nil {
			return err
		}
		return stop
	}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("VACUUM INTO ?", filepath.Join(t.TempDir(), "forbidden")); err == nil || !strings.Contains(err.Error(), "原生") {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	newPassword := "replacement-credential-2026"
	if err = ChangePassword(t.TempDir(), newPassword); err == nil {
		t.Fatal("password reset from unbound directory")
	}
	if err = ChangePassword(options.DataDir, newPassword); err != nil {
		t.Fatal(err)
	}
	options.Password = ""
	again, err := Open(options)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if bcrypt.CompareHashAndPassword(again.auth.PasswordHash, []byte(newPassword)) != nil {
		t.Fatal("external admin password was not updated")
	}
	if err = ChangePassword(options.DataDir, newPassword); err == nil {
		t.Fatal("changed password behind active writer")
	}
	if again.Fingerprint() != fingerprint {
		t.Fatal("identity changed")
	}
	st, err := again.state("", true)
	if err != nil || !st.ExternalDatabase || st.Revision != 1 || len(st.Jobs) != 1 || len(st.Nodes) != 1 || !st.Nodes[0].Enrolled {
		t.Fatal("missing persisted state", err)
	}
	public, err := again.state("", false)
	if err != nil || public.ExternalDatabase {
		t.Fatal("external database exposed to API keys", err)
	}
	var x string
	if err = persist.Load(again.db, "rollback-check", &x); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("rollback lost", err)
	}
	// Force the database/sql pool to discard its idle physical connection.
	// The stale controller must not reconnect, even after the lock is free.
	again.db.SetMaxIdleConns(0)
	if err = again.db.Ping(); err == nil {
		t.Fatal("lost session reconnected")
	}
	if err = persist.Save(again.db, "stale", true); err == nil {
		t.Fatal("old writer resumed")
	}
}

func TestExternalDBPluginRevoke(t *testing.T) {
	if os.Getenv("HOPAXIS_RUNTIME_TEST") != "ExternalDBPluginRevoke" {
		t.Skip("run scripts/test_database_runtime.sh")
	}
	s, _ := fixture(t)
	if !s.db.External() {
		t.Fatal("not an external database")
	}
	peer := join(t, s, "a")
	p := plugins.Builtin()
	if err := s.changePlugin(pluginChange{ID: "bbr", SHA256: p.SHA256, Operation: "install"}); err != nil {
		t.Fatal(err)
	}
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.PluginFeature}}}
	if _, err := s.exchange(peer, report); err != nil {
		t.Fatal(err)
	}
	task := pluginAction{ID: "bbr", SHA256: p.SHA256, Node: "a", Action: spec.PluginPlan, Target: &spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq"}}
	if _, err := s.queuePlugin(task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.queuePlugin(task); err == nil {
		t.Fatal("two pending jobs for one node")
	}
	if _, err := s.registration("a", true); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow("SELECT plugin,digest,command FROM plugin_jobs WHERE node=? AND status='pending'", "a").Scan(new(string), new(string), new([]byte)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("node delete trigger did not revoke pending work", err)
	}
	testConsole(t, s).login(t).call(t, "GET /plugins", "", 200)
}

func TestExternalDBConstraints(t *testing.T) {
	if os.Getenv("HOPAXIS_RUNTIME_TEST") != "ExternalDBConstraints" {
		t.Skip("run scripts/test_database_runtime.sh")
	}
	s, _ := fixture(t)
	if !s.db.External() {
		t.Fatal("not an external database")
	}
	const write = "INSERT INTO ddns VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body,name=excluded.name"
	if _, err := s.db.Exec(write, "first", "shared", []byte("old")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(write, "second", "shared", []byte("new")); err == nil {
		t.Fatal("updated wrong row on unique name collision")
	}
	var body string
	if err := s.db.QueryRow("SELECT body FROM ddns WHERE id=?", "first").Scan(&body); err != nil || body != "old" {
		t.Fatal("original was modified", err)
	}
	if _, err := s.db.Exec("INSERT OR IGNORE INTO commerce_grants VALUES(?,?)", "missing", "missing"); err == nil {
		t.Fatal("foreign key error ignored")
	}
	if _, err := s.db.Exec("DELETE FROM nodes WHERE id=?; DELETE FROM versions", "x"); err == nil {
		t.Fatal("unknown statement accepted")
	}
}
