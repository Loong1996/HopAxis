// Package persist provides local-only, single-writer SQLite storage.
package persist

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
)

type Store struct {
	*sql.DB
	lock *os.File
}

func Open(dir, role, schema string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, role+".db"))
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s 已在此数据目录运行: %w", role, err)
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		f.Close()
		return nil, err
	}
	file.Close()
	uri := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite", uri.String()+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)")
	if err != nil {
		f.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	store := &Store{db, f}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS kv(k TEXT PRIMARY KEY, v BLOB NOT NULL);" + schema); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}
func (s *Store) Close() error { err := s.DB.Close(); s.lock.Close(); return err }
func (s *Store) Update(fn func(*sql.Tx) error) error {
	tx, e := s.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type DB interface {
	QueryRow(string, ...any) *sql.Row
	Exec(string, ...any) (sql.Result, error)
}

func Load(db DB, k string, dst any) error {
	var b []byte
	if err := db.QueryRow("SELECT v FROM kv WHERE k=?", k).Scan(&b); err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}
func Save(db DB, k string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	_, e = db.Exec("INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v", k, b)
	return e
}
