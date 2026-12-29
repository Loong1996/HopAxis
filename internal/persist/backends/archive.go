// Package backends stores encrypted, immutable controller snapshots in SQL.
// Runtime queries stay on the original SQLite single-writer connection.
package backends

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
)

// Part of the v1 format. Keep packets small and memory independent of DB size.
const blockSize = 256 << 10

type snapshot struct {
	ID        string `json:"id"` // hex SHA-256 of the entire age file
	CreatedMS int64  `json:"created_ms"`
	Revision  int64  `json:"revision"`
	Bytes     int64  `json:"bytes"`
}

var validID = regexp.MustCompile("^[0-9a-f]{64}$")

const (
	manifestDDL = `CREATE TABLE IF NOT EXISTS hopaxis_snapshots_v1 (
		snapshot_id VARCHAR(64) PRIMARY KEY, created_ms BIGINT NOT NULL,
		revision BIGINT NOT NULL, byte_count BIGINT NOT NULL)`
	blocksDDL = `CREATE TABLE IF NOT EXISTS hopaxis_blocks_v1 (
		snapshot_id VARCHAR(64) NOT NULL, block_no BIGINT NOT NULL, payload %s NOT NULL,
		PRIMARY KEY(snapshot_id,block_no),
		FOREIGN KEY(snapshot_id) REFERENCES hopaxis_snapshots_v1(snapshot_id) ON DELETE CASCADE)`
	selectManifest = "SELECT snapshot_id,created_ms,revision,byte_count FROM hopaxis_snapshots_v1"
)

// SQL fragments come exclusively from these two fixed dialects.
type dialect struct {
	driver, blob, tableOptions, id, manifestArgs, blockArgs string
}

var (
	mysql    = dialect{"mysql", "MEDIUMBLOB", " ENGINE=InnoDB", "?", "?,?,?,?", "?,?,?"}
	postgres = dialect{"postgres", "BYTEA", "", "$1", "$1,$2,$3,$4", "$1,$2,$3"}
)

type archive struct {
	*sql.DB
	dialect
}

func connect(ctx context.Context, backend, dsn string) (*archive, error) {
	var d dialect
	switch backend {
	case "mysql":
		d = mysql
	case "postgres", "postgresql":
		d = postgres
	default:
		return nil, errors.New("请指定 --backend mysql 或 postgres")
	}
	// Parse and authentication errors may include credentials.
	db, err := sql.Open(d.driver, dsn)
	if err != nil {
		return nil, errors.New("无法解析数据库连接配置")
	}
	db.SetMaxOpenConns(1)
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("无法连接 %s，请检查 DSN、网络、TLS 和账户权限", d.driver)
	}
	return &archive{db, d}, nil
}

func (a *archive) initialize(ctx context.Context) error {
	// MySQL DDL can implicitly commit. Never run it inside an upload.
	for _, ddl := range []string{manifestDDL, fmt.Sprintf(blocksDDL, a.blob)} {
		if _, err := a.ExecContext(ctx, ddl+a.tableOptions); err != nil {
			return fmt.Errorf("初始化快照表失败: %w", err)
		}
	}
	if a.driver == "mysql" {
		var n int
		err := a.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables
			WHERE table_schema=DATABASE() AND table_name IN ('hopaxis_snapshots_v1','hopaxis_blocks_v1')
			AND engine='InnoDB'`).Scan(&n)
		if err != nil || n != 2 {
			return errors.New("MySQL 快照表必须全部使用 InnoDB")
		}
	}
	return nil
}

func (a *archive) list(ctx context.Context, limit int) ([]snapshot, error) {
	rows, err := a.QueryContext(ctx, selectManifest+" ORDER BY created_ms DESC, snapshot_id DESC LIMIT "+a.id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []snapshot{}
	for rows.Next() {
		var s snapshot
		if err = rows.Scan(&s.ID, &s.CreatedMS, &s.Revision, &s.Bytes); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (a *archive) put(ctx context.Context, s snapshot, src io.Reader) error {
	if err := a.initialize(ctx); err != nil {
		return err
	}
	tx, err := a.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A repeated ID is an error. Existing snapshots are never modified.
	_, err = tx.ExecContext(ctx, "INSERT INTO hopaxis_snapshots_v1(snapshot_id,created_ms,revision,byte_count) VALUES("+a.manifestArgs+")", s.ID, s.CreatedMS, s.Revision, s.Bytes)
	if err != nil {
		return fmt.Errorf("写入快照目录失败: %w", err)
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO hopaxis_blocks_v1(snapshot_id,block_no,payload) VALUES("+a.blockArgs+")")
	if err != nil {
		return err
	}
	defer stmt.Close()
	buf := make([]byte, blockSize)
	for offset := int64(0); offset < s.Bytes; {
		block := buf[:min(blockSize, s.Bytes-offset)]
		if _, err = io.ReadFull(src, block); err != nil {
			return err
		}
		if _, err = stmt.ExecContext(ctx, s.ID, offset/blockSize, block); err != nil {
			return err
		}
		offset += int64(len(block))
	}
	// Catch silent truncation and unexpected schema conversions before commit.
	got, err := a.read(ctx, tx, s.ID, io.Discard)
	if err != nil {
		return err
	}
	if got != s {
		return errors.New("写入快照元数据不一致")
	}
	return tx.Commit()
}

func (a *archive) get(ctx context.Context, id string, dst io.Writer) (snapshot, error) {
	tx, err := a.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return snapshot{}, err
	}
	defer tx.Rollback()
	s, err := a.read(ctx, tx, id, dst)
	if err != nil {
		return snapshot{}, err
	}
	return s, tx.Commit()
}

func (a *archive) read(ctx context.Context, tx *sql.Tx, id string, dst io.Writer) (snapshot, error) {
	var s snapshot
	err := tx.QueryRowContext(ctx, selectManifest+" WHERE snapshot_id="+a.id, id).Scan(&s.ID, &s.CreatedMS, &s.Revision, &s.Bytes)
	if err != nil {
		return s, err
	}
	if s.ID != id || s.Bytes <= 0 || s.Revision < 0 || s.CreatedMS <= 0 {
		return s, errors.New("快照元数据无效")
	}
	rows, err := tx.QueryContext(ctx, "SELECT block_no,payload FROM hopaxis_blocks_v1 WHERE snapshot_id="+a.id+" ORDER BY block_no", id)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	h := sha256.New()
	w := io.MultiWriter(dst, h)
	remaining := s.Bytes
	for i := int64(0); rows.Next(); i++ {
		var number int64
		var block []byte
		if err = rows.Scan(&number, &block); err != nil {
			return s, err
		}
		if number != i || remaining == 0 || int64(len(block)) != min(blockSize, remaining) {
			return s, errors.New("快照分块缺失或长度异常")
		}
		if _, err = w.Write(block); err != nil {
			return s, err
		}
		remaining -= int64(len(block))
	}
	if err = rows.Err(); err != nil {
		return s, err
	}
	if remaining != 0 || hex.EncodeToString(h.Sum(nil)) != id {
		return s, errors.New("快照长度或 SHA-256 校验失败")
	}
	return s, nil
}
