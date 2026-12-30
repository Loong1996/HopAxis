package control

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/pquerna/otp/totp"
)

func matchedStep(secret, code string, now time.Time) int64 {
	if len(code) != 6 {
		return -1
	}
	step := now.Unix() / 30
	for _, counter := range []int64{step, step - 1, step + 1} {
		expected, e := totp.GenerateCode(secret, time.Unix(counter*30, 0))
		if e == nil && identity.Matches(code, expected) {
			return counter
		}
	}
	return -1
}

// Compare against the last accepted time step using a guarded UPDATE.
// Session issuance and consumption of a one-time proof either both commit
// or neither does, including during concurrent login attempts.
func requireFactor(tx *sql.Tx, id, code string) error {
	var secret, recovery string
	var previous int64
	e := tx.QueryRow("SELECT secret,recovery,last_step FROM portal_totp WHERE account=?", id).Scan(&secret, &recovery, &previous)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	rejected := problem(403, "请输入新的 6 位动态码或未使用的恢复码。")
	var row sql.Result
	code = strings.TrimSpace(code)
	if step := matchedStep(secret, code, time.Now()); step > previous {
		row, e = tx.Exec("UPDATE portal_totp SET last_step=? WHERE account=? AND last_step<?", step, id, step)
	} else if len(code) >= 24 {
		hashes := strings.Fields(recovery)
		match := -1
		for i, v := range hashes {
			if identity.Matches(v, identity.Hash(code)) {
				match = i
			}
		}
		if match < 0 {
			return rejected
		}
		remaining := strings.Join(append(hashes[:match], hashes[match+1:]...), " ")
		row, e = tx.Exec("UPDATE portal_totp SET recovery=? WHERE account=? AND recovery=?", remaining, id, recovery)
		if e == nil {
			e = audit(tx, "portal:"+id, "recovery_used", id)
		}
	} else {
		return rejected
	}
	if e != nil {
		return e
	}
	if n, _ := row.RowsAffected(); n != 1 {
		return rejected
	}
	return nil
}

func (l *loginServices) manage(s *Server, r *http.Request, req loginRequest, action string) (any, error) {
	user, hash, e := s.reauthenticate(r, req.Password)
	if e != nil {
		return nil, e
	}
	session := browserHash(r, commerceCookie)
	if action == "setup" {
		var count int
		if e = s.db.QueryRow("SELECT count(*) FROM portal_totp WHERE account=?", user).Scan(&count); e != nil {
			return nil, e
		}
		if count > 0 {
			return nil, problem(409, "两步验证已启用")
		}
		key, e := totp.Generate(totp.GenerateOpts{Issuer: "HopAxis", AccountName: user})
		if e != nil {
			return nil, e
		}
		if !l.setup.put(session, externalFlow{Account: user, Nonce: key.Secret(), Expires: time.Now().Add(5 * time.Minute)}) {
			return nil, problem(429, "请稍后重试")
		}
		return map[string]string{"secret": key.Secret()}, nil
	}
	var response any
	err := s.db.Update(func(tx *sql.Tx) error {
		if e := checkAccount(tx, r, user, hash); e != nil {
			return e
		}
		if action == "enable" {
			setup, ok := l.setup.take(session, false)
			if !ok || setup.Account != user {
				return problem(403, "验证已过期，请重新开始")
			}
			step := matchedStep(setup.Nonce, req.Code, time.Now())
			if step < 0 {
				return problem(403, "动态码无效")
			}
			codes, hashes := make([]string, 8), make([]string, 8)
			for i := range codes {
				codes[i] = identity.Random()
				hashes[i] = identity.Hash(codes[i])
			}
			row, e := tx.Exec("INSERT INTO portal_totp(account,secret,recovery,last_step) VALUES(?,?,?,?) ON CONFLICT DO NOTHING", user, setup.Nonce, strings.Join(hashes, " "), step)
			if e != nil {
				return e
			}
			if n, _ := row.RowsAffected(); n != 1 {
				return problem(409, "两步验证已启用")
			}
			response = map[string]any{"recovery": codes}
		} else {
			if e := requireFactor(tx, user, req.Code); e != nil {
				return e
			}
			switch action {
			case "disable":
				if _, e := tx.Exec("DELETE FROM portal_totp WHERE account=?", user); e != nil {
					return e
				}
			case "unlink":
				if req.Provider != "google" && req.Provider != "telegram" {
					return problem(400, "登录方式无效")
				}
				if _, e := tx.Exec("DELETE FROM external_links WHERE account=? AND provider=?", user, req.Provider); e != nil {
					return e
				}
			default:
				return problem(400, "操作无效")
			}
		}
		if _, e := tx.Exec("DELETE FROM commerce_sessions WHERE account=? AND digest<>?", user, session); e != nil {
			return e
		}
		if e := bumpSecurity(tx, user); e != nil {
			return e
		}
		return audit(tx, "portal:"+user, "federation_"+action, req.Provider)
	})
	if err == nil {
		l.setup.take(session, true)
	}
	return response, err
}
