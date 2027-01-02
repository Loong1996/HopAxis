package control

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/crypto/bcrypt"
)

// ChangePassword is local-only. The same lock used by the live controller
// prevents changing a password behind a running authentication handler.
func ChangePassword(dir, password string) error {
	if len(password) < 12 || len(password) > 72 {
		return errors.New("管理员密码必须为 12 至 72 字节")
	}
	dir, err := installationDir(dir)
	if err != nil {
		return err
	}
	var ddl string
	if persist.ExternalController(dir) {
		marker, err := os.Lstat(filepath.Join(dir, "controller.db.external"))
		if err != nil || !marker.Mode().IsRegular() {
			return errors.New("修改外部主库密码须使用已绑定的原控制器数据目录和相同的主库环境变量")
		}
		ddl = schema + observeSchema + moduleSchema()
	} else if _, err := os.Stat(filepath.Join(dir, "controller.db")); err != nil {
		return err
	}
	db, e := persist.Open(dir, "controller", ddl)
	if e != nil {
		return e
	}
	defer db.Close()
	return db.Update(func(tx *sql.Tx) error {
		var c credentials
		if err := persist.Load(tx, "auth", &c); err != nil {
			return err
		}
		hash, e := bcrypt.GenerateFromPassword([]byte(password), 12)
		if e != nil {
			return e
		}
		c.PasswordHash = hash
		if e = resetRecovery(tx, c, password); e != nil {
			return e
		}
		if e = persist.Save(tx, "auth", c); e != nil {
			return e
		}
		return audit(tx, "local", "password", "admin")
	})
}
