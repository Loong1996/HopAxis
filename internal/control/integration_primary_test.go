package control

import (
	"database/sql"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Only for the networkless two-engine integration fixture. Observations of
// committed rows go through a separate native connection. This keeps private
// test assertions and synthetic invoice seeds out of the production SQL list.
func fixtureInspector(t *testing.T) *sql.DB {
	t.Helper()
	if !integrationDBFixture(t) {
		t.Fatal("an isolated runtime database is required")
	}
	driver := os.Getenv("HOPAXIS_DB_DRIVER")
	raw, err := os.ReadFile(os.Getenv("HOPAXIS_DB_DSN_FILE"))
	if err != nil {
		t.Fatal("missing private fixture DSN")
	}
	dsn := strings.TrimSuffix(string(raw), "\n")
	pattern := `^root:[a-f0-9]{40}@tcp\(127\.0\.0\.1:3306\)/runtime_[0-9]+\?timeout=5s$`
	if driver == "postgres" {
		pattern = `^postgres://postgres:[a-f0-9]{40}@127\.0\.0\.1:5432/runtime_[0-9]+\?sslmode=disable&connect_timeout=5$`
	}
	if !regexp.MustCompile(pattern).MatchString(dsn) {
		t.Fatal("only disposable loopback fixtures can be inspected")
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal("could not open isolated inspector")
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	return db
}

// Only simple, single-statement test literals use this helper.
func fixtureBind(s string) string {
	if os.Getenv("HOPAXIS_DB_DRIVER") == "postgres" {
		for n := 1; strings.Contains(s, "?"); n++ {
			s = strings.Replace(s, "?", "$"+strconv.Itoa(n), 1)
		}
	}
	return s
}
func (f *Server) observedNumber(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var result int64
	if !f.db.External() || !integrationDBFixture(t) {
		settlementCheck(t, f.db.QueryRow(query, args...).Scan(&result))
		return result
	}
	if !strings.HasPrefix(query, "SELECT ") || strings.Contains(query, ";") {
		t.Fatal("expected a scalar read")
	}
	db := fixtureInspector(t)
	tx, err := db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	settlementCheck(t, err)
	defer tx.Rollback()
	settlementCheck(t, tx.QueryRow(fixtureBind(query), args...).Scan(&result))
	return result
}
