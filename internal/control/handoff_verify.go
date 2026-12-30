package control

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func VerifyReceivedSQLite(dir, pin string, rev int64, cert, key string) error {
	file, e := filepath.Abs(filepath.Join(dir, "controller.db"))
	if e != nil {
		return e
	}
	u := url.URL{Scheme: "file", Path: file}
	db, e := sql.Open("sqlite", u.String()+"?mode=ro&immutable=1")
	if e != nil {
		return e
	}
	defer db.Close()
	var a credentials
	if e = persist.Load(db, "auth", &a); e != nil {
		return e
	}
	cur, e := current(db)
	if e != nil || cur.Revision != rev {
		return errors.New("接管目录版本不符")
	}
	if cert != "" || key != "" {
		return VerifyHandoffTLS(pin, cert, key)
	}
	pair, e := a.Server.TLS()
	if e != nil || identity.Fingerprint(pair.Leaf) != pin {
		return errors.New("接管身份不符")
	}
	return nil
}
