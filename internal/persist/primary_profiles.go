package persist

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
)

// Switch and restore operations accept a profile ID, never a path or DSN.
type PrimaryProfile struct {
	Driver string `json:"driver"`
	Name   string `json:"name"`
	ID     string `json:"installation,omitempty"`
}

var profileName = regexp.MustCompile(`^([a-zA-Z0-9_-]{1,48})\.(mysql|postgres)\.dsn$`)
var errProfile = errors.New("请检查 database-targets 私有目录、专用连接文件、权限与 TLS 验证设置")
var errSwitch = errors.New("主库切换记录或绑定异常，请保留现场，核对 controller.db.switch、主库与备份后重试")

func localProfile() PrimaryProfile { return PrimaryProfile{Driver: "sqlite", Name: "sqlite"} }

func privateDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0
}
func privateFile(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() == 0 || fi.Size() > 16384 {
		return nil, errProfile
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errProfile
	}
	return data, nil
}

func PrimaryProfiles(dir string) ([]PrimaryProfile, error) {
	list := []PrimaryProfile{localProfile()}
	base := filepath.Join(dir, "database-targets")
	if _, err := os.Lstat(base); errors.Is(err, os.ErrNotExist) {
		return list, nil
	}
	if !privateDir(base) {
		return list, errProfile
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return list, errProfile
	}
	for _, ent := range entries {
		if m := profileName.FindStringSubmatch(ent.Name()); m != nil {
			list = append(list, PrimaryProfile{Name: ent.Name(), Driver: m[2]})
		}
	}
	return list, nil
}

func readProfile(dir, name string) (PrimaryProfile, string, error) {
	if name == "sqlite" {
		return localProfile(), "", nil
	}
	m := profileName.FindStringSubmatch(name)
	base := filepath.Join(dir, "database-targets")
	if m == nil || !privateDir(base) {
		return PrimaryProfile{}, "", errProfile
	}
	data, err := privateFile(filepath.Join(base, name))
	if err != nil {
		return PrimaryProfile{}, "", err
	}
	dsn := strings.TrimRight(string(data), "\r\n")
	if !safePrimaryDSN(m[2], dsn) {
		return PrimaryProfile{}, "", errProfile
	}
	return PrimaryProfile{Driver: m[2], Name: name}, dsn, nil
}

func safePrimaryDSN(driver, dsn string) bool {
	if strings.ContainsAny(dsn, "\r\n\x00") {
		return false
	}
	if driver == "mysql" {
		cfg, err := mysql.ParseDSN(dsn)
		if err != nil || cfg.Net != "tcp" || cfg.User == "" || cfg.Passwd == "" || cfg.DBName == "" || cfg.MultiStatements || cfg.AllowAllFiles || cfg.AllowFallbackToPlaintext || cfg.AllowCleartextPasswords || len(cfg.Params) > 0 {
			return false
		}
		host, _, err := net.SplitHostPort(cfg.Addr)
		return err == nil && (cfg.TLSConfig == "true" || net.ParseIP(host).IsLoopback() && (cfg.TLSConfig == "" || cfg.TLSConfig == "false"))
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" || u.User.Username() == "" || strings.Trim(u.Path, "/") == "" || u.Fragment != "" {
		return false
	}
	if pass, _ := u.User.Password(); pass == "" {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for k, v := range q {
		if len(v) != 1 {
			return false
		}
		switch k {
		case "sslmode", "sslrootcert", "connect_timeout", "sslcert", "sslkey":
		default:
			return false
		}
	}
	return q.Get("sslmode") == "verify-full" || net.ParseIP(u.Hostname()).IsLoopback() && q.Get("sslmode") == "disable"
}

func profileDigest(p PrimaryProfile, dsn string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(p.Name+"\x00"+dsn)))
}

// Return only a safe category. Driver errors can contain an endpoint or user.
func targetConnectionError(err error) error {
	var my *mysql.MySQLError
	var pg *pq.Error
	switch {
	case errors.As(err, &my):
		switch my.Number {
		case 1044, 1045, 1049, 1142, 1227:
			return errors.New("目标主库认证、库名或授权失败")
		case 1040, 1203, 1226:
			return errors.New("目标主库连接已满，请释放连接或调整容量")
		}
	case errors.As(err, &pg):
		switch string(pg.Code.Class()) {
		case "28", "3D", "42":
			return errors.New("目标主库认证、库名或授权失败")
		case "53":
			return errors.New("目标主库连接或资源不足")
		}
	}
	return errors.New("无法连接目标主库，请检查地址、网络、TLS 证书和连接超时")
}

func CheckPrimary(ctx context.Context, dir, name, schema string, extra ...ConsolePrimary) (PrimaryProfile, string, error) {
	p, dsn, err := selectProfile(dir, name, extra)
	if err != nil {
		return p, "", err
	}
	if schemaID(schema) != schemaSignature {
		return p, "", errors.New("当前控制器表结构不支持主库迁移")
	}
	if p.Driver == "sqlite" {
		// A fresh private directory will be generated on approval.
		probe, err := os.MkdirTemp(dir, ".primary-test-")
		if err != nil {
			return p, "", errors.New("无法创建私有 SQLite 目录，请检查权限和磁盘空间")
		}
		defer os.RemoveAll(probe)
		store, err := Open(probe, "next", schema)
		if err != nil {
			return p, "", errors.New("SQLite 建表测试失败，请检查本机存储")
		}
		defer store.Close()
		if err = CheckMergeDatabase(ctx, store.DB); err != nil {
			return p, "", err
		}
	} else {
		db, err := sql.Open(p.Driver, dsn)
		if err != nil {
			return p, "", errProfile
		}
		defer db.Close()
		c, err := db.Conn(ctx)
		if err != nil {
			return p, "", targetConnectionError(err)
		}
		defer c.Close()
		if err = (&session{conn: c}).checkEmpty(ctx, p.Driver == "postgres"); err != nil {
			return p, "", err
		}
	}
	return p, profileDigest(p, dsn), nil
}

func OpenPrimaryTarget(ctx context.Context, dir, stage, name, digest, schema string, extra ...ConsolePrimary) (*PrimaryTarget, error) {
	p, dsn, err := selectProfile(dir, name, extra)
	if err != nil || digest != profileDigest(p, dsn) || schemaID(schema) != schemaSignature || !privateDir(stage) {
		return nil, errProfile
	}
	p.ID = rand.Text()
	t := &PrimaryTarget{profile: p, dir: stage, digest: digest}
	if consoleProfile.MatchString(name) {
		t.webDSN = dsn
	}
	if p.Driver == "sqlite" {
		path := filepath.Join(stage, "next.db")
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, errSwitch
		}
		if err = f.Close(); err == nil {
			t.local, err = Open(stage, "next", schema)
		}
	} else {
		t.external, err = openTarget(ctx, p.Driver, dsn)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}
