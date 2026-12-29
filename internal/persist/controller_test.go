package persist

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestControllerDriverSelection(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "mysql")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	dir := t.TempDir()
	for _, cfg := range [][2]string{{"mysql", ""}, {"", "/missing"}, {"mysql", "/missing"}, {"unknown", "/missing"}} {
		t.Setenv("HOPAXIS_DB_DRIVER", cfg[0])
		t.Setenv("HOPAXIS_DB_DSN_FILE", cfg[1])
		if s, err := Open(dir, "controller", ""); err == nil {
			s.Close()
			t.Fatalf("unexpected fallback: %q", cfg)
		}
		if _, err := os.Stat(filepath.Join(dir, "controller.db")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("created SQLite database")
		}
	}
	node, err := Open(dir, "node", "")
	if err != nil {
		t.Fatal(err)
	}
	if node.External() {
		t.Fatal("Node must stay local")
	}
	node.Close()
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	if err = os.WriteFile(filepath.Join(dir, "controller.db.external"), []byte("mysql test"), 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(dir, "controller", ""); err == nil {
		s.Close()
		t.Fatal("missing environment caused fallback")
	}
}

func TestControllerCatalog(t *testing.T) {
	for _, pg := range []bool{false, true} {
		c, err := compileCatalog(pg)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range []struct {
			q string
			n int
		}{
			{"SELECT v FROM kv WHERE k=?", 0},
			{"SELECT v FROM kv WHERE k=?; DROP TABLE kv", 1},
			{"SELECT v FROM kv WHERE k='secret'", 0},
			{"VACUUM INTO ?", 1},
		} {
			if _, err = c.lookup(x.q, x.n); err == nil {
				t.Fatalf("accepted %q", x.q)
			}
		}
		got, err := c.lookup(" INSERT INTO jobs(id,body)\n VALUES(?,?)", 2)
		if err != nil || got.returning != pg {
			t.Fatal("job mapping", err)
		}
	}
	q, n := bind("SELECT '?', 'it''s ?' WHERE x=? AND y=?", true)
	if q != "SELECT '?', 'it''s ?' WHERE x=$1 AND y=$2" || n != 2 {
		t.Fatal(q)
	}
}

// Catch new controller SQL at development time. Dynamic projections (orders,
// payments) are exercised separately by the real database integration tests.
func TestControllerLiteralCoverage(t *testing.T) {
	c, err := compileCatalog(true)
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../control/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("missing controller sources", err)
	}
	set := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(set, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			x, ok := n.(*ast.BasicLit)
			if !ok || x.Kind != token.STRING {
				return true
			}
			q, err := strconv.Unquote(x.Value)
			if err != nil {
				t.Error(err)
				return true
			}
			q = normalize(q)
			if !(strings.HasPrefix(q, "SELECT ") || strings.HasPrefix(q, "INSERT ") || strings.HasPrefix(q, "DELETE FROM ") || strings.HasPrefix(q, "UPDATE ")) {
				return true
			}
			switch q {
			case "INSERT INTO commerce_orders(", "SELECT digest,", "SELECT id,provider,live,cents,state,created,coalesce(settled,0),account,checkout,qr<>'',coalesce(transaction_id,''),merchant FROM pay_orders":
				return true
			}
			if _, ok := c[q]; !ok {
				t.Errorf("%s: review and register SQL in statements.sql: %s", set.Position(x.Pos()), q)
			}
			return true
		})
	}
}
