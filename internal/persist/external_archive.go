package persist

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// The archive contains values only. All SQL identifiers and the restore order
// come from the embedded application schema, never a DSN or an archive. The
// logical columns in both schemas match; MySQL computes pending_node itself.
type archiveTable struct {
	name, sequence, order string
	columns, types        []string
}

var columnPattern = regexp.MustCompile(`^([a-z_]+) (TEXT|BYTEA|BIGINT)\b`)

func archiveTables() ([]archiveTable, error) {
	var tables []archiveTable
	for line := range strings.SplitSeq(postgresSchema, "\n") {
		create, ok := strings.CutPrefix(line, "CREATE TABLE ")
		if !ok {
			continue
		}
		name, body, _ := strings.Cut(create, " (")
		t := archiveTable{name: name}
		for field := range strings.SplitSeq(strings.TrimSuffix(body, ")"), ", ") {
			if cols, ok := strings.CutPrefix(field, "PRIMARY KEY("); ok {
				t.order = strings.TrimSuffix(cols, ")")
				continue
			}
			if strings.HasPrefix(field, "UNIQUE(") {
				continue
			}
			m := columnPattern.FindStringSubmatch(field)
			if m == nil {
				return nil, fmt.Errorf("未登记的快照列类型 %s.%s", name, field)
			}
			t.columns = append(t.columns, m[1])
			t.types = append(t.types, m[2])
			if strings.Contains(field, "PRIMARY KEY") {
				t.order = m[1]
			}
			if strings.Contains(field, "AS IDENTITY") {
				t.sequence = m[1]
			}
		}
		// Identity order also places sponsors before the accounts they refer.
		if t.sequence != "" {
			t.order = t.sequence
		}
		if t.order == "" {
			return nil, fmt.Errorf("快照表 %s 缺少稳定排序", name)
		}
		tables = append(tables, t)
	}
	return tables, nil
}

func (t archiveTable) query(pg bool, insert bool) string {
	quote := "`"
	if pg {
		quote = `"`
	}
	name := quote + t.name + quote
	cols := quote + strings.Join(t.columns, quote+","+quote) + quote
	if !insert {
		order := strings.Split(t.order, ",")
		for i, k := range order {
			order[i] = quote + k + quote
			if pg {
				for j, c := range t.columns {
					if c == k && t.types[j] == "TEXT" {
						order[i] += ` COLLATE "C"`
					}
				}
			}
		}
		return "SELECT " + cols + " FROM " + name + " ORDER BY " + strings.Join(order, ",")
	}
	q := "INSERT INTO " + name + " (" + cols + ")"
	if pg && t.sequence != "" {
		q += " OVERRIDING SYSTEM VALUE"
	}
	q, _ = bind(q+" VALUES ("+strings.Repeat("?,", len(t.columns)-1)+"?)", pg)
	return q
}

type archiveHeader struct {
	Format       string
	Driver       string
	Installation string
	Schema       string
	Next         map[string]int64
}

type archiveDigest struct {
	Table  string
	Rows   int64
	SHA256 string
}

func ExternalArchiveSchema() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(schemaSignature+"\n"+postgresSchema+"\n"+mysqlSchema)))
}

func (s *Store) binding() (string, string, error) {
	if !s.External() {
		return "", "", errors.New("未配置外部主库")
	}
	raw, err := os.ReadFile(strings.TrimSuffix(s.lock.Name(), ".lock") + ".external")
	if err != nil {
		return "", "", err
	}
	driver, id, _ := strings.Cut(strings.TrimSuffix(string(raw), "\n"), " ")
	if (driver != "mysql" && driver != "postgres") || !validInstallation.MatchString(id) {
		return "", "", errors.New("外部主库绑定信息无效")
	}
	return driver, id, nil
}

func (s *Store) ExternalDriver() (string, error) {
	driver, _, err := s.binding()
	return driver, err
}

// Hold database/sql's exclusive lease on the same session that acquired the
// controller's advisory lock. A second DSN connection could point elsewhere.
func withSession(ctx context.Context, db *sql.DB, fn func(*sql.Conn) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(raw any) error {
		s, ok := raw.(*session)
		if !ok {
			return errors.New("外部主库会话不可用")
		}
		return fn(s.conn)
	})
}

// RetireExternal is called only after the final encrypted file and receipt
// are durable. No controller, including an older build in a fresh directory,
// can claim the retired runtime as a valid installation.
func (s *Store) RetireExternal(ctx context.Context) error {
	driver, id, err := s.binding()
	if err != nil {
		return err
	}
	return withSession(ctx, s.DB, func(c *sql.Conn) error {
		query, _ := bind("UPDATE hopaxis_runtime SET version='retired' WHERE singleton=1 AND installation=? AND version=?", driver == "postgres")
		return updateOne(ctx, c, query, id, schemaSignature)
	})
}

func updateOne(ctx context.Context, c *sql.Conn, q string, args ...any) error {
	r, err := c.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return errors.New("外部主库安装标识或状态已变化")
	}
	return nil
}

// ArchiveExternal requires a drained application. Sequences and MySQL table
// counters are not transactional, so the writer must remain quiescent too.
func (s *Store) ArchiveExternal(ctx context.Context, w io.Writer) error {
	driver, id, err := s.binding()
	if err != nil {
		return err
	}
	return withSession(ctx, s.DB, func(c *sql.Conn) error { return archiveSession(ctx, c, driver, id, w) })
}
func archiveSession(ctx context.Context, c *sql.Conn, driver, id string, w io.Writer) error {
	pg := driver == "postgres"
	tables, err := archiveTables()
	if err != nil {
		return err
	}

	if !pg {
		if _, err := c.ExecContext(ctx, "SET SESSION information_schema_stats_expiry=0"); err != nil {
			return err
		}
	}
	tx, err := c.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version, installation string
	if err = tx.QueryRowContext(ctx, "SELECT installation,version FROM hopaxis_runtime WHERE singleton=1").Scan(&installation, &version); err != nil || installation != id || version != schemaSignature {
		return errors.New("外部主库版本或安装标识不符")
	}
	if err = checkArchiveColumns(ctx, tx, pg, tables); err != nil {
		return err
	}
	next, err := readCounters(ctx, tx, pg, tables)
	if err != nil {
		return err
	}
	return writeArchive(ctx, tx, pg, w, tables, archiveHeader{"hopaxis-external-v1", driver, id, ExternalArchiveSchema(), next})
}

func writeArchive(ctx context.Context, tx *sql.Tx, pg bool, w io.Writer, tables []archiveTable, header archiveHeader) error {
	enc := json.NewEncoder(w)
	if err := enc.Encode(header); err != nil {
		return err
	}
	for _, t := range tables {
		digest, err := t.read(ctx, tx, pg, w)
		if err != nil {
			return fmt.Errorf("导出主库表 %s: %w", t.name, err)
		}
		if err = enc.Encode(nil); err != nil {
			return err
		}
		if err = enc.Encode(digest); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// A dedicated primary must match the embedded layout. In particular, never
// silently discard an extra table or column introduced by a newer module.
func checkArchiveColumns(ctx context.Context, db executor, pg bool, tables []archiveTable) error {
	want := map[string]bool{"hopaxis_runtime.singleton": true, "hopaxis_runtime.installation": true, "hopaxis_runtime.version": true}
	for _, table := range tables {
		for _, col := range table.columns {
			want[table.name+"."+col] = true
		}
	}
	query := "SELECT table_name,column_name FROM information_schema.columns WHERE table_schema="
	if pg {
		query += "'public'"
	} else {
		query += "DATABASE()"
		want["maintenance.pending_node"] = true
		want["plugin_jobs.pending_node"] = true
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var table, col string
		if err = rows.Scan(&table, &col); err != nil {
			return err
		}
		key := table + "." + col
		if !want[key] {
			return errors.New("外部主库包含未登记的表或列，拒绝生成不完整备份")
		}
		delete(want, key)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(want) != 0 {
		return errors.New("外部主库表结构不完整")
	}
	return nil
}

func readCounters(ctx context.Context, db executor, pg bool, tables []archiveTable) (map[string]int64, error) {
	next := map[string]int64{}
	for _, t := range tables {
		if t.sequence == "" {
			continue
		}
		var n int64
		var err error
		if pg {
			err = db.QueryRowContext(ctx, "SELECT last_value + is_called::int FROM public."+t.name+"_"+t.sequence+"_seq").Scan(&n)
		} else {
			err = db.QueryRowContext(ctx, "SELECT auto_increment FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?", t.name).Scan(&n)
		}
		if err != nil || n < 1 {
			return nil, fmt.Errorf("无法读取 %s 编号生成器", t.name)
		}
		next[t.name] = n
	}
	return next, nil
}

// Scanning into []byte preserves NULL vs empty, arbitrary binary blobs and
// full-width int64s. Each record is framed independently for bounded memory.
func (t archiveTable) read(ctx context.Context, tx *sql.Tx, pg bool, w io.Writer) (archiveDigest, error) {
	digest := archiveDigest{Table: t.name}
	rows, err := tx.QueryContext(ctx, t.query(pg, false))
	if err != nil {
		return digest, err
	}
	defer rows.Close()
	hash := sha256.New()
	enc := json.NewEncoder(io.MultiWriter(hash, w))
	values := make([][]byte, len(t.columns))
	dest := make([]any, len(values))
	for i := range values {
		dest[i] = &values[i]
	}
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			return digest, err
		}
		if err = enc.Encode(values); err != nil {
			return digest, err
		}
		digest.Rows++
	}
	digest.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return digest, rows.Err()
}
