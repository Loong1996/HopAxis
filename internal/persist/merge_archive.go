package persist

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// MergeArchive is valid only during Store.MergeWindow's backup callback.
// The sole database/sql connection is pinned from the read-only preflight
// through the target snapshot and the final application transaction. In
// particular no new external session is opened and no handoff is performed.
type MergeArchive struct {
	owner *Store
	conn  *sql.Conn
}

func (m MergeArchive) SQLite(ctx context.Context, path string) error {
	if m.owner.External() || path == "" {
		return errors.New("此数据库不支持本地快照")
	}
	_, e := m.conn.ExecContext(ctx, "VACUUM INTO ?", path)
	return e
}
func (m MergeArchive) External(ctx context.Context, w io.Writer) error {
	driver, id, e := m.owner.binding()
	if e != nil {
		return e
	}
	return m.conn.Raw(func(raw any) error {
		connection, ok := raw.(*session)
		if !ok {
			return errors.New("外部主库会话不可用")
		}
		return archiveSession(ctx, connection.conn, driver, id, w)
	})
}
func (s *Store) MergeWindow(ctx context.Context, check func(*sql.Tx) error, backup func(MergeArchive) error, run func(*sql.Tx) error) error {
	if s == nil || s.Stats().MaxOpenConnections != 1 || check == nil || backup == nil || run == nil {
		return errors.New("合并需要受保护的单写连接和完整目标备份")
	}
	owner, e := s.Conn(ctx)
	if e != nil {
		return e
	}
	defer owner.Close()
	checkTx, e := owner.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return e
	}
	err := check(checkTx)
	err = errors.Join(err, checkTx.Rollback())
	if err != nil {
		return err
	}
	if e = backup(MergeArchive{owner: s, conn: owner}); e != nil {
		return e
	}
	tx, e := owner.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var notices noticeSet
	if s.OnCommit != nil {
		transactions.Store(tx, &notices)
		defer transactions.Delete(tx)
	}
	if e = run(tx); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	// Release the lease before waking consumers of the committed state.
	owner.Close()
	for n := range notices {
		s.OnCommit(n.topic, n.key)
	}
	return nil
}

// ReadMergeArchive materializes a verified, value-only handoff archive into
// a fresh, private SQLite stage. Table names, columns, types and selection
// order are taken exclusively from the existing embedded schema. A source
// archive can never supply SQL or a connection string to this routine.
func ReadMergeArchive(ctx context.Context, db *sql.DB, src io.Reader) (string, error) {
	return restoreSQLite(ctx, db, src, false, nil)
}
func restoreSQLite(ctx context.Context, db *sql.DB, src io.Reader, portable bool, progress PrimaryProgress) (string, error) {
	dec := json.NewDecoder(src)
	dec.DisallowUnknownFields()
	var h archiveHeader
	if err := dec.Decode(&h); err != nil || !validPrimaryHeader(h, portable) || h.Schema != ExternalArchiveSchema() || !validInstallation.MatchString(h.Installation) {
		return "", errors.New("外部归档的版本、结构或安装标识不匹配")
	}
	tables, e := archiveTables()
	if e != nil {
		return "", e
	}
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	counters := 0
	for i, t := range tables {
		// SQLite supports the same quoted names and placeholders used by our
		// MySQL statement generator, including rowid for legacy SQLite tables.
		if e = t.restoreProgress(ctx, tx, false, dec, i, len(tables), progress, h.Next[t.name]); e != nil {
			return "", fmt.Errorf("归档表 %s 的列、行数或摘要无效", t.name)
		}
		if t.sequence != "" {
			counters++
			var maximum int64
			query := `SELECT coalesce(max("` + t.sequence + `"),0) FROM "` + t.name + `"`
			if e = tx.QueryRowContext(ctx, query).Scan(&maximum); e != nil || h.Next[t.name] <= maximum || h.Next[t.name] < 1 {
				return "", fmt.Errorf("归档表 %s 的编号生成器不匹配", t.name)
			}
		}
	}
	if len(h.Next) != counters || dec.Decode(new(any)) != io.EOF {
		return "", errors.New("外部归档未完整验证或含多余内容")
	}
	if portable {
		// jobs is the only AUTOINCREMENT table in the legacy SQLite schema.
		// Restore its high-water mark even if the last job was pruned.
		if _, e = tx.ExecContext(ctx, "DELETE FROM sqlite_sequence WHERE name='jobs'"); e != nil {
			return "", e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO sqlite_sequence(name,seq) VALUES('jobs',?)", h.Next["jobs"]-1); e != nil {
			return "", e
		}
	}
	if e = tx.Commit(); e != nil {
		return "", e
	}
	return h.Driver, nil
}

// CheckMergeDatabase accepts a controller backup, not an arbitrary SQLite
// program. Validate the embedded list of ordinary tables before reading
// rows. All access from the caller is through a mode=ro, immutable handle.
func CheckMergeDatabase(ctx context.Context, db *sql.DB) error {
	tables, e := archiveTables()
	if e != nil {
		return e
	}
	expected := map[string]archiveTable{}
	for _, t := range tables {
		expected[t.name] = t
	}
	rows, e := db.QueryContext(ctx, "SELECT type,name,coalesce(sql,'') FROM sqlite_master WHERE type IN ('table','view','trigger')")
	if e != nil {
		return e
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var kind, name, definition string
		if e = rows.Scan(&kind, &name, &definition); e != nil {
			return e
		}
		if kind == "trigger" && name == "plugin_revoke" || kind == "table" && name == "sqlite_sequence" {
			continue
		}
		if kind != "table" || expected[name].name == "" || seen[name] || !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(definition)), "CREATE TABLE ") {
			return errors.New("备份包含不支持的表、视图或触发器")
		}
		seen[name] = true
	}
	if e = rows.Err(); e != nil {
		return e
	}
	for _, t := range tables {
		if !seen[t.name] {
			return fmt.Errorf("备份缺少表 %s", t.name)
		}
		cols, e := db.QueryContext(ctx, `PRAGMA table_xinfo("`+t.name+`")`)
		if e != nil {
			return e
		}
		available := map[string]bool{}
		for cols.Next() {
			var seq, notnull, pk, hidden int
			var name, kind string
			var defaultValue sql.NullString
			if e = cols.Scan(&seq, &name, &kind, &notnull, &defaultValue, &pk, &hidden); e != nil {
				cols.Close()
				return e
			}
			if hidden != 0 || name == "rowid" {
				cols.Close()
				return fmt.Errorf("备份表 %s 含隐藏列或不支持的标识", t.name)
			}
			available[name] = true
		}
		if e = cols.Err(); e != nil {
			return e
		}
		for _, name := range t.columns {
			if name == "rowid" {
				continue
			}
			if !available[name] {
				return fmt.Errorf("备份表 %s 缺少字段 %s", t.name, name)
			}
			delete(available, name)
		}
		if len(available) != 0 {
			return fmt.Errorf("备份表 %s 有额外字段，请升级后重新检查", t.name)
		}
	}
	var check string
	if e = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check); e != nil || check != "ok" {
		return errors.New("备份完整性校验失败")
	}
	refs, e := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if e != nil {
		return e
	}
	defer refs.Close()
	if refs.Next() {
		return errors.New("备份包含失效的归属引用")
	}
	return refs.Err()
}
