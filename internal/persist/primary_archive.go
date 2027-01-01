package persist

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

type PrimaryProgress func(done, total int, rows int64)

func validPrimaryHeader(h archiveHeader, portable bool) bool {
	if h.Driver == "sqlite" {
		return portable && h.Format == "hopaxis-primary-v1"
	}
	return (h.Driver == "mysql" || h.Driver == "postgres") && h.Format == "hopaxis-external-v1"
}

// ArchivePrimary is used after draining readers and writers. SQLite's implicit
// rowids are part of the logical schema, so VACUUM INTO is not interchangeable.
func (s *Store) ArchivePrimary(ctx context.Context, w io.Writer) error {
	if s.External() {
		return s.ArchiveExternal(ctx, w)
	}
	if err := CheckMergeDatabase(ctx, s.DB); err != nil {
		return err
	}
	tables, err := archiveTables()
	if err != nil {
		return err
	}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	next := map[string]int64{}
	for _, t := range tables {
		if t.sequence == "" {
			continue
		}
		var n int64
		q := "SELECT coalesce(max(`" + t.sequence + "`),0) FROM `" + t.name + "`"
		if err = tx.QueryRowContext(ctx, q).Scan(&n); err != nil {
			return err
		}
		if t.name == "jobs" {
			var seq int64
			if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM sqlite_sequence WHERE name='jobs'").Scan(&seq); err != nil {
				return err
			}
			n = max(n, seq)
		}
		if n < 0 || n == math.MaxInt64 {
			return fmt.Errorf("表 %s 的编号超出范围", t.name)
		}
		next[t.name] = n + 1
	}
	return writeArchive(ctx, tx, false, w, tables, archiveHeader{"hopaxis-primary-v1", "sqlite", rand.Text(), ExternalArchiveSchema(), next})
}

// A target starts with no usable installation. Even a partial MySQL DDL commit
// or a controller opened in another data directory cannot serve the copied data.
type PrimaryTarget struct {
	external    *ExternalTarget
	local       *Store
	profile     PrimaryProfile
	restored    bool
	dir, digest string
	webDSN      string
}

func (t *PrimaryTarget) Close() error {
	if t.external != nil {
		return t.external.Close()
	}
	return t.local.Close()
}

func (t *PrimaryTarget) Restore(ctx context.Context, src io.Reader, validate func(DB) error, progress PrimaryProgress) error {
	if t.restored {
		return errors.New("此目标已接收过一次快照")
	}
	if t.external != nil {
		if err := t.external.restore(ctx, src, validate, true, progress); err != nil {
			return err
		}
		if err := withSession(ctx, t.external.db, func(c *sql.Conn) error {
			q, _ := bind("UPDATE hopaxis_runtime SET installation=?,version='pending' WHERE singleton=1 AND installation='' AND version=?", t.profile.Driver == "postgres")
			return updateOne(ctx, c, q, t.profile.ID, schemaSignature)
		}); err != nil {
			return err
		}
	} else {
		if _, err := restoreSQLite(ctx, t.local.DB, src, true, progress); err != nil {
			return err
		}
		if err := CheckMergeDatabase(ctx, t.local.DB); err != nil {
			return err
		}
		if err := validate(t.local); err != nil {
			return err
		}
		if err := Save(t.local, sqliteBindingKey, t.profile.ID); err != nil {
			return err
		}
		if err := checkpoint(ctx, t.local.DB); err != nil {
			return err
		}
	}
	t.restored = true
	return nil
}

func checkpoint(ctx context.Context, db *sql.DB) error {
	var busy, log, done int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &done); err != nil {
		return err
	}
	if busy != 0 || log != done {
		return errors.New("SQLite 仍有未完成的写入或读取，请稍后再试")
	}
	return nil
}

// RecoverPrimary is offline only. The caller holds the empty destination's
// controller.db.lock. Never link the new database before authentication, all
// row digests, sequence state, referential integrity and identity have passed.
func RecoverPrimary(ctx context.Context, dir, schema string, src io.Reader, validate func(DB) error) error {
	if schemaID(schema) != schemaSignature {
		return errSwitch
	}
	stage, err := os.MkdirTemp(dir, ".primary-recover-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	db, err := Open(stage, "next", schema)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err = restoreSQLite(ctx, db.DB, src, true, nil); err != nil {
		return err
	}
	if err = CheckMergeDatabase(ctx, db.DB); err != nil {
		return err
	}
	if err = validate(db); err != nil {
		return err
	}
	if err = checkpoint(ctx, db.DB); err != nil {
		return err
	}
	if err = db.Close(); err != nil {
		return err
	}
	path := filepath.Join(dir, "controller.db")
	for _, suffix := range []string{"-wal", "-shm", "-journal", ".switch", ".primary", ".external"} {
		if exists(path + suffix) {
			return errSwitch
		}
	}
	if err = os.Link(filepath.Join(stage, "next.db"), path); err != nil {
		return err
	}
	return syncDir(dir)
}
