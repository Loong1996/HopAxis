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
	if _, err := os.Stat(filepath.Join(dir, "controller.db")); err != nil {
		return err
	}
	db, e := persist.Open(dir, "controller", "")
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
		if e = persist.Save(tx, "auth", c); e != nil {
			return e
		}
		return audit(tx, "local", "password", "admin")
	})
}
