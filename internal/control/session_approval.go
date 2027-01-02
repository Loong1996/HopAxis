package control

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/crypto/bcrypt"
)

const approvalWindow = 10 * time.Minute

var errVerifyAdmin = problem(http.StatusPreconditionRequired, "请验证管理员身份，验证后 10 分钟内免重复验证")

// This header opts into the browser interaction, never into a privilege level.
// Old clients that send a proof must still have it checked, even when invalid.
func sessionMode(r *http.Request, password, code string) bool {
	return password == "" && code == "" && r.Header.Get("X-HopAxis-Approval") == "session"
}

// Protected by s.mu. A successful operation never refreshes this deadline.
func (s *Server) rememberVerification(id string) {
	if s.verified == nil {
		s.verified = make(map[string]time.Time)
	}
	for key := range s.verified {
		if _, ok := s.sessions[key]; !ok {
			delete(s.verified, key)
		}
	}
	s.verified[id] = time.Now().Add(approvalWindow)
}

func (s *Server) checkVerification(id string, sensitive bool) error {
	now := time.Now()
	if id == "" || !now.Before(s.sessions[id]) {
		return problem(401, "请重新登录")
	}
	if sensitive && !now.Before(s.verified[id]) {
		return errVerifyAdmin
	}
	return nil
}

func (s *Server) requireRecent(r *http.Request) error {
	if !s.primaryAdmin(r) {
		return problem(403, "仅限主管理员操作")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkVerification(browserHash(r, cookieName), true)
}

func (s *Server) sameAdminPassword(value string) bool {
	return len(value) <= 72 && bcrypt.CompareHashAndPassword(s.auth.PasswordHash, []byte(value)) == nil
}

func (s *Server) verifyAdmin(r *http.Request) (any, error) {
	var q struct {
		Password string `json:"password"`
		OTP      string `json:"otp"`
	}
	if err := decode(r, &q); err != nil {
		return nil, err
	}
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅限主管理员操作")
	}
	id := browserHash(r, cookieName)
	if !s.factorAttempt("admin:verify:"+id) || !s.factorAttempt("admin:verify") {
		return nil, problem(429, "验证过于频繁，请稍后重试")
	}
	if !s.sameAdminPassword(q.Password) {
		return nil, problem(403, "管理密码错误")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkVerification(id, false); err != nil {
		return nil, err
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		if err := consumeAdminProof(tx, q.OTP); err != nil {
			return err
		}
		return audit(tx, "admin", "admin_verify", "10m")
	}); err != nil {
		return nil, err
	}
	s.rememberVerification(id)
	return nil, nil
}

func consumeAdminProof(tx *sql.Tx, code string) error {
	f, err := readAdminFactor(tx)
	if err != nil || f.Mode != "enabled" {
		return err
	}
	if err = f.consume(tx, code); err != nil {
		return err
	}
	return persist.Save(tx, adminFactorKey, f)
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "POST /admin/verify", s.verifyAdmin)
		s.adminRoute(m, "GET /admin/verification", func(r *http.Request) (any, error) { return nil, s.requireRecent(r) })
	}})
}
