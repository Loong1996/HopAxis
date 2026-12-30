package persist

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ExternalTarget holds the target writer lock from the preflight until the
// installation has been published. Its caller holds the local directory lock.
type ExternalTarget struct {
	db           *sql.DB
	driver       string
	installation string
}

func (t *ExternalTarget) Close() error { return t.db.Close() }

func ExternalTargetDriver() (string, error) {
	driver := os.Getenv("HOPAXIS_DB_DRIVER")
	if driver == "postgresql" {
		driver = "postgres"
	}
	if driver != "mysql" && driver != "postgres" || os.Getenv("HOPAXIS_DB_DSN_FILE") == "" {
		return "", errors.New("请指定目标空库的 HOPAXIS_DB_DRIVER 和 HOPAXIS_DB_DSN_FILE")
	}
	return driver, nil
}

func OpenExternalTarget(ctx context.Context, schema string) (*ExternalTarget, error) {
	if schemaID(schema) != schemaSignature {
		return nil, errors.New("当前控制器不支持外部主库结构")
	}
	driver, err := ExternalTargetDriver()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(os.Getenv("HOPAXIS_DB_DSN_FILE"))
	dsn := strings.TrimRight(string(b), "\r\n")
	if err != nil || dsn == "" {
		return nil, errors.New("无法读取目标主库 DSN")
	}
	return openTarget(ctx, driver, dsn)
}

func openTarget(ctx context.Context, driver, dsn string) (*ExternalTarget, error) {
	pg := driver == "postgres"
	queries, err := compileCatalog(pg)
	if err != nil {
		return nil, err
	}
	owner, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, errors.New("目标主库 DSN 无效")
	}
	owner.SetMaxOpenConns(1)
	owner.SetMaxIdleConns(0)
	conn, err := owner.Conn(ctx)
	if err != nil {
		owner.Close()
		return nil, targetConnectionError(err)
	}
	s := &session{owner: owner, conn: conn, executor: conn, queries: queries}
	if err = s.prepareTarget(ctx, pg); err != nil {
		s.Close()
		return nil, err
	}
	p := new(pinned)
	p.session.Store(s)
	db := sql.OpenDB(p)
	db.SetMaxOpenConns(1)
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		if unused := p.session.Swap(nil); unused != nil {
			unused.Close()
		}
		return nil, err
	}
	return &ExternalTarget{db: db, driver: driver}, nil
}

func (s *session) checkEmpty(ctx context.Context, pg bool) error {
	if err := s.acquire(ctx, pg); err != nil {
		return err
	}
	q := "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE()"
	if pg {
		q = "SELECT COUNT(*) FROM pg_class WHERE relnamespace='public'::regnamespace"
	} else if _, err := s.conn.ExecContext(ctx, "SET SESSION information_schema_stats_expiry=0"); err != nil {
		return err
	}
	var n int
	if err := s.conn.QueryRowContext(ctx, q).Scan(&n); err != nil || n != 0 {
		return errors.New("目标主库必须是独立的新空库，不能覆盖已有内容")
	}
	return nil
}

func (s *session) prepareTarget(ctx context.Context, pg bool) error {
	if err := s.checkEmpty(ctx, pg); err != nil {
		return err
	}
	schema := mysqlSchema
	if pg {
		schema = postgresSchema
	}
	// Validate DDL and permissions before requesting retirement. Blank installation
	// fails closed in initialize(), even for partially committed MySQL DDL.
	if err := s.bootstrap(ctx, schema, "", pg); err != nil {
		return err
	}
	tables, err := archiveTables()
	if err != nil {
		return err
	}
	if err = checkArchiveColumns(ctx, s.conn, pg, tables); err != nil {
		return err
	}
	if !pg {
		// MySQL requires ALTER privilege to restore the source high-water mark.
		if _, err = s.conn.ExecContext(ctx, "ALTER TABLE jobs AUTO_INCREMENT=1"); err != nil {
			return errors.New("请确认 MySQL 目标账号有 ALTER 权限，可以还原自增编号")
		}
	}
	return s.checkRuntime(ctx, pg)
}

var validInstallation = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (t *ExternalTarget) Restore(ctx context.Context, r io.Reader, validate func(DB) error) error {
	return t.restore(ctx, r, validate, false, nil)
}

func (t *ExternalTarget) restore(ctx context.Context, r io.Reader, validate func(DB) error, portable bool, progress PrimaryProgress) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var h archiveHeader
	if err := dec.Decode(&h); err != nil || !validPrimaryHeader(h, portable) || !portable && h.Driver != t.driver || h.Schema != ExternalArchiveSchema() || !validInstallation.MatchString(h.Installation) {
		return errors.New("主库备份格式、引擎、结构或安装标识不匹配")
	}
	tables, err := archiveTables()
	if err != nil {
		return err
	}
	pg := t.driver == "postgres"
	err = withSession(ctx, t.db, func(c *sql.Conn) error {
		// MySQL ALTER TABLE implicitly commits. Seed empty tables before DML.
		for _, table := range tables {
			if table.sequence == "" {
				continue
			}
			n := h.Next[table.name]
			if n < 1 {
				return errors.New("主库快照缺少编号生成器")
			}
			if pg {
				_, err = c.ExecContext(ctx, "SELECT setval(pg_get_serial_sequence($1,$2),$3,false)", "public."+table.name, table.sequence, n)
			} else {
				_, err = c.ExecContext(ctx, "ALTER TABLE `"+table.name+"` AUTO_INCREMENT="+strconv.FormatInt(n, 10))
			}
			if err != nil {
				return fmt.Errorf("恢复 %s 编号生成器失败: %w", table.name, err)
			}
		}
		tx, err := c.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for i, table := range tables {
			if err = table.restoreProgress(ctx, tx, pg, dec, i, len(tables), progress, h.Next[table.name]); err != nil {
				return fmt.Errorf("恢复表 %s: %w", table.name, err)
			}
		}
		// Read through the final authenticated age chunk before committing.
		if dec.Decode(new(any)) != io.EOF {
			return errors.New("主库快照不完整或存在多余内容")
		}
		next, err := readCounters(ctx, tx, pg, tables)
		if err != nil || !maps.Equal(next, h.Next) {
			return errors.New("恢复后的编号生成器不匹配")
		}
		return tx.Commit()
	})
	if err != nil {
		return err
	}
	if err = validate(t.db); err != nil {
		return err
	}
	t.installation = h.Installation
	return nil
}

func (t archiveTable) restoreProgress(ctx context.Context, tx *sql.Tx, pg bool, dec *json.Decoder, i, total int, progress PrimaryProgress, next int64) error {
	stmt, err := tx.PrepareContext(ctx, t.query(pg, true))
	if err != nil {
		return err
	}
	defer stmt.Close()
	values := make([]any, len(t.columns))
	for {
		var row [][]byte
		if err = dec.Decode(&row); err != nil {
			return err
		}
		if row == nil {
			break
		}
		if len(row) != len(values) {
			return errors.New("主库快照列数不符")
		}
		for i, b := range row {
			switch {
			case b == nil:
				values[i] = nil
			case t.types[i] == "BIGINT":
				var integer int64
				integer, err = strconv.ParseInt(string(b), 10, 64)
				if next > 0 && t.sequence == t.columns[i] && integer >= next {
					return errors.New("编号生成器低于实际记录")
				}
				values[i] = integer
				if err != nil {
					return errors.New("主库数值无效")
				}
			case t.types[i] == "BYTEA":
				values[i] = b
			default:
				values[i] = string(b)
			}
		}
		if _, err = stmt.ExecContext(ctx, values...); err != nil {
			return err
		}
	}
	var expected archiveDigest
	if err = dec.Decode(&expected); err != nil {
		return err
	}
	actual, err := t.read(ctx, tx, pg, io.Discard)
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("主库表回读行数或摘要不一致")
	}
	if progress != nil {
		progress(i+1, total, actual.Rows)
	}
	return nil
}

// Publish only after identity, catalog and all tables have been checked.
// The target directory is still locked while the binding is installed.
func (t *ExternalTarget) Publish(ctx context.Context, dir string) error {
	if t.installation == "" {
		return errors.New("主库恢复尚未验证完成")
	}
	path := filepath.Join(dir, "controller.db.external")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(t.driver + " " + t.installation + "\n")
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err = d.Sync(); err != nil {
		return err
	}
	return withSession(ctx, t.db, func(c *sql.Conn) error {
		q, _ := bind("UPDATE hopaxis_runtime SET installation=? WHERE singleton=1 AND installation='' AND version=?", t.driver == "postgres")
		return updateOne(ctx, c, q, t.installation, schemaSignature)
	})
}
