package evidence

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func newArchive(t *testing.T) *Archive {
	t.Helper()
	a, e := Open(t.TempDir(), "local-test-key")
	check(t, e)
	t.Cleanup(func() { check(t, a.Close()) })
	return a
}

func TestDailyBlockSearch(t *testing.T) {
	a := newArchive(t)
	at := time.Now().UnixMilli()/dayMillis*dayMillis + 5000
	rows := observations(600, at)
	rows[0].At -= dayMillis
	rows[1].At -= dayMillis
	for i := range rows {
		rows[i].Paths[0].Account = "customer-" + fmt.Sprint(i%5)
		if i%2 == 1 {
			rows[i].Paths[0].IX = "ix-b"
		}
	}
	check(t, a.Append("connections", []byte("all"), rows))
	sum, e := a.Summary()
	check(t, e)
	if sum.Total != 600 || sum.HotBytes == 0 || sum.ColdBytes == 0 || sum.Bytes <= sum.HotBytes+sum.ColdBytes || sum.FileBytes == 0 {
		t.Fatal(sum)
	}
	var sealed []byte
	check(t, a.QueryRow("SELECT sealed FROM audit_blocks WHERE cold=0 LIMIT 1").Scan(&sealed))
	if bytes.Contains(sealed, []byte("customer")) || bytes.Contains(sealed, []byte(rows[2].Event.Peer)) {
		t.Fatal("plaintext in payload")
	}
	f := Filter{From: at - dayMillis, Until: at + 10, Kind: "connection", IX: "ix-a", Account: "customer-2", Phase: "open", IP: "::ffff:192.0.2.8", Node: "front"}
	var seen []Row
	for {
		page, e := a.Search(f, 13)
		check(t, e)
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			if r.Event.Phase != "open" || r.Paths[0].IX != "ix-a" || r.Paths[0].Account != "customer-2" {
				t.Fatal(r)
			}
			if len(seen) > 0 && seen[len(seen)-1].Seq <= r.Seq {
				t.Fatal("page ordering")
			}
			seen = append(seen, r)
		}
		f.Before = page[len(page)-1].Seq
	}
	if len(seen) != 60 {
		t.Fatalf("cross-block pagination returned %d records", len(seen))
	}
	f.Before = 0
	f.Phase = "closed"
	found, e := a.Search(f, 10)
	check(t, e)
	if len(found) != 0 {
		t.Fatal("different rows in same block combined into a false positive")
	}
	f = Filter{From: at - 1, Until: at + 10, LegSide: "outgoing", LegFrom: rows[22].Event.Outbound, LegTo: rows[22].Event.Remote, Protocol: "tcp"}
	found, e = a.Search(f, 5)
	check(t, e)
	if len(found) != 2 || found[0].Seq != 24 || found[1].Seq != 23 {
		t.Fatal("adjacent-leg filter", found)
	}
}

func TestBlockHoldAndPurge(t *testing.T) {
	a := newArchive(t)
	at := time.Now().UnixMilli()
	rows := observations(480, at)
	check(t, a.Append("batch", []byte("one"), rows))
	check(t, a.Cursor("events/activation", 42, []Row{{Kind: "change", At: at + 500}}))
	ids := []int64{1, 2, 256, 460}
	check(t, a.Hold(ids, "ref", false))
	if e := a.Hold([]int64{17, 2}, "other", false); e == nil {
		t.Fatal("conflicting hold accepted")
	}
	if !errors.Is(a.Purge(), errHeld) {
		t.Fatal("purge removed protected data")
	}
	sum, e := a.Summary()
	check(t, e)
	if sum.Total != 481 || sum.Held != 4 {
		t.Fatal(sum)
	}
	_, e = a.Prune(at + 10)
	check(t, e)
	sum, e = a.Summary()
	check(t, e)
	if sum.Total != 5 || sum.Held != 4 {
		t.Fatal(sum)
	}
	f := Filter{From: at - 500, Until: at + 1000, Kind: "connection", Case: "ref", Service: "bench-service-0001"}
	p, e := a.Search(f, 12)
	check(t, e)
	if len(p) != 4 {
		t.Fatal(p)
	}
	for _, r := range p {
		if !slices.Contains(ids, r.Seq) {
			t.Fatal("wrong preserved sequence", r)
		}
	}
	var bad int
	check(t, a.QueryRow("SELECT count(*) FROM audit_terms WHERE word=?", a.token("session", rows[110].Event.Session)).Scan(&bad))
	if bad != 0 {
		t.Fatal("expired posting still present")
	}
	check(t, a.Hold(ids, "ref", true))
	check(t, a.Purge())
	check(t, a.QueryRow("SELECT count(*) FROM audit_blocks").Scan(&bad))
	if bad != 0 {
		t.Fatal("payload left after purge")
	}
	check(t, a.QueryRow("SELECT count(*) FROM audit_terms").Scan(&bad))
	if bad != 0 {
		t.Fatal("postings left after purge")
	}
	var c int64
	check(t, a.LoadCursor("events/activation", &c))
	if c != 42 {
		t.Fatal("cursor reset")
	}
	check(t, a.Append("next", []byte("two"), rows[:1]))
	f.Case = ""
	p, e = a.Search(f, 1)
	check(t, e)
	if len(p) != 1 || p[0].Seq <= 481 {
		t.Fatal("reset of public IDs", p)
	}
}

func TestLegacyUpgrade(t *testing.T) {
	dir := t.TempDir()
	old, e := Open(dir, "key")
	check(t, e)
	at := time.Now().UnixMilli()
	// Recreate a pre-upgrade archive with per-row ciphertext, postings,
	// a held event and a v1-only schema.
	_, e = old.Exec("DROP TABLE audit_terms; DROP TABLE audit_blocks; DROP INDEX legacy_events")
	check(t, e)
	rows := observations(4, at)
	rows[1].Held = "case-1"
	check(t, old.Update(func(tx *sql.Tx) error {
		for i, r := range rows {
			id := old.token("row", fmt.Sprintf("legacy/%d", i))
			b, e := old.seal(id, r)
			if e != nil {
				return e
			}
			res, e := tx.Exec("INSERT INTO records(uid,at,until,kind,sealed,hold) VALUES (?,?,?,?,?,?)", id, r.At, r.end(), r.Kind, b, r.Held)
			if e != nil {
				return e
			}
			num, e := res.LastInsertId()
			if e != nil {
				return e
			}
			_, e = tx.Exec("INSERT INTO terms VALUES(?,?)", old.token("service", r.Paths[0].Service), num)
			if e != nil {
				return e
			}
		}
		return nil
	}))
	check(t, old.Close())
	a, e := Open(dir, "key")
	check(t, e)
	defer a.Close()
	check(t, a.Append("modern", []byte("v2"), observations(2, at)))
	f := Filter{From: at - 1, Until: at + 10, Service: "bench-service-0001"}
	before, e := a.Search(f, 10)
	check(t, e)
	if len(before) != 6 || before[4].Held != "case-1" {
		t.Fatal(before)
	}
	_, e = a.Prune(at - 1000)
	check(t, e)
	after, e := a.Search(f, 10)
	check(t, e)
	if len(before) != len(after) {
		t.Fatal(after)
	}
	for i, r := range before {
		if r.Seq != after[i].Seq || r.Held != after[i].Held || *r.Event != *after[i].Event {
			t.Fatal("legacy migration changed facts", r)
		}
	}
	var n int
	check(t, a.QueryRow("SELECT count(*) FROM records WHERE typeof(sealed)='blob'").Scan(&n))
	if n != 0 {
		t.Fatal("migration not performed")
	}
}

func TestBlockIntegrity(t *testing.T) {
	for _, q := range []string{"UPDATE audit_blocks SET cold=1-cold", "UPDATE audit_blocks SET sealed=randomblob(100)", "UPDATE records SET hold='false' WHERE seq=1", "UPDATE records SET uid=randomblob(16) WHERE seq=2", "UPDATE records SET at=at+1 WHERE seq=3"} {
		t.Run(q, func(t *testing.T) {
			a := newArchive(t)
			at := time.Now().UnixMilli()
			check(t, a.Append("batch", []byte("payload"), observations(5, at)))
			_, e := a.Exec(q)
			check(t, e)
			if _, e = a.Search(Filter{From: at - 5, Until: at + 20}, 20); !errors.Is(e, errIntegrity) {
				t.Fatal("unchecked block mutation", e)
			}
		})
	}
}

// Simulate a hot block crossing UTC midnight without a clock dependency.
// Verify the colder encoding preserves the identifiers and hold state.
func TestColdMaintenance(t *testing.T) {
	a := newArchive(t)
	yesterday := time.Now().UnixMilli()/dayMillis*dayMillis - 4000
	rows := observations(38, yesterday)
	rows[0].Held = "case"
	check(t, a.Append("old", []byte("old"), rows))
	check(t, a.Update(func(tx *sql.Tx) error {
		var id int64
		if e := tx.QueryRow("SELECT id FROM audit_blocks").Scan(&id); e != nil {
			return e
		}
		b, e := a.loadBlock(tx, id)
		if e != nil {
			return e
		}
		b.cold = false
		return a.saveBlock(tx, b)
	}))
	s, e := a.Summary()
	check(t, e)
	if s.HotBytes == 0 || s.ColdBytes != 0 {
		t.Fatal("wrong hot partition", s)
	}
	_, e = a.Prune(yesterday - 1)
	check(t, e)
	s, e = a.Summary()
	check(t, e)
	if s.ColdBytes == 0 || s.HotBytes != 0 || s.Held != 1 || s.Total != 38 {
		t.Fatal("wrong cold partition", s)
	}
	found, e := a.Search(Filter{From: yesterday - 2, Until: yesterday + 10, Case: "case", Session: rows[0].Event.Session}, 3)
	check(t, e)
	if len(found) != 1 || found[0].Seq != 1 || *found[0].Event != *rows[0].Event {
		t.Fatal(found)
	}
}

func TestPartitionLookupWithLongSession(t *testing.T) {
	a := newArchive(t)
	at := time.Now().UnixMilli()
	begin := at - 2*dayMillis
	for i := 0; i < 33; i++ {
		rows := observations(2, begin)
		if i == 0 || i == 31 {
			rows[1].Until = at
			rows[1].Event.At = at
		}
		id := fmt.Sprint(i)
		check(t, a.Append("sample/"+id, []byte(id), rows))
	}
	found, e := a.Search(Filter{From: at - 1, Until: at + 10, Node: "front", Phase: "closed"}, 10)
	check(t, e)
	if len(found) != 2 || found[0].Seq != 64 || found[1].Seq != 2 {
		t.Fatal("older sections missed overlapping long sessions", found)
	}
}

func TestAppendRejectsIncoherentBatch(t *testing.T) {
	a := newArchive(t)
	at := time.Now().UnixMilli()
	var bad []Row
	for i := 0; i < 3; i++ {
		r := observations(4, at)
		bad = append(bad, r...)
	}
	// An existing unrelated row with a conflicting UID forces SQL to
	// roll back the receipt, the block and all earlier inserts.
	uid := a.token("row", "target/10")
	_, e := a.Exec("INSERT INTO records(uid,at,until,kind,sealed) VALUES(?,?,?,?,?)", uid, at, at, "gap", []byte("fixture"))
	check(t, e)
	if e = a.Append("target", []byte("attempt-1"), bad); e == nil {
		t.Fatal("conflicting partial insert committed")
	}
	var n int
	check(t, a.QueryRow("SELECT (SELECT count(*) FROM audit_blocks)+(SELECT count(*) FROM batches)+(SELECT count(*) FROM records)").Scan(&n))
	if n != 1 {
		t.Fatal("failed write left orphan data", n)
	}
	_, e = a.Exec("DELETE FROM records WHERE uid=?", uid)
	check(t, e)
	check(t, a.Append("target", []byte("attempt-2"), bad))
}
