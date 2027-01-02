package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

func init() { register(module{Routes: (*Server).staffRoutes}) }

var staffRoles = map[string][]string{
	"observer": {"routes.read", "observe.read", "usage.read"},
	"auditor":  {"jobs.read", "audit.read"},
	"operator": {}, // No controller-wide read or write permissions.
}
var staffPermissions = []string{"routes.read", "observe.read", "usage.read", "jobs.read", "audit.read"}

func (s *Server) staffRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /staff/services", s.staffServiceChoices)
	s.adminRoute(mux, "POST /staff/me/operations/preview", func(r *http.Request) (any, error) { return s.staffOperation(r, false) })
	s.adminRoute(mux, "POST /staff/me/operations/apply", func(r *http.Request) (any, error) { return s.staffOperation(r, true) })
	s.adminRoute(mux, "GET /staff/me", func(r *http.Request) (any, error) {
		p := r.Context().Value(principalKey{}).(principal)
		if p.staff != nil {
			return struct {
				*staffProfile
				Superuser bool `json:"superuser"`
			}{p.staff, false}, nil
		}
		return map[string]any{"username": "admin", "role": "admin", "superuser": true, "permissions": []string{"*"}}, nil
	})
	s.adminRoute(mux, "GET /staff", func(r *http.Request) (any, error) {
		users, err := readStaff(s.db)
		if err != nil {
			return nil, err
		}
		items := make([]staffProfile, 0, len(users))
		for _, a := range users {
			items = append(items, a.Profile)
		}
		slices.SortFunc(items, func(a, b staffProfile) int { return strings.Compare(a.Username, b.Username) })
		return map[string]any{"accounts": items, "roles": staffRoles, "permissions": staffPermissions}, nil
	})
	s.adminRoute(mux, "POST /staff", func(r *http.Request) (any, error) { return s.changeStaff(r, "create") })
	for _, action := range []string{"grant", "disable", "enable", "revoke", "password", "mfa"} {
		s.adminRoute(mux, "POST /staff/{username}/"+action, func(r *http.Request) (any, error) { return s.changeStaff(r, action) })
	}
	s.adminRoute(mux, "POST /staff/me/password", func(r *http.Request) (any, error) { return s.changeStaff(r, "self_password") })
}

type staffGrant struct {
	Role        string                `json:"role"`
	Permissions []string              `json:"permissions"`
	Expires     *time.Time            `json:"expires_at"`
	Revision    *int64                `json:"revision"`
	Operations  []staffOperationGrant `json:"operations"`
}

func (g staffGrant) apply(tx *sql.Tx, a *staffAccount) error {
	p := &a.Profile
	if g.Expires != nil && !g.Expires.After(time.Now()) {
		return problem(422, "到期时间须在将来")
	}
	if g.Role == "custom" {
		if len(g.Permissions) > len(staffPermissions) {
			return problem(422, "权限过多")
		}
		for i, k := range g.Permissions {
			if !slices.Contains(staffPermissions, k) || slices.Contains(g.Permissions[:i], k) {
				return problem(422, "权限未知或重复")
			}
		}
		p.Permissions = append([]string{}, g.Permissions...)
	} else if perms, ok := staffRoles[g.Role]; ok && len(g.Permissions) == 0 {
		p.Permissions = slices.Clone(perms)
	} else {
		return problem(422, "请选择有效角色，只有自定义角色可指定权限")
	}
	p.Operations, a.Bindings = nil, nil
	if g.Role == "operator" {
		if err := g.bindOperations(tx, a); err != nil {
			return err
		}
	} else if g.Operations != nil || g.Revision != nil {
		return problem(422, "只有线路运维员可指定线路和动作")
	}
	p.Role = g.Role
	p.Expires = g.Expires
	return nil
}

func (s *Server) changeStaff(r *http.Request, action string) (any, error) {
	p := r.Context().Value(principalKey{}).(principal)
	if action != "self_password" && (p.scope != "admin" || p.staff != nil) {
		return nil, problem(403, "只有超级管理员可管理账号")
	}
	if action != "self_password" {
		if err := s.requireRecent(r); err != nil {
			return nil, err
		}
	}
	var version int64
	var grant staffGrant
	var password string
	var mfa *bool
	name := r.PathValue("username")
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, problem(401, "请重新登录")
	}
	session := browserHash(r, cookieName)
	switch action {
	case "create":
		var in struct {
			staffGrant
			Username string `json:"username"`
			Password string `json:"password"`
			MFA      *bool  `json:"mfa"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		name, password, grant, mfa = in.Username, in.Password, in.staffGrant, in.MFA
	case "grant":
		var in struct {
			staffGrant
			Version int64 `json:"version"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		version, grant = in.Version, in.staffGrant
	case "password":
		var in struct {
			Version  int64  `json:"version"`
			Password string `json:"password"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		version, password = in.Version, in.Password
	case "self_password":
		if p.staff == nil {
			return nil, problem(403, "超级管理员请通过本机命令改密")
		}
		var in struct {
			Current  string `json:"current_password"`
			Password string `json:"password"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		name, version, password = p.staff.Username, p.staff.Version, in.Password
		session = staffSessionKey(name, cookie.Value)
		if !s.factorAttempt("staff-password:" + name) {
			return nil, problem(429, "验证次数过多，请稍后重试")
		}
		users, err := readStaff(s.db)
		if err != nil {
			return nil, err
		}
		if len(in.Current) > 72 || bcrypt.CompareHashAndPassword(users[name].Hash, []byte(in.Current)) != nil {
			return nil, problem(403, "当前密码错误")
		}
	case "mfa":
		var in struct {
			Version int64 `json:"version"`
			MFA     *bool `json:"mfa"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.MFA == nil {
			return nil, problem(422, "请指定是否启用验证器")
		}
		version, mfa = in.Version, in.MFA
	default:
		var in struct {
			Version int64 `json:"version"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		version = in.Version
	}
	if !validStaffName(name) {
		return nil, problem(422, "账号须为 3 至 32 位小写字母、数字、下划线或短横线，字母开头且不得使用保留名")
	}
	var hash []byte
	if action == "create" || action == "password" || action == "self_password" {
		if len(password) < 12 || len(password) > 72 || strings.TrimSpace(password) == "" {
			return nil, problem(422, "密码须为 12 至 72 字节")
		}
		hash, err = bcrypt.GenerateFromPassword([]byte(password), 12)
		if err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result struct {
		Account staffProfile `json:"account"`
		Secret  string       `json:"secret,omitempty"`
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		users, err := readStaff(tx)
		if err != nil {
			return err
		}
		a, exists := users[name]
		now := time.Now()
		if !now.Before(s.sessions[session]) || (action == "self_password" && !a.active(name, now)) {
			return problem(401, "会话已撤销，请重新登录")
		}
		if action == "create" {
			if exists {
				return problem(409, "账号已存在")
			}
			if len(users) >= 256 {
				return problem(409, "子管理员数量已达上限")
			}
			a.Profile.Username = name
		} else {
			if !exists {
				return problem(404, "未找到子管理员")
			}
			if a.Profile.Version != version || version < 1 {
				return problem(409, "账号已变更，请刷新后重试")
			}
		}
		if a.Profile.Customer != "" && action == "mfa" && mfa != nil && !*mfa {
			return problem(403, "关联客户的管理员账号必须使用独立验证器")
		}
		if hash != nil {
			a.Hash = hash
		}
		if action == "create" || action == "grant" {
			if err := grant.apply(tx, &a); err != nil {
				return err
			}
		}
		if action == "create" || action == "mfa" {
			a.Profile.MFA = mfa == nil || *mfa
			a.Secret, a.LastStep = "", 0
			if a.Profile.MFA {
				key, err := totp.Generate(totp.GenerateOpts{Issuer: "HopAxis", AccountName: name})
				if err != nil {
					return err
				}
				a.Secret = key.Secret()
				result.Secret = a.Secret
			}
		}
		if action == "disable" || action == "enable" {
			a.Profile.Disabled = action == "disable"
		}
		a.Profile.Version++
		result.Account = a.Profile
		users[name] = a
		if err := persist.Save(tx, staffKey, users); err != nil {
			return err
		}
		detail := name
		if action == "create" || action == "grant" || action == "mfa" {
			detail = fmt.Sprintf("%s role=%s permissions=%s mfa=%t", name, a.Profile.Role, strings.Join(a.Profile.Permissions, ","), a.Profile.MFA)
			for _, g := range a.Profile.Operations {
				detail += " " + g.ServiceID + "=" + strings.Join(g.Actions, ",")
			}
			if a.Profile.Expires != nil {
				detail += " expires=" + a.Profile.Expires.UTC().Format(time.RFC3339)
			}
		}
		return audit(tx, p.actor, "staff_"+action, detail+staffSource(r))
	})
	if err != nil {
		return nil, err
	}
	// Invalidate all sessions before allowing the next authentication.
	s.revokeStaffSessions(name)
	return result, nil
}
