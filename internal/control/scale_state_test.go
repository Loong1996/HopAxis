package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNodeReportWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		seen := time.Now()
		for _, tc := range []struct {
			name                      string
			age                       time.Duration
			enrolled, restarted, want bool
		}{
			{"fresh", 0, true, false, true},
			{"before", 25*time.Second - time.Nanosecond, true, false, true},
			{"boundary", 25 * time.Second, true, false, false},
			{"stale", 26 * time.Second, true, false, false},
			{"future", -time.Nanosecond, true, false, false},
			{"unregistered", time.Second, false, false, false},
			{"restarted", time.Second, true, true, false},
		} {
			last := seen.Add(-tc.age)
			raw, err := json.Marshal(storedNodeStatus{NodeStatus: &spec.NodeStatus{LastSeen: &last, Online: true}, Restarted: tc.restarted})
			if err != nil {
				t.Fatal(err)
			}
			var st spec.NodeStatus
			if err := decodeNodeStatus(&st, tc.enrolled, raw); err != nil || st.Online != tc.want || st.LastSeen == nil || !st.LastSeen.Equal(last) {
				t.Fatalf("%s: online=%v last=%v err=%v", tc.name, st.Online, st.LastSeen, err)
			}
		}
	})
}

type scaleQueryCounter struct {
	persist.DB
	count int
}

func (c *scaleQueryCounter) Query(query string, args ...any) (*sql.Rows, error) {
	c.count++
	return c.DB.Query(query, args...)
}

func (c *scaleQueryCounter) QueryRow(query string, args ...any) *sql.Row {
	c.count++
	return c.DB.QueryRow(query, args...)
}

// Compare against the single-node reader independently of row order. This
// also checks that registration changes require no new catalog version.
func checkScaleNodes(t *testing.T, s *Server, nodes []spec.Node) {
	t.Helper()
	db := &scaleQueryCounter{DB: s.db}
	want := make([]spec.NodeStatus, len(nodes))
	start := time.Now()
	for i, n := range nodes {
		st, err := status(db, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		want[i] = st
	}
	t.Logf("individual node statuses duration=%v queries=%d", time.Since(start), db.count)
	db.count = 0
	start = time.Now()
	got, err := stateNodes(db, nodes)
	t.Logf("batched node statuses duration=%v queries=%d", time.Since(start), db.count)
	if err != nil || db.count != 1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("batch of %d nodes differed from point reads: queries=%d, err=%v", len(nodes), db.count, err)
	}
}

func TestStateBatchOrderAndFreshness(t *testing.T) {
	s := scaleServer(t)
	nodes := []spec.Node{{ID: "waiting"}, {ID: "missing"}, {ID: "live"}, {ID: "expired"}, {ID: "revoked"}}
	now := time.Now().UTC()
	old := now.Add(-time.Minute)
	insert := func(id, cert string, lastSeen *time.Time) {
		t.Helper()
		var payload []byte
		if lastSeen != nil {
			var err error
			payload, err = json.Marshal(spec.NodeStatus{ID: id, Online: true, Enrolled: true, LastSeen: lastSeen})
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.db.Exec("INSERT INTO nodes(id,cert,status) VALUES(?,?,?)", id, cert, payload); err != nil {
			t.Fatal(err)
		}
	}
	insert("live", "cert", &now)
	insert("expired", "cert", &old)
	insert("waiting", "", nil)
	insert("revoked", "", &now)
	// An unrelated row must not enter the result or prevent its decoding.
	if _, err := s.db.Exec("INSERT INTO nodes(id,status) VALUES('retired','bad-json')"); err != nil {
		t.Fatal(err)
	}
	got, err := stateNodes(s.db, nodes)
	if err != nil || len(got) != len(nodes) || !got[2].Enrolled || !got[2].Online || !got[3].Enrolled ||
		got[3].Online || got[4].Enrolled || got[4].Online || got[0].Enrolled || got[1].ID != "missing" {
		t.Fatalf("incorrect status or order: %+v, err=%v", got, err)
	}
	checkScaleNodes(t, s, nodes)
	if _, err := s.db.Exec("DELETE FROM nodes WHERE id='live'"); err != nil {
		t.Fatal(err)
	}
	checkScaleNodes(t, s, nodes)
	if _, err := stateNodes(s.db, []spec.Node{{ID: "retired"}}); err == nil {
		t.Fatal("invalid current status was silently discarded")
	}
	empty, err := s.state("", false)
	if err != nil || empty.Nodes != nil || empty.Usage != nil {
		t.Fatal("empty state no longer preserves null lists", err)
	}
}

func TestReadJSONRowLifetime(t *testing.T) {
	s := scaleServer(t)
	if _, err := read[snapshot](s.db, "SELECT body FROM versions WHERE revision=?", 100); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing row returned %v", err)
	}
	for _, q := range []string{"SELECT NULL", "SELECT CAST('bad' AS BLOB)"} {
		var syntax *json.SyntaxError
		if _, err := read[snapshot](s.db, q); !errors.As(err, &syntax) {
			t.Fatalf("expected JSON decoding error, got %v", err)
		}
	}
	// The first row must still be intact after its cursor has closed and
	// this single-connection store has been reused for a different query.
	first, err := read[json.RawMessage](s.db, "SELECT CAST(? AS BLOB)", `{"v":"first"}`)
	if err != nil {
		t.Fatal(err)
	}
	second, err := read[json.RawMessage](s.db, "SELECT ? UNION ALL SELECT ?", `{"v":"other"}`, "ignored")
	if err != nil || string(first) != `{"v":"first"}` || string(second) != `{"v":"other"}` || s.db.Stats().InUse != 0 {
		t.Fatalf("incorrect first-row lifetime: %s, %s, err=%v", first, second, err)
	}
}
