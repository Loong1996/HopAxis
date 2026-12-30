package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/bcrypt"
)

const staffKey = "staff/v1"

var staffName = regexp.MustCompile(`^[a-z][a-z0-9_-]{2,31}$`)

type staffProfile struct {
	Customer    string                `json:"customer,omitempty"`
	Username    string                `json:"username"`
	Role        string                `json:"role"`
	Permissions []string              `json:"permissions"`
	Operations  []staffOperationGrant `json:"operations,omitempty"`
	Disabled    bool                  `json:"disabled"`
	Expires     *time.Time            `json:"expires_at,omitempty"`
	MFA         bool                  `json:"mfa"`
	Version     int64                 `json:"version"`
}

// Only staffProfile is ever returned to a browser.
type staffAccount struct {
	CustomerGeneration string `json:",omitempty"`
	Profile            staffProfile
	Hash               []byte
	Secret             string
	LastStep           int64
	Bindings           map[string]string `json:",omitempty"`
}

func readStaff(db persist.DB) (map[string]staffAccount, error) {
	users := make(map[string]staffAccount)
	err := persist.Load(db, staffKey, &users)
	if errors.Is(err, sql.ErrNoRows) {
		return users, nil
	}
	if err == nil && users == nil {
		return nil, errors.New("管理员账户数据异常")
	}
	return users, err
}

func validStaffName(name string) bool {
	return staffName.MatchString(name) && name != "admin" && name != "system" && name != "root" && name != "me"
}
func (a staffAccount) active(name string, now time.Time) bool {
	u := a.Profile
	return validStaffName(name) && u.Username == name && u.Version > 0 && !u.Disabled &&
		(u.Expires == nil || now.Before(*u.Expires)) && u.MFA == (a.Secret != "") && a.LastStep >= 0 && len(a.Hash) > 0
}

// Re-enabling a customer must not reactivate old staff sessions. Only a new
// independent password and TOTP login can bind the new customer generation.
func (a staffAccount) customerGeneration(db persist.DB) (string, error) {
	if a.Profile.Customer == "" {
		return "", nil
	}
	if !a.Profile.MFA {
		return "", problem(403, "关联管理员必须启用验证器")
	}
	_, generation, err := portalSecurity(db, a.Profile.Customer)
	return generation, err
}

// Caller holds s.mu.
func (s *Server) revokeStaffSessions(name string) {
	for k := range s.sessions {
		if strings.HasPrefix(k, "staff:"+name+":") {
			delete(s.sessions, k)
		}
	}
}

type principalKey struct{}

func withPrincipal(r *http.Request, p principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), principalKey{}, p))
}

func (u *staffProfile) has(permission string) bool {
	return slices.Contains(u.Permissions, permission)
}

// Compare registered method + template, never a client-controlled URL or prefix.
// New handlers, including all management writes, are superuser-only by default.
func (s *Server) checkStaff(p principal, pattern string) error {
	var perm string
	switch pattern {
	case "GET /state", "POST /logout", "GET /staff/me", "POST /staff/me/password":
		return nil
	case "POST /staff/me/operations/preview", "POST /staff/me/operations/apply":
		if p.staff.Role == "operator" && len(p.staff.Operations) > 0 {
			return nil // The transaction checks the specific service and action.
		}
	case "GET /audit":
		perm = "audit.read"
	case "GET /jobs/{id}":
		perm = "jobs.read"
	case "GET /services/{id}/endpoints", "GET /nodes/{id}/ports":
		perm = "routes.read"
	case "GET /observe/history", "GET /observe/tests", "GET /observe/latency", "POST /management-traffic/live":
		perm = "observe.read"
	}
	if perm != "" && p.staff.has(perm) {
		if pattern == "GET /audit" {
			return audit(s.db, p.actor, "staff_read", pattern)
		}
		return nil
	}
	if err := audit(s.db, p.actor, "staff_denied", pattern); err != nil {
		return err
	}
	return problem(403, "当前管理员没有此项权限")
}

type staffStateResponse = struct {
	spec.State
	Staff    *staffProfile  `json:"staff"`
	Operator *staffOverview `json:"operator,omitempty"`
}

func (s *Server) staffState(u *staffProfile) (any, error) {
	full, err := s.projectState("", false, stateRead{skipUsage: !u.has("usage.read")})
	if err != nil {
		return nil, err
	}
	out := spec.State{Version: full.Version, Revision: full.Revision, DisabledPages: s.disabledPages()}
	if u.has("routes.read") {
		out.Catalog = full.Catalog
		out.Plan = full.Plan
		out.Plan.Changes = nil
		for i := range out.Plan.Listeners {
			out.Plan.Listeners[i].Tunnel = nil
			out.Plan.Listeners[i].RelayChain = nil
			out.Plan.Listeners[i].RelayPaths = nil
			out.Plan.Listeners[i].Alternatives = nil
		}
	}
	if u.has("observe.read") {
		out.Nodes = full.Nodes
		for i := range out.Nodes {
			if !u.has("usage.read") {
				out.Nodes[i].Limits = nil // carries per-service byte counters
			}
			if !u.has("routes.read") {
				// The monitor uses the catalog for its selector. Expose only
				// identifiers that are already present in node status.
				id := out.Nodes[i].ID
				out.Catalog.Nodes = append(out.Catalog.Nodes, spec.Node{ID: id, Name: id})
				out.Nodes[i].Exits = nil
			}
		}
	}
	if u.has("usage.read") {
		out.Usage = full.Usage
	}
	if u.has("jobs.read") {
		out.Jobs = full.Jobs
		out.History = full.History
	}
	var operator *staffOverview
	if u.Role == "operator" {
		operator, err = s.staffOverview(u, full)
		if err != nil {
			return nil, err
		}
	}
	if u.has("routes.read") && u.has("observe.read") && u.has("usage.read") {
		if out.EntryVisibility, err = readEntryVisibility(s.db); err != nil {
			return nil, err
		}
	}
	out.SitePages = s.siteMenu(u.Role)
	return staffStateResponse{out, u, operator}, nil
}

// Use a disjoint namespace in the existing in-memory session store. The digest
// binds the public routing hint (username) and the entire random credential.
func staffSessionKey(name, token string) string { return "staff:" + name + ":" + identity.Hash(token) }

// Caller holds s.mu. Live account checks also enforce absolute account expiry.
func (s *Server) staffPrincipal(token string) (principal, bool) {
	name, _, ok := strings.Cut(strings.TrimPrefix(token, "staff."), ".")
	if !ok || !validStaffName(name) || !time.Now().Before(s.sessions[staffSessionKey(name, token)]) {
		return principal{}, false
	}
	users, err := readStaff(s.db)
	a := users[name]
	if err != nil || !a.active(name, time.Now()) {
		return principal{}, false
	}
	if generation, e := a.customerGeneration(s.db); e != nil || generation != a.CustomerGeneration {
		return principal{}, false
	}
	return principal{actor: "staff:" + name, scope: "staff", staff: &a.Profile}, true
}

func (s *Server) staffLogin(w http.ResponseWriter, ip, name, password, otp string) error {
	denied := problem(401, "管理密码错误")
	if !validStaffName(name) || len(password) > 72 {
		return denied
	}
	users, err := readStaff(s.db)
	if err != nil {
		return err
	}
	candidate, exists := users[name]
	hash := candidate.Hash
	if !exists {
		hash = s.auth.PasswordHash
	}
	// Always do a password comparison, but never use the admin hash as proof.
	if bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil || !exists || !candidate.active(name, time.Now()) {
		if exists {
			if err := audit(s.db, "anonymous", "staff_login_failed", name+" "+ip); err != nil {
				return err
			}
		}
		return denied
	}
	if candidate.Profile.MFA && otp != "" && !s.factorAttempt("staff:"+name) {
		return problem(429, "验证次数过多，请稍后重试")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	own := 0
	for key, exp := range s.sessions {
		if !now.Before(exp) {
			delete(s.sessions, key)
		} else if strings.HasPrefix(key, "staff:"+name+":") {
			own++
		}
	}
	// Keep capacity for admin even if several staff accounts hit their limit.
	if own >= 8 || len(s.sessions) >= 504 {
		return problem(429, "会话过多，请稍后重试")
	}
	expires := now.Add(12 * time.Hour)
	if until := candidate.Profile.Expires; until != nil && until.Before(expires) {
		expires = *until
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		current, err := readStaff(tx)
		if err != nil {
			return err
		}
		a := current[name]
		// Password hashing ran outside the lock. Reject concurrent credential changes.
		generation, e := a.customerGeneration(tx)
		if e != nil || !a.active(name, time.Now()) || a.Profile.Version != candidate.Profile.Version || !identity.Matches(string(a.Hash), string(candidate.Hash)) {
			return denied
		}
		if a.Profile.MFA {
			code := strings.TrimSpace(otp)
			if code == "" {
				return problem(428, "请输入管理员验证器的 6 位动态码")
			}
			step := matchedStep(a.Secret, code, time.Now())
			if step <= a.LastStep {
				return problem(403, "动态码无效或已使用，请等待刷新")
			}
			a.LastStep = step
			if generation != a.CustomerGeneration {
				s.revokeStaffSessions(name)
				a.CustomerGeneration = generation
			}
			current[name] = a
			if err := persist.Save(tx, staffKey, current); err != nil {
				return err
			}
		}
		return audit(tx, "staff:"+name, "login", ip)
	})
	if err != nil {
		var f *fail
		if errors.As(err, &f) && f.code == 403 {
			if e := audit(s.db, "anonymous", "staff_otp_failed", name+" "+ip); e != nil {
				return e
			}
		}
		return err
	}
	token := "staff." + name + "." + identity.Random() + identity.Random()
	s.sessions[staffSessionKey(name, token)] = expires
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: max(1, int(time.Until(expires).Seconds()))})
	return nil
}
