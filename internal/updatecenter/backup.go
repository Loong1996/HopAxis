package updatecenter

import (
	"context"
	"database/sql"
	"errors"
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SQLiteBackup takes a consistent snapshot without stopping existing forwards.
// No filesystem path sent by a remote client is accepted. A rollback of an
// executable never overwrites the live database with a stale snapshot.
func SQLiteBackup(ctx context.Context, db *sql.DB, dir, role, id string) (string, error) {
	if !idFormat.MatchString(id) || (role != Controller && role != Node) {
		return "", ErrStale
	}
	base, err := filepath.Abs(filepath.Join(dir, "update-backups"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	if fi, e := os.Lstat(base); e != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return "", errors.New("更新备份目录须为 0700 私有目录")
	}
	f, err := os.CreateTemp(base, ".backup-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if err = f.Close(); err != nil {
		return "", err
	}
	name := role + "-" + id + ".db"
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", f.Name()); err != nil {
		return "", err
	}
	if err = verifyBackup(ctx, f.Name(), role); err != nil {
		return "", err
	}
	if err = os.Link(f.Name(), filepath.Join(base, name)); err != nil {
		return "", err
	}
	d, err := os.Open(base)
	if err != nil {
		return "", err
	}
	defer d.Close()
	if err = d.Sync(); err != nil {
		return "", err
	}
	pruneBackups(base, role, name)
	return name, nil
}
func verifyBackup(ctx context.Context, path, role string) error {
	u := url.URL{Scheme: "file", Path: path}
	copy, e := sql.Open("sqlite", u.String()+"?mode=ro&immutable=1")
	if e != nil {
		return e
	}
	defer copy.Close()
	var result string
	if e = copy.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); e != nil || result != "ok" {
		return errors.New("升级备份完整性校验失败")
	}
	key := "auth"
	if role == Node {
		key = "identity"
	}
	var size int
	if e = copy.QueryRowContext(ctx, "SELECT length(v) FROM kv WHERE k=?", key).Scan(&size); e != nil || size < 2 {
		return errors.New("升级备份缺少身份数据")
	}
	f, e := os.OpenFile(path, os.O_RDWR, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func pruneBackups(base, role, keep string) {
	files, err := os.ReadDir(base)
	if err != nil {
		return
	}
	type file struct {
		name string
		at   time.Time
	}
	var older []file
	for _, f := range files {
		n := f.Name()
		if n == keep || !strings.HasPrefix(n, role+"-") || !strings.HasSuffix(n, ".db") || !backupFormat.MatchString(n) {
			continue
		}
		if fi, e := f.Info(); e == nil && fi.Mode().IsRegular() {
			older = append(older, file{n, fi.ModTime()})
		}
	}
	sort.Slice(older, func(i, j int) bool { return older[i].at.After(older[j].at) })
	for _, f := range older[min(len(older), 4):] {
		_ = os.Remove(filepath.Join(base, f.name))
	}
}
