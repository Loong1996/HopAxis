// Package persist provides single-writer controller and local Node storage.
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
	"strings"
)

type Store struct {
	*sql.DB
	lock     *os.File
	external bool
	// Installed once, before serving requests. A Node store leaves this nil.
	OnCommit func(topic, key string)
}

func (s *Store) External() bool { return s.external }

func Open(dir, role, schema string) (*Store, error) {
	return openStore(dir, role, schema, nil)
}

// ControllerCheck verifies the installation and the existing controller's
// identity before binding a data directory or making any database change.
type ControllerCheck func(PrimaryProfile, []byte) error

func OpenExistingController(dir, schema string, check ControllerCheck) (*Store, error) {
	if check == nil {
		return nil, fmt.Errorf("自动接管须核对既有主库身份")
	}
	return openStore(dir, "controller", schema, check)
}

func openStore(dir, role, schema string, check ControllerCheck) (*Store, error) {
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
	if role == "controller" {
		db, err := controllerDB(path, schema, check)
		if err != nil {
			f.Close()
			return nil, err
		}
		if db != nil {
			return &Store{DB: db, lock: f, external: true}, nil
		}
		if check != nil {
			f.Close()
			return nil, fmt.Errorf("自动接管只支持已初始化的外部主库")
		}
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
	store := &Store{DB: db, lock: f}
	if role == "controller" && exists(path+".primary") {
		if err = store.verifySQLiteBinding(path); err == nil {
			err = checkPrimaryIdentity(store)
		}
		if err != nil {
			store.Close()
			return nil, err
		}
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS kv(k TEXT PRIMARY KEY, v BLOB NOT NULL);" + schema); err != nil {
		store.Close()
		return nil, err
	}
	if role == "controller" && strings.Contains(schema, "commerce_orders") {
		if err = sqliteOrderIndex(db); err != nil {
			store.Close()
			return nil, err
		}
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
	var notices noticeSet
	if s.OnCommit != nil {
		transactions.Store(tx, &notices)
		defer transactions.Delete(tx)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for n := range notices {
		s.OnCommit(n.topic, n.key)
	}
	return nil
}

type DB interface {
	Query(string, ...any) (*sql.Rows, error)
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
