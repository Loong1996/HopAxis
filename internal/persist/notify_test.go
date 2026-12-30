package persist

import (
	"database/sql"
	"errors"
	"testing"
)

func TestNotifyAfterCommitOnly(t *testing.T) {
	s, e := Open(t.TempDir(), "local", "")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	observed := 0
	s.OnCommit = func(topic, key string) {
		observed++
		var v int
		if topic != "work" || key != "edge" || Load(s, "test", &v) != nil || v != 2 {
			t.Error("not visible after commit")
		}
	}
	failed := errors.New("rollback")
	for i := 1; i <= 2; i++ {
		e = s.Update(func(tx *sql.Tx) error {
			if e := Save(tx, "test", i); e != nil {
				return e
			}
			Notify(tx, "work", "edge")
			Notify(tx, "work", "edge")
			if observed != 0 {
				t.Error("pre-commit notification")
			}
			if i == 1 {
				return failed
			}
			return nil
		})
		if i == 1 && !errors.Is(e, failed) || i == 2 && e != nil {
			t.Fatal(e)
		}
	}
	if observed != 1 {
		t.Fatalf("got %d notifications", observed)
	}
}
