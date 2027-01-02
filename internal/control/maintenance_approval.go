package control

import (
	"database/sql"
	"net/http"
)

type lifecycleApproval struct {
	Confirm  bool   `json:"confirm"`
	Password string `json:"password"`
	OTP      string `json:"otp"`
}

// Keep passwords and one-time codes out of durable tasks and audit logs.
func (s *Server) approveLifecycle(r *http.Request, a lifecycleApproval, apply func(*sql.Tx) error, committed ...func()) error {
	return s.approveOperation(r, true, a, apply, committed...)
}
func (s *Server) approveRoutine(r *http.Request, a lifecycleApproval, apply func(*sql.Tx) error, committed ...func()) error {
	return s.approveOperation(r, false, a, apply, committed...)
}
func (s *Server) approveOperation(r *http.Request, sensitive bool, a lifecycleApproval, apply func(*sql.Tx) error, committed ...func()) error {
	if !s.primaryAdmin(r) || !a.Confirm {
		return problem(403, "请由主管理员确认本次操作")
	}
	session := browserHash(r, cookieName)
	reuse := sessionMode(r, a.Password, a.OTP)
	if !reuse {
		if !s.factorAttempt("lifecycle:" + session) {
			return problem(429, "验证过于频繁，请稍后重试")
		}
		if !s.sameAdminPassword(a.Password) {
			return problem(403, "管理密码错误")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkVerification(session, reuse && sensitive); err != nil {
		return err
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		if !reuse {
			if e := consumeAdminProof(tx, a.OTP); e != nil {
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
