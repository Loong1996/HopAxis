package control

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/crypto/bcrypt"
)

type lifecycleApproval struct {
	Confirm  bool   `json:"confirm"`
	Password string `json:"password"`
	OTP      string `json:"otp"`
}

// Keep passwords and one-time codes out of durable tasks and audit logs.
func (s *Server) approveLifecycle(r *http.Request, a lifecycleApproval, apply func(*sql.Tx) error, committed ...func()) error {
	if !s.primaryAdmin(r) || !a.Confirm {
		return problem(403, "请由主管理员确认本次操作")
	}
	session := browserHash(r, cookieName)
	if !s.factorAttempt("lifecycle:" + session) {
		return problem(429, "验证过于频繁，请稍后重试")
	}
	if len(a.Password) > 72 || bcrypt.CompareHashAndPassword(s.auth.PasswordHash, []byte(a.Password)) != nil {
		return problem(403, "管理密码错误")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.sessions[session]) {
		return problem(401, "请重新登录")
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		factor, e := readAdminFactor(tx)
		if e != nil {
			return e
		}
		if factor.Mode == "enabled" {
			if e = factor.consume(tx, a.OTP); e != nil {
				return e
			}
			if e = persist.Save(tx, adminFactorKey, factor); e != nil {
				return e
			}
		}
		return apply(tx)
	})
	if err == nil {
		for _, f := range committed {
			f()
		}
	}
	return err
}
