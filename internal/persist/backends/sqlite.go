package backends

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
	"modernc.org/sqlite"
)

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}

// Use SQLite's page-level backup API, not a file copy (which misses the WAL)
// or VACUUM (which may renumber implicit rowids used by controller queries).
func onlineBackup(ctx context.Context, source, target string) error {
	db, err := sql.Open("sqlite", fileURI(source)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Pin a single read view so committed writes cannot restart the copy.
	if _, err = conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	var n int
	if err = conn.QueryRowContext(ctx, "SELECT count(*) FROM kv WHERE k='auth'").Scan(&n); err != nil || n != 1 {
		return errors.New("源库缺少控制器身份")
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return conn.Raw(func(driverConn any) error {
		driver, ok := driverConn.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("SQLite 驱动不支持在线备份")
		}
		b, err := driver.NewBackup(fileURI(target))
		if err != nil {
			return err
		}
		for ctx.Err() == nil {
			more, stepErr := b.Step(256)
			if stepErr != nil || !more {
				return errors.Join(stepErr, b.Finish())
			}
		}
		return errors.Join(ctx.Err(), b.Finish())
	})
}

func checkSnapshot(ctx context.Context, path string) (int64, error) {
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=ro&immutable=1")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var result string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		return 0, errors.New("SQLite 快照完整性校验失败")
	}
	var rev int64
	err = db.QueryRowContext(ctx, "SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&rev)
	return rev, err
}

func capture(ctx context.Context, dir, password string, dst *os.File) (snapshot, error) {
	s := snapshot{CreatedMS: time.Now().UnixMilli()}
	source, err := filepath.Abs(filepath.Join(dir, "controller.db"))
	if err != nil {
		return s, err
	}
	tmp := filepath.Join(filepath.Dir(dst.Name()), "snapshot.db")
	if err = onlineBackup(ctx, source, tmp); err != nil {
		return s, err
	}
	defer os.Remove(tmp)
	if s.Revision, err = checkSnapshot(ctx, tmp); err != nil {
		return s, err
	}
	src, err := os.Open(tmp)
	if err != nil {
		return s, err
	}
	defer src.Close()
	recipient, err := age.NewScryptRecipient(password)
	if err != nil {
		return s, err
	}
	hash := sha256.New()
	w, err := age.Encrypt(io.MultiWriter(dst, hash), recipient)
	if err != nil {
		return s, err
	}
	if _, err = io.Copy(w, src); err != nil {
		return s, err
	}
	if err = w.Close(); err != nil {
		return s, err
	}
	s.ID = hex.EncodeToString(hash.Sum(nil))
	s.Bytes, err = dst.Seek(0, io.SeekCurrent)
	return s, err
}
