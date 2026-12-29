package persist

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync/atomic"

	"github.com/go-sql-driver/mysql"
)

// One physical session owns the advisory lock, DDL and every business
// transaction. Losing that session must never cause an automatic reconnect,
// which could resume stale in-memory work after another controller took over.
type pinned struct{ session atomic.Pointer[session] }

func (p *pinned) Driver() driver.Driver            { return p }
func (p *pinned) Open(string) (driver.Conn, error) { return p.Connect(context.Background()) }
func (p *pinned) Connect(context.Context) (driver.Conn, error) {
	s := p.session.Swap(nil)
	if s == nil {
		return nil, errors.New("外部主库会话已中断，请确认原控制器已隔离后重启")
	}
	return s, nil
}

// Keep *sql.Tx as the common API across all modules. The inner database/sql
// connection handles native prepared statements and parameter encoding.
type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type session struct {
	owner *sql.DB
	conn  *sql.Conn
	executor
	queries catalog
}

func (s *session) Close() error {
	return errors.Join(s.conn.Close(), s.owner.Close())
}
func (s *session) Ping(ctx context.Context) error { return s.conn.PingContext(ctx) }
func (s *session) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("主库只支持已登记语句的直接调用")
}
func (s *session) Begin() (driver.Tx, error) {
	return s.BeginTx(context.Background(), driver.TxOptions{})
}
func (s *session) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := s.conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.IsolationLevel(opts.Isolation), ReadOnly: opts.ReadOnly})
	if err != nil {
		return nil, err
	}
	s.executor = tx
	return &sessionTx{tx, s}, nil
}

type sessionTx struct {
	tx *sql.Tx
	s  *session
}

func (t *sessionTx) Commit() error   { t.s.executor = t.s.conn; return t.tx.Commit() }
func (t *sessionTx) Rollback() error { t.s.executor = t.s.conn; return t.tx.Rollback() }

func arguments(args []driver.NamedValue) []any {
	out := make([]any, len(args))
	for i, v := range args {
		out[i] = v.Value
		// SQLite boolean columns have integer affinity on both native schemas.
		if flag, ok := v.Value.(bool); ok {
			out[i] = int64(0)
			if flag {
				out[i] = int64(1)
			}
		}
	}
	return out
}

type insertedJob int64

func (i insertedJob) LastInsertId() (int64, error) { return int64(i), nil }
func (insertedJob) RowsAffected() (int64, error)   { return 1, nil }

func (s *session) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	stmt, err := s.queries.lookup(q, len(args))
	if err != nil {
		return nil, err
	}
	values := arguments(args)
	if stmt.returning {
		var id insertedJob
		err = s.executor.QueryRowContext(ctx, stmt.sql, values...).Scan(&id)
		return id, err
	}
	result, err := s.executor.ExecContext(ctx, stmt.sql, values...)
	if err != nil && stmt.ignoreDuplicate {
		var conflict *mysql.MySQLError
		// Never use INSERT IGNORE: that also downgrades truncation and
		// foreign-key errors. Only an actual duplicate is idempotent.
		if errors.As(err, &conflict) && conflict.Number == 1062 {
			return driver.RowsAffected(0), nil
		}
	}
	return result, err
}

func (s *session) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	stmt, err := s.queries.lookup(q, len(args))
	if err != nil {
		return nil, err
	}
	rows, err := s.executor.QueryContext(ctx, stmt.sql, arguments(args)...)
	if err != nil {
		return nil, err
	}
	cols, err := rows.ColumnTypes()
	if err != nil {
		rows.Close()
		return nil, err
	}
	r := &sessionRows{rows: rows, cols: cols, names: make([]string, len(cols)), values: make([]any, len(cols)), ptrs: make([]any, len(cols))}
	for i, c := range cols {
		r.names[i] = c.Name()
		r.ptrs[i] = &r.values[i]
	}
	return r, nil
}

type sessionRows struct {
	rows         *sql.Rows
	cols         []*sql.ColumnType
	names        []string
	values, ptrs []any
}

func (r *sessionRows) Columns() []string { return r.names }
func (r *sessionRows) Close() error      { return r.rows.Close() }
func (r *sessionRows) Next(dst []driver.Value) error {
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return io.EOF
	}
	if err := r.rows.Scan(r.ptrs...); err != nil {
		return err
	}
	for i, v := range r.values {
		// commerceRows scans into interface{} and relies on SQLite's distinct
		// types for text, int64 counters, and opaque BLOBs.
		if b, ok := v.([]byte); ok {
			switch r.cols[i].DatabaseTypeName() {
			case "VARCHAR", "TEXT", "LONGTEXT", "CHAR", "MEDIUMTEXT", "TINYTEXT":
				v = string(b)
			case "BIGINT", "INT", "DECIMAL", "NUMERIC":
				n, err := strconv.ParseInt(string(b), 10, 64)
				if err != nil {
					return fmt.Errorf("主库数值超出范围: %w", err)
				}
				v = n
			}
		}
		dst[i] = v
	}
	return nil
}
