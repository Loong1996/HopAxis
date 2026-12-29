package persist

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
)

const orderTestSchema = `
CREATE TABLE IF NOT EXISTS commerce_orders(
 id TEXT PRIMARY KEY, account TEXT NOT NULL, state TEXT NOT NULL,
 created INTEGER NOT NULL, charged INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS commerce_orders_state ON commerce_orders(state,created);`

func TestOrderIndexSQLite(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	for _, name := range []string{"fresh", "existing"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if name == "existing" {
				old, err := sql.Open("sqlite", filepath.Join(dir, "controller.db"))
				if err != nil {
					t.Fatal(err)
				}
				_, err = old.Exec(orderTestSchema + `
					INSERT INTO commerce_orders(rowid,id,account,state,created,charged) VALUES
					(7,'old','a','completed',1,3),(19,'new','a','pending',2,4),(20,'other','b','pending',3,5);`)
				if err = errors.Join(err, old.Close()); err != nil {
					t.Fatal(err)
				}
			}
			var version int
			for pass := range 2 {
				db, err := Open(dir, "controller", orderTestSchema)
				if err != nil {
					t.Fatal(err)
				}
				var got int
				if err = db.QueryRow("PRAGMA schema_version").Scan(&got); err != nil || pass > 0 && version != got {
					t.Fatalf("unexpected schema change on reopen %d -> %d: %v", version, got, err)
				}
				version = got
				if name == "existing" {
					var snapshot string
					if err = db.QueryRow(`SELECT group_concat(rowid||'-'||id||'-'||charged,',' ORDER BY rowid)
						FROM commerce_orders`).Scan(&snapshot); err != nil || snapshot != "7-old-3,19-new-4,20-other-5" {
						t.Fatal("order or rowid changed", snapshot, err)
					}
				}
				for _, tc := range []struct{ query, index string }{
					{"SELECT SUM(charged) FROM commerce_orders WHERE account='a'", "commerce_orders_account"},
					{"SELECT id FROM commerce_orders WHERE account='a' AND rowid<=19 ORDER BY rowid DESC LIMIT 51", "commerce_orders_account"},
					{"SELECT COUNT(*) FROM commerce_orders WHERE account='a' AND state='pending' AND rowid<=19", "commerce_orders_pending_account"},
				} {
					rows, err := db.Query("EXPLAIN QUERY PLAN " + tc.query)
					if err != nil {
						t.Fatal(err)
					}
					var plan string
					for rows.Next() {
						var step string
						if err = rows.Scan(new(int), new(int), new(int), &step); err != nil {
							t.Fatal(err)
						}
						plan += step
					}
					if err = rows.Err(); err != nil || !strings.Contains(plan, tc.index) || strings.Contains(plan, "TEMP B-TREE") {
						t.Fatalf("%s: %s %v", tc.query, plan, err)
					}
				}
				if err = db.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestOrderIndexOptional(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(orderTestSchema + "PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if err = sqliteOrderIndex(db); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='commerce_orders_account'").Scan(&n); err != nil || n != 0 {
		t.Fatal("read-only database changed", n, err)
	}
	// The controller must never replace an operator's same-name index.
	if _, err = db.Exec("PRAGMA query_only=OFF; CREATE INDEX commerce_orders_account ON commerce_orders(charged)"); err != nil {
		t.Fatal(err)
	}
	if err = sqliteOrderIndex(db); err != nil {
		t.Fatal(err)
	}
	var column string
	if err = db.QueryRow("SELECT name FROM pragma_index_info('commerce_orders_account')").Scan(&column); err != nil || column != "charged" {
		t.Fatal("existing index changed", column, err)
	}
	for _, err := range []error{
		&mysql.MySQLError{Number: 1142}, &mysql.MySQLError{Number: 1205},
		&pq.Error{Code: pqerror.InsufficientPrivilege}, &pq.Error{Code: pqerror.LockNotAvailable},
	} {
		if got := orderIndexError(err); got != nil {
			t.Fatal("optional index stopped startup", got)
		}
	}
	for _, err := range []error{
		driver.ErrBadConn, sql.ErrConnDone, &mysql.MySQLError{Number: 1146}, &pq.Error{Code: pqerror.UndefinedTable},
	} {
		if got := orderIndexError(err); !errors.Is(got, err) {
			t.Fatal("unexpected primary failure ignored", err)
		}
	}
}
