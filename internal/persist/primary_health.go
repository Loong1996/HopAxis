package persist

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
	"golang.org/x/sys/unix"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type PrimaryHealth struct {
	Code   string `json:"code"`
	Advice string `json:"advice"`
}

func PrimaryIssue(err error) PrimaryHealth {
	ok := PrimaryHealth{"ok", "主库连接与身份核对正常"}
	access := PrimaryHealth{"access", "请检查专用账号、库名、建表与读写权限、数据目录和磁盘可写性"}
	capacity := PrimaryHealth{"capacity", "请检查连接上限、磁盘空间、事务积压和资源余量，降低负载后再试"}
	schema := PrimaryHealth{"schema", "请核对数据库版本、表结构、约束和触发器，使用匹配版本的专用库"}
	busy := PrimaryHealth{"writer", "已有控制器持有写锁，请先核对原写入端，禁止并行启动"}
	integrity := PrimaryHealth{"integrity", "请核对备份来源、摘要、目录版本、数据类型和控制器身份，保留原库及切换记录"}
	if err == nil {
		return ok
	}
	var my *mysql.MySQLError
	var pg *pq.Error
	var sq *sqlite.Error
	switch {
	case errors.Is(err, errProfile):
		return PrimaryHealth{"profile", errProfile.Error()}
	case errors.Is(err, errSwitch):
		return PrimaryHealth{"switch", errSwitch.Error()}
	case errors.Is(err, os.ErrPermission):
		return access
	case errors.Is(err, unix.ENOSPC):
		return capacity
	case errors.As(err, &my):
		switch my.Number {
		case 1044, 1045, 1049, 1142, 1143, 1227, 1419:
			return access
		case 1040, 1203, 1226, 1205, 1213, 1114:
			return capacity
		case 1146, 1054, 1064:
			return schema
		case 1062, 1452, 1406:
			return integrity
		}
	case errors.As(err, &pg):
		switch string(pg.Code.Class()) {
		case "28", "3D":
			return access
		case "42":
			if pg.Code == "42501" {
				return access
			}
			return schema
		case "53", "55", "57":
			return capacity
		case "22", "23":
			return integrity
		}
	case errors.As(err, &sq):
		switch sq.Code() & 255 {
		case sqlite3.SQLITE_AUTH, sqlite3.SQLITE_PERM, sqlite3.SQLITE_READONLY:
			return access
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED, sqlite3.SQLITE_FULL:
			return capacity
		case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_CONSTRAINT:
			return integrity
		}
	case errors.Is(err, context.DeadlineExceeded):
		return PrimaryHealth{"timeout", "请检查网络延迟、连接占用、长事务和资源负载"}
	}
	// Never return driver text, a DSN, identifiers or row values.
	msg := err.Error()
	switch {
	case strings.Contains(msg, "写锁"):
		return busy
	case strings.Contains(msg, "新空库"):
		return PrimaryHealth{"nonempty", "目标非空或不可核对，请准备无业务表的专用空库，系统不会覆盖原有数据"}
	case strings.Contains(msg, "认证、库名"), strings.Contains(msg, "权限"):
		return access
	case strings.Contains(msg, "连接已满"), strings.Contains(msg, "资源不足"):
		return capacity
	case strings.Contains(msg, "可写主库"), strings.Contains(msg, "结构"), strings.Contains(msg, "建表"):
		return schema
	case strings.Contains(msg, "恢复"), strings.Contains(msg, "备份"), strings.Contains(msg, "归档"), strings.Contains(msg, "校验"), strings.Contains(msg, "编号"):
		return integrity
	}
	return PrimaryHealth{"connection", "请检查直连地址、端口、TLS 信任和主库可用性，若写入会话中断，请隔离旧实例并核对最后一笔事务后重启"}
}

func (s *Store) verifySQLiteBinding(path string) error {
	b, err := readPrimary(path)
	var id string
	if err != nil || b.Target.Driver != "sqlite" || Load(s, sqliteBindingKey, &id) != nil || id != b.Target.ID {
		return errSwitch
	}
	return nil
}

// Check the actual leased writer, never a second connection or just a cached
// driver name. This also detects a removed marker while the service is live.
func (s *Store) VerifyPrimary(ctx context.Context) error {
	path := strings.TrimSuffix(s.lock.Name(), ".lock")
	if exists(path + ".switch") {
		return errSwitch
	}
	if !s.External() {
		if !exists(path) || exists(path+".external") {
			return errSwitch
		}
		if exists(path + ".primary") {
			if err := s.verifySQLiteBinding(path); err != nil {
				return err
			}
		}
		var ro int
		if err := s.QueryRowContext(ctx, "PRAGMA query_only").Scan(&ro); err != nil {
			return err
		}
		if ro != 0 {
			return os.ErrPermission
		}
		return nil
	}
	driver, id, err := s.binding()
	if err != nil {
		return errSwitch
	}
	if exists(path + ".primary") {
		b, e := readPrimary(path)
		if e != nil || b.Target.Driver != driver || b.Target.ID != id {
			return errSwitch
		}
		if _, _, e = boundProfile(filepath.Dir(path), b.Target, b.LocalSecret); e != nil {
			return errProfile
		}
	}
	return withSession(ctx, s.DB, func(c *sql.Conn) error {
		var actual, version string
		if err := c.QueryRowContext(ctx, "SELECT installation,version FROM hopaxis_runtime WHERE singleton=1").Scan(&actual, &version); err != nil {
			return err
		}
		if actual != id || version != schemaSignature {
			return errSwitch
		}
		var locked, writable bool
		q := "SELECT COALESCE(IS_USED_LOCK(CONCAT('hopaxis:',LEFT(SHA2(DATABASE(),256),48)))=CONNECTION_ID(),0), @@read_only=0"
		if driver == "postgres" {
			q = "SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype='advisory' AND classid=1213157441 AND objid=1481200385 AND objsubid=2 AND pid=pg_backend_pid() AND granted), NOT pg_is_in_recovery() AND NOT current_setting('transaction_read_only')::boolean"
		}
		if err := c.QueryRowContext(ctx, q).Scan(&locked, &writable); err != nil {
			return err
		}
		if !locked {
			return errSwitch
		}
		if !writable {
			return os.ErrPermission
		}
		return nil
	})
}

// Size uses the current writer session so no credentials are reopened and
// a DNS change cannot make us report another server's data.
func (s *Store) ExternalBytes(ctx context.Context) (int64, error) {
	driver, err := s.ExternalDriver()
	if err != nil {
		return 0, err
	}
	var n int64
	err = withSession(ctx, s.DB, func(conn *sql.Conn) error {
		if driver == "postgres" {
			return conn.QueryRowContext(ctx, "SELECT pg_database_size(current_database())").Scan(&n)
		}
		return conn.QueryRowContext(ctx, "SELECT COALESCE(SUM(data_length + index_length),0) FROM information_schema.tables WHERE table_schema=DATABASE()").Scan(&n)
	})
	return n, err
}
