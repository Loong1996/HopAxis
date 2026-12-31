package persist

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

// ExternalController reports a requested or previously bound native primary.
// Treat inaccessible markers as bound so recovery commands always fail closed.
func ExternalController(dir string) bool {
	path := filepath.Join(dir, "controller.db")
	if exists(path + ".switch") {
		return true
	}
	if exists(path + ".primary") {
		b, err := readPrimary(path)
		return err != nil || b.Target.Driver != "sqlite" || !exists(path)
	}
	if os.Getenv("HOPAXIS_DB_DRIVER") != "" || os.Getenv("HOPAXIS_DB_DSN_FILE") != "" {
		return true
	}
	_, err := os.Lstat(filepath.Join(dir, "controller.db.external"))
	return !errors.Is(err, os.ErrNotExist)
}

var (
	ErrWriterBusy         = errors.New("外部主库已有控制器持有写锁")
	ErrPrimaryUnavailable = errors.New("连接外部主库失败，请核对 DSN、网络与认证")
)

func controllerDB(path, schema string, check ControllerCheck) (*sql.DB, error) {
	if exists(path + ".switch") {
		if check != nil {
			return nil, errors.New("主库切换待恢复，禁止自动接管")
		}
		if err := finishSwitch(path, schema); err != nil {
			return nil, fmt.Errorf("主库切换待恢复，拒绝启动其他写入端: %w", err)
		}
	}
	if exists(path + ".primary") {
		return managedDB(path, schema, check)
	}
	driver, file := os.Getenv("HOPAXIS_DB_DRIVER"), os.Getenv("HOPAXIS_DB_DSN_FILE")
	if driver == "" && file == "" {
		if _, err := os.Lstat(path + ".external"); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("此目录已绑定外部主库，请检查 HOPAXIS_DB_DRIVER 和 HOPAXIS_DB_DSN_FILE")
		}
		return nil, nil
	}
	if driver == "postgresql" {
		driver = "postgres"
	}
	if file == "" || (driver != "mysql" && driver != "postgres") {
		return nil, errors.New("外部主库须同时指定 HOPAXIS_DB_DRIVER=mysql 或 postgres 和 HOPAXIS_DB_DSN_FILE")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("外部主库需要独立目录，拒绝忽略本地 controller.db")
	}
	if schemaID(schema) != schemaSignature {
		return nil, errors.New("当前控制器表结构未通过外部主库兼容性校验，请升级数据库适配或使用 SQLite")
	}
	var b []byte
	var err error
	if check != nil {
		b, err = privateFile(file)
	} else {
		b, err = os.ReadFile(file)
	}
	if err != nil || strings.TrimRight(string(b), "\r\n") == "" {
		return nil, errors.New("无法读取外部主库 DSN 文件")
	}
	return openSession(path, driver, strings.TrimRight(string(b), "\r\n"), check)
}

func openSession(path, driver, dsn string, check ControllerCheck) (*sql.DB, error) {
	if check != nil && !safePrimaryDSN(driver, dsn) {
		return nil, errProfile
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pg := driver == "postgres"
	queries, err := compileCatalog(pg)
	if err != nil {
		return nil, err
	}
	owner, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, errors.New("外部主库 DSN 无效")
	}
	owner.SetMaxOpenConns(1)
	owner.SetMaxIdleConns(0)
	conn, err := owner.Conn(ctx)
	if err != nil {
		owner.Close()
		return nil, ErrPrimaryUnavailable
	}
	s := &session{owner: owner, conn: conn, executor: conn, queries: queries}
	if err = s.initialize(ctx, path+".external", pg, check); err != nil {
		s.Close()
		return nil, err
	}
	if err = s.orderIndex(ctx, pg); err != nil {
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
	return db, nil
}

func (s *session) acquire(ctx context.Context, pg bool) error {
	var ok bool
	if pg {
		if err := s.conn.QueryRowContext(ctx, `SELECT current_setting('server_version_num')::int >= 170000
			AND current_setting('server_encoding')='UTF8' AND NOT pg_is_in_recovery()`).Scan(&ok); err != nil || !ok {
			return errors.New("需要 PostgreSQL 17 及以上 UTF8 可写主库")
		}
		if _, err := s.conn.ExecContext(ctx, "SET search_path TO public"); err != nil {
			return err
		}
		// Advisory keys are scoped to the current database in PostgreSQL.
		if err := s.conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(1213157441, 1481200385)").Scan(&ok); err != nil {
			return err
		}
	} else {
		if err := s.conn.QueryRowContext(ctx, `SELECT VERSION() LIKE '8.4.%' AND DATABASE() IS NOT NULL
			AND @@autocommit=1 AND @@foreign_key_checks=1 AND @@unique_checks=1 AND @@read_only=0`).Scan(&ok); err != nil || !ok {
			return errors.New("需要 MySQL 8.4 可写主库及默认事务、外键和唯一约束检查")
		}
		for _, q := range []string{"SET NAMES utf8mb4 COLLATE utf8mb4_0900_bin", "SET SESSION sql_mode='STRICT_ALL_TABLES,NO_ENGINE_SUBSTITUTION,ERROR_FOR_DIVISION_BY_ZERO'"} {
			if _, err := s.conn.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		if err := s.conn.QueryRowContext(ctx, `SELECT GET_LOCK(CONCAT('hopaxis:',LEFT(SHA2(DATABASE(),256),48)),0)`).Scan(&ok); err != nil {
			return err
		}
	}
	if !ok {
		return ErrWriterBusy
	}
	return nil
}

func (s *session) initialize(ctx context.Context, marker string, pg bool, check ControllerCheck) error {
	b, err := os.ReadFile(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	bound := err == nil
	// A standby may read identity on a busy writer but must not reach
	// schema initialization, index creation or the application session.
	acquireErr := s.acquire(ctx, pg)
	if acquireErr != nil && (check == nil || !errors.Is(acquireErr, ErrWriterBusy)) {
		return acquireErr
	}
	schema, engine := mysqlSchema, "mysql"
	countSQL := "SELECT count(*) FROM information_schema.tables WHERE table_schema=DATABASE()"
	if pg {
		schema, engine = postgresSchema, "postgres"
		countSQL = "SELECT count(*) FROM information_schema.tables WHERE table_schema='public'"
	}
	var n int
	if err = s.conn.QueryRowContext(ctx, countSQL).Scan(&n); err != nil {
		return err
	}
	var id, version string
	if n == 0 {
		if check != nil {
			return errors.New("空库不能自动接管，请先单机初始化外部主库")
		}
		if bound {
			return errors.New("已绑定的外部主库为空，拒绝创建新身份")
		}
		id = rand.Text()
		if err = s.bootstrap(ctx, schema, id, pg); err != nil {
			return err
		}
	} else {
		err = s.conn.QueryRowContext(ctx, "SELECT installation,version FROM hopaxis_runtime WHERE singleton=1").Scan(&id, &version)
		if err != nil || version != schemaSignature || id == "" {
			return errors.New("外部主库非空且无匹配的 HopAxis 结构版本，拒绝写入，请核对数据库或使用专用空库")
		}
	}
	identity := engine + " " + id + "\n"
	if bound && string(b) != identity {
		return errors.New("此数据目录已绑定另一外部主库")
	}
	if check != nil {
		var auth []byte
		if !validInstallation.MatchString(id) || s.conn.QueryRowContext(ctx, "SELECT v FROM kv WHERE k='auth'").Scan(&auth) != nil || len(auth) == 0 {
			return errors.New("自动接管要求有效的主库身份记录")
		}
		if err = check(PrimaryProfile{Driver: engine, ID: id}, auth); err != nil {
			return err
		}
		if acquireErr != nil {
			return acquireErr
		}
	}
	if err = s.checkRuntime(ctx, pg); err != nil {
		return err
	}
	if !bound {
		f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(identity)
		return errors.Join(err, f.Sync(), f.Close())
	}
	return nil
}

// Use the startup checks on newly prepared targets before retiring a source.
func (s *session) checkRuntime(ctx context.Context, pg bool) error {
	var n int
	var err error
	if !pg {
		if err = s.conn.QueryRowContext(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND engine='InnoDB' AND table_collation='utf8mb4_0900_bin'").Scan(&n); err != nil || n != strings.Count(mysqlSchema, "CREATE TABLE ")+1 {
			return errors.New("MySQL 运行表不完整或未使用 InnoDB 与 utf8mb4_0900_bin")
		}
	}
	// A dump without triggers can otherwise appear usable while permitting a
	// revoked node's outstanding work to survive its removal.
	triggers := "SELECT count(*) FROM information_schema.triggers WHERE trigger_schema=DATABASE() AND event_object_table='nodes' AND trigger_name='plugin_revoke' AND event_manipulation='DELETE'"
	if pg {
		triggers = `SELECT count(*) FROM pg_trigger WHERE tgrelid='public.nodes'::regclass AND tgname='plugin_revoke' AND tgenabled IN ('O','A')`
	}
	if err = s.conn.QueryRowContext(ctx, triggers).Scan(&n); err != nil || n != 1 {
		return errors.New("外部主库缺少有效的节点撤销触发器，请检查还原结果与数据库权限")
	}
	// MySQL cannot PREPARE savepoint commands. Exercise the exact, fixed
	// sequence over a disposable transaction on the pinned connection.
	savepoints := []string{"SAVEPOINT commerce_item", "ROLLBACK TO SAVEPOINT commerce_item", "RELEASE SAVEPOINT commerce_item"}
	if !pg {
		tx, err := s.conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, q := range savepoints {
			stmt, err := s.queries.lookup(q, 0)
			if err == nil {
				_, err = tx.ExecContext(ctx, stmt.sql)
			}
			if err != nil {
				return errors.Join(err, tx.Rollback())
			}
		}
		if err := tx.Rollback(); err != nil {
			return err
		}
	}
	// Have the server validate every statement before any workers start.
	for _, stmt := range s.queries {
		if !pg && slices.Contains(savepoints, stmt.sql) {
			continue
		}
		p, err := s.conn.PrepareContext(ctx, stmt.sql)
		if err != nil {
			return fmt.Errorf("主库预检失败 %q: %w", stmt.sql, err)
		}
		if err = p.Close(); err != nil {
			return err
		}
	}
	return nil
}

// MySQL DDL commits implicitly. Write the version marker last so incomplete
// installations are refused on restart. PostgreSQL DDL runs in one transaction.
func (s *session) bootstrap(ctx context.Context, schema, id string, pg bool) error {
	var dest executor = s.conn
	var tx *sql.Tx
	table := "CREATE TABLE hopaxis_runtime(singleton INTEGER PRIMARY KEY, installation VARCHAR(64) NOT NULL, version VARCHAR(64) NOT NULL)"
	if pg {
		var err error
		tx, err = s.conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		dest = tx
	} else {
		table += " ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin"
	}
	for _, ddl := range strings.Split(schema, "\n") {
		if ddl == "" || strings.HasPrefix(ddl, "--") {
			continue
		}
		if _, err := dest.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("主库建表失败 %q: %w", ddl, err)
		}
	}
	if _, err := dest.ExecContext(ctx, table); err != nil {
		return err
	}
	q, _ := bind("INSERT INTO hopaxis_runtime VALUES(1,?,?)", pg)
	if _, err := dest.ExecContext(ctx, q, id, schemaSignature); err != nil {
		return err
	}
	if tx != nil {
		return tx.Commit()
	}
	return nil
}
