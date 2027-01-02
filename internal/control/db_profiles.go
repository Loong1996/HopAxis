package control

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func init() {
	registerSettings(settingsSpec{
		ID: "db-profiles", Group: "connections", Name: "主库备用连接", Limit: 16,
		Info:          "仅登记可测试的空目标，不会联网或切换。保存后在数据库与备份中明确测试连接，再审批主库迁移。运行中的连接不能直接删除或改写。",
		SecretBinding: []string{"name", "driver", "host", "port", "database", "user", "loopback_plain"},
		source: func(s *Server) bool {
			_, e := os.Lstat(filepath.Join(s.options.DataDir, "database-targets"))
			return e == nil
		},
		Fields: []settingField{
			field("name", "连接名称", "text!", "最多 48 位英文字母、数字、短横线或下划线。"),
			field("driver", "数据库引擎", "select:mysql|postgres!", ""),
			field("host", "数据库主机", "text!", "填写 DNS 名称或 IP 字面量，不含协议、路径、用户名或参数。"),
			field("port", "数据库端口", "number", "留空使用 MySQL 3306 或 PostgreSQL 5432。"),
			field("database", "数据库名", "text!", "须预先建立空库并授权目标用户建表。"),
			field("user", "数据库用户", "text!", "填写目标库的专用账号。"),
			field("password", "数据库密码", "secret!", "更改目标或账号后必须重新输入。密钥不会回显。"),
			field("loopback_plain", "允许本机回环明文连接", "check", "仅限数字回环 IP，其他主机强制验证 TLS 证书及主机名。"),
		},
		parse: func(rows []settingRow) (any, error) { return databaseProfiles(rows) }, check: checkDatabaseProfiles,
	})
}

func databaseProfiles(rows []settingRow) ([]persist.ConsolePrimary, error) {
	list := make([]persist.ConsolePrimary, 0, len(rows))
	used := map[string]bool{}
	for _, r := range rows {
		name := strings.ToLower(r["name"])
		if name == "hopaxis_managed" {
			return nil, problem(422, "请避开系统预留连接名称")
		}
		if used[name] {
			return nil, problem(422, "备用连接名称不能重复")
		}
		used[name] = true
		item, e := persist.NewConsolePrimary(r["name"], r["driver"], r["host"], r["port"], r["database"], r["user"], r["password"], r["loopback_plain"] == "1")
		if e != nil {
			return nil, problem(422, "请核对连接名称、TCP 主机、端口、库名、账号和密码。远端必须验证 TLS")
		}
		list = append(list, item)
	}
	return list, nil
}

func checkDatabaseProfiles(s *Server, _ *sql.Tx, old, next []settingRow) error {
	active, digest, e := persist.ActiveConsolePrimary(s.options.DataDir)
	if e != nil {
		return problem(409, "无法核实本机主库绑定，请先检查主库健康状态")
	}
	if active == "" {
		return nil
	}
	existed := false
	for _, r := range old {
		if "web:"+r["name"]+"."+r["driver"] == active {
			existed = true
		}
	}
	proposed, e := databaseProfiles(next)
	if e != nil {
		return e
	}
	for _, p := range proposed {
		if p.Profile().Name == active {
			if p.Digest() != digest {
				return problem(409, "运行中的主库连接不可直接改写，请先切到其他已核验的主库")
			}
			return nil
		}
	}
	if existed {
		return problem(409, "运行中的主库连接不可删除，请先切到其他已核验的主库")
	}
	return nil
}

func (s *Server) databaseProfiles() []persist.ConsolePrimary {
	profiles, _ := s.setting("db-profiles").parsed.([]persist.ConsolePrimary)
	if s.options.UpdateBridge != "" {
		profiles = append([]persist.ConsolePrimary(nil), profiles...)
		for _, driver := range []string{"mysql", "postgres"} {
			if conn, err := persist.ManagedPrimary(s.options.DataDir, driver, false); err == nil {
				profiles = append(profiles, conn)
			}
		}
	}
	return profiles
}
