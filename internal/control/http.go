package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"filippo.io/age"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dashboard"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/bcrypt"
)

type attempt struct {
	Count int
	Until time.Time
}
type principal struct {
	actor, scope string
	staff        *staffProfile
}

const cookieName = "__Host-hopaxis"

func decode(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return problem(400, "无效的 JSON 请求或字段")
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return problem(400, "只能发送一条请求")
	}
	return nil
}
func write(w http.ResponseWriter, data any, err error) {
	writeResponse(context.Background(), w, data, err)
}
func writeResponse(ctx context.Context, w http.ResponseWriter, data any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		var f *fail
		switch {
		case errors.As(err, &f):
		case errors.Is(err, sql.ErrNoRows):
			f = &fail{404, "未找到对应记录"}
		default:
			log.Printf("control: %v", err)
			f = &fail{500, "操作失败，请查看控制器日志"}
		}
		if errors.Is(err, errVerifyAdmin) {
			w.Header().Set("X-HopAxis-Verify", "required")
		}
		w.WriteHeader(f.code)
		data = map[string]string{"error": f.msg}
	}
	if data == nil {
		data = map[string]bool{"ok": true}
	}
	if writeLargeState(ctx, w, data) {
		return
	}
	_ = json.NewEncoder(w).Encode(data)
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		OTP      string `json:"otp"`
	}
	if e := decode(r, &req); e != nil {
		return e
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	staff := req.Username != "" && req.Username != "admin"
	bucket := ip
	if staff {
		bucket = "staff-login/" + ip
	}
	s.mu.Lock()
	now := time.Now()
	limit := s.attempts[bucket]
	if now.After(limit.Until) {
		limit = attempt{Until: now.Add(time.Minute)}
	}
	if limit.Count >= 8 {
		s.mu.Unlock()
		return problem(429, "登录过于频繁，请稍后重试")
	}
	for k, a := range s.attempts {
		if now.After(a.Until) {
			delete(s.attempts, k)
		}
	}
	limit.Count++
	s.attempts[bucket] = limit
	s.mu.Unlock()
	if staff {
		err := s.staffLogin(w, ip, req.Username, req.Password, req.OTP)
		if err == nil {
			// A valid subaccount must not clear another user's failed attempts.
			s.mu.Lock()
			if a := s.attempts[bucket]; a.Until == limit.Until && a.Count > 0 {
				a.Count--
				s.attempts[bucket] = a
			}
			s.mu.Unlock()
		}
		return err
	}
	if len(req.Password) > 72 || bcrypt.CompareHashAndPassword(s.auth.PasswordHash, []byte(req.Password)) != nil {
		return problem(401, "管理密码错误")
	}
	if req.OTP != "" && !s.factorAttempt("admin:login") {
		return problem(429, "验证次数过多，请稍后重试")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now = time.Now()
	for k, exp := range s.sessions {
		if now.After(exp) {
			delete(s.sessions, k)
		}
	}
	if len(s.sessions) >= 512 {
		return problem(429, "会话过多，请稍后重试")
	}
	if err := s.confirmAdminLogin(ip, req.OTP, req.Password); err != nil {
		return err
	}
	delete(s.attempts, ip)
	token := identity.Random() + identity.Random()
	s.sessions[identity.Hash(token)] = now.Add(12 * time.Hour)
	s.rememberVerification(identity.Hash(token))
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: 43200})
	return nil
}
func (s *Server) authenticate(r *http.Request) (principal, bool) {
	if v := r.Header.Get("Authorization"); v != "" {
		t, ok := strings.CutPrefix(v, "Bearer ")
		if !ok || t == "" {
			return principal{}, false
		}
		k, e := read[spec.APIKey](s.db, "SELECT body FROM api_keys WHERE digest=?", identity.Hash(t))
		return principal{actor: "key:" + k.ID, scope: k.Scope}, e == nil && (k.Scope == "read" || k.Scope == "write")
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return principal{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasPrefix(c.Value, "staff.") {
		return s.staffPrincipal(c.Value)
	}
	return principal{actor: "admin", scope: "admin"}, time.Now().Before(s.sessions[identity.Hash(c.Value)])
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	apps := s.mountApps(mux)
	shell := s.withMetrics(dashboard.Handler())
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.withHome(w, r, shell) })
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { write(w, nil, problem(404, "未知接口")) })
	for _, path := range []string{"POST /login", "POST /logout", "GET /state", "GET /backup", "POST /backup/encrypted", "GET /audit", "GET /jobs/{id}", "GET /services/{id}/endpoints", "POST /plans", "POST /plans/{id}/apply", "POST /history/{id}/preview", "POST /jobs/{id}/cancel", "POST /nodes/{id}/enroll", "POST /nodes/{id}/revoke", "POST /keys", "DELETE /keys/{id}", "POST /node/enroll", "POST /node/exchange", "POST /node/renew"} {
		method, endpoint, _ := strings.Cut(path, " ")
		mux.HandleFunc(method+" /api/v2"+endpoint, func(w http.ResponseWriter, r *http.Request) {
			if method == "POST" && r.ContentLength != 0 {
				typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if typ != "application/json" {
					write(w, nil, problem(415, "请求须使用 application/json"))
					return
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
			if strings.HasPrefix(endpoint, "/node/") {
				v, e := s.nodeAPI(r, endpoint)
				write(w, v, e)
				return
			}
			if endpoint == "/login" {
				write(w, nil, s.login(w, r))
				return
			}
			p, ok := s.authenticate(r)
			if !ok {
				write(w, nil, problem(401, "请重新登录"))
				return
			}
			if p.staff != nil {
				if err := s.checkStaff(p, path); err != nil {
					write(w, nil, err)
					return
				}
			} else if p.scope != "admin" {
				switch endpoint {
				case "/state", "/jobs/{id}", "/services/{id}/endpoints":
				case "/plans", "/plans/{id}/apply", "/history/{id}/preview", "/jobs/{id}/cancel":
					if p.scope != "write" {
						write(w, nil, problem(403, "仅有读取权限"))
						return
					}
				default:
					write(w, nil, problem(403, "需要管理员权限"))
					return
				}
			}
			if (method == "POST" || method == "DELETE") && r.ContentLength != 0 && endpoint != "/plans" && endpoint != "/keys" && endpoint != "/backup/encrypted" {
				var empty *struct{}
				if e := decode(r, &empty); e != nil || empty == nil {
					write(w, nil, problem(400, "该请求只接受空对象"))
					return
				}
			}
			if p.staff == nil && (endpoint == "/backup" || endpoint == "/backup/encrypted" || endpoint == "/keys" || endpoint == "/keys/{id}" || endpoint == "/nodes/{id}/revoke") {
				if err := s.requireRecent(r); err != nil {
					write(w, nil, err)
					return
				}
			}
			if endpoint == "/backup" || endpoint == "/backup/encrypted" {
				if e := s.backup(w, r); e != nil {
					write(w, nil, e)
				}
				return
			}
			if endpoint == "/logout" {
				c, _ := r.Cookie(cookieName)
				s.mu.Lock()
				if p.staff != nil {
					delete(s.sessions, staffSessionKey(p.staff.Username, c.Value))
				} else {
					delete(s.sessions, identity.Hash(c.Value))
					delete(s.verified, identity.Hash(c.Value))
					s.stopRecovery("logout")
				}
				s.mu.Unlock()
				http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Secure: true, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
				if p.staff != nil {
					write(w, nil, audit(s.db, p.actor, "logout", p.staff.Username))
					return
				}
				write(w, nil, nil)
				return
			}
			v, e := s.adminAPI(r, p, endpoint)
			if e == nil && endpoint == "/state" {
				s.themeStateHeader(w, p)
				if p.scope == "admin" && p.staff == nil {
					if state := s.updates.indicator.Load(); state != nil {
						w.Header().Set("X-HopAxis-Release", *state)
					}
					if r.TLS != nil && s.panelSession(r) != nil {
						w.Header().Set("X-HopAxis-Setup", "v1")
						if s.startup.Required || s.offerReuse() {
							w.Header().Set("X-HopAxis-Setup-Required", "1")
						}
						if s.startup.Zone != "" {
							w.Header().Set("X-HopAxis-Time-Zone", s.startup.Zone)
						}
					}
					if cfg, err := loadSidebar(s.db); err == nil && len(cfg) > 0 {
						w.Header().Set("X-HopAxis-Plugin-Pages", "enabled")
					}
				}
			}
			writeResponse(r.Context(), w, v, e)
		})
	}
	policy := http.NewCrossOriginProtection()
	policy.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { write(w, nil, problem(403, "跨站请求已拒绝")) }))
	handler := s.withPanelJournal(policy.Handler(s.withHandoff(s.commerceSupportGuard(apps))), &s.journal)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.Method == http.MethodGet && (r.URL.Path == "/api/v2/portal/state" || r.URL.Path == "/api/v2/pay") {
			w.Header().Set("X-HopAxis-Appearance", "portal-v1")
		}
		if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && len(r.TLS.VerifiedChains[0]) > 0 && strings.HasPrefix(r.TLS.VerifiedChains[0][0].Subject.CommonName, "hopaxis-claim:") && r.URL.Path != "/api/v2/node/activate" {
			write(w, nil, problem(403, "续办证书仅可用于本次节点登记"))
			return
		}
		if r.URL.Path == nodechannel.SecurePath && r.TLS != nil {
			s.upgradeSecure(w, r, handler)
			return
		}
		if r.URL.Path == "/api/v2/node/channel" {
			s.nodeChannel(w, r, handler)
			return
		}
		handler.ServeHTTP(w, r)
	})
}
func (s *Server) nodeAPI(r *http.Request, path string) (any, error) {
	if path == "/node/enroll" {
		var req spec.Enrollment
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		cert, e := s.enroll(req)
		return map[string]string{"cert": cert}, e
	}
	if nodePeer(r) == nil {
		return nil, problem(403, "未验证节点证书")
	}
	peer := nodePeer(r)
	if path == "/node/renew" {
		var req spec.Enrollment
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		cert, e := s.renew(peer, req.CSR)
		return map[string]string{"cert": cert}, e
	}
	var report spec.Report
	if e := decode(r, &report); e != nil {
		return nil, e
	}
	report.Status.ViaWSS = viaNodeChannel(r)
	reply, err := s.exchange(peer, report)
	if err == nil {
		s.noteTransport(r, peer, &report.Status)
	}
	if err == nil && reply.Diverged && r.Header.Get(spec.HoldHeader) != "1" {
		return nil, problem(409, "控制器与节点版本分歧，保留本机配置和未确认用量")
	}
	return reply, err
}
func (s *Server) adminAPI(r *http.Request, p principal, path string) (any, error) {
	id := r.PathValue("id")
	controller := s.options.Advertise
	if controller == "" {
		controller = "https://" + r.Host
	}
	switch path {
	case "/state":
		if s.startup.Required && s.panelSession(r) != nil {
			// A browser needs the controller identity for setup, not catalog data.
			return map[string]any{"version": s.options.Version, "controller": controller, "fingerprint": s.Fingerprint(), "catalog": spec.Catalog{}}, nil
		}
		return s.stateForHTTP(r, p, controller)
	case "/plans":
		var req struct {
			Revision *int64        `json:"revision"`
			Catalog  *spec.Catalog `json:"catalog"`
		}
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		if req.Revision == nil || req.Catalog == nil {
			return nil, problem(400, "需要 revision 和完整 catalog")
		}
		// Older v2 SDKs do not send optional resource collections. Missing
		// or null means retain at this revision. An explicit [] clears a list.
		c := *req.Catalog
		if *req.Revision > 0 && (c.AccessGroups == nil || c.EntryGroups == nil || c.ExitGroups == nil || c.Destinations == nil) {
			cur, err := current(s.db)
			if err != nil {
				return nil, err
			}
			if cur.Revision != *req.Revision {
				return nil, problem(409, "配置已有更新，请刷新后重新预览")
			}
			if c.AccessGroups == nil {
				c.AccessGroups = cur.Catalog.AccessGroups
			}
			if c.EntryGroups == nil {
				c.EntryGroups = cur.Catalog.EntryGroups
			}
			if c.ExitGroups == nil {
				c.ExitGroups = cur.Catalog.ExitGroups
			}
			if c.Destinations == nil {
				c.Destinations = cur.Catalog.Destinations
			}
		}
		return s.browserPreview(r, p, *req.Revision, c, nil)
	case "/plans/{id}/apply":
		job, e := s.applyInSession(p.actor, id, sshSession(r))
		return map[string]any{"job": job}, e
	case "/jobs/{id}":
		return read[spec.Job](s.db, "SELECT body FROM jobs WHERE id=?", id)
	case "/jobs/{id}/cancel":
		return nil, s.cancel(p.actor, id)
	case "/history/{id}/preview":
		rev, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return nil, problem(400, "版本号无效")
		}
		return s.browserPreview(r, p, 0, spec.Catalog{}, &rev)
	case "/services/{id}/endpoints":
		cur, e := current(s.db)
		if e != nil {
			return nil, e
		}
		routes, e := publishedRoutes(s.db, cur)
		if e != nil {
			return nil, e
		}
		var out []map[string]any
		for _, route := range routes {
			if route.ServiceID == id {
				out = append(out, map[string]any{"entry": route.Entry, "endpoint": route.Endpoint})
			}
		}
		if len(out) == 0 {
			return nil, problem(404, "没有可发布入口")
		}
		return map[string]any{"revision": cur.Revision, "service_id": id, "endpoints": out}, nil
	case "/nodes/{id}/enroll", "/nodes/{id}/revoke":
		v, e := s.registration(id, strings.HasSuffix(path, "/revoke"))
		v["controller"] = controller
		return v, e
	case "/keys":
		var req struct {
			Name  string `json:"name"`
			Scope string `json:"scope"`
		}
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		if strings.TrimSpace(req.Name) == "" || len(req.Name) > 160 || (req.Scope != "read" && req.Scope != "write") {
			return nil, problem(400, "密钥名称或权限无效")
		}
		k := spec.APIKey{ID: identity.Random(), Name: req.Name, Scope: req.Scope, CreatedAt: time.Now().UTC()}
		token := "ha_" + identity.Random() + identity.Random()
		b, _ := json.Marshal(k)
		err := s.db.Update(func(tx *sql.Tx) error {
			if _, e := tx.Exec("INSERT INTO api_keys VALUES(?,?,?)", k.ID, identity.Hash(token), b); e != nil {
				return e
			}
			return audit(tx, p.actor, "create_key", k.ID)
		})
		return map[string]any{"token": token, "key": k}, err
	case "/keys/{id}":
		return nil, s.db.Update(func(tx *sql.Tx) error {
			if _, e := tx.Exec("DELETE FROM api_keys WHERE id=?", id); e != nil {
				return e
			}
			return audit(tx, p.actor, "revoke_key", id)
		})
	case "/audit":
		rows, e := s.db.Query("SELECT at,actor,action,object FROM events ORDER BY seq DESC LIMIT 200")
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		var out []map[string]string
		for rows.Next() {
			var at, actor, action, object string
			if e = rows.Scan(&at, &actor, &action, &object); e != nil {
				return nil, e
			}
			out = append(out, map[string]string{"at": at, "actor": actor, "action": action, "object": object})
		}
		return out, rows.Err()
	}
	return nil, problem(404, "未知操作")
}

// Online backup includes the CA. Never serve it as a static resource.
func (s *Server) backup(w http.ResponseWriter, r *http.Request) error {
	if s.db.External() {
		return problem(409, "外部运行库请使用对应数据库的原生一致性备份工具")
	}
	var recipient *age.ScryptRecipient
	if r.Method == "POST" {
		var input struct {
			Password string `json:"passphrase"`
		}
		if err := decode(r, &input); err != nil {
			return err
		}
		if len(input.Password) < 16 || len(input.Password) > 1024 {
			return problem(422, "请使用至少 16 字节的独立备份口令")
		}
		var err error
		recipient, err = age.NewScryptRecipient(input.Password)
		if err != nil {
			return err
		}
	}
	dir, e := os.MkdirTemp(s.options.DataDir, ".backup-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	name := filepath.Join(dir, "controller.db")
	if err := audit(s.db, "admin", "backup", "controller.db"); err != nil {
		return err
	}
	if _, e = s.db.ExecContext(r.Context(), "VACUUM INTO ?", name); e != nil {
		return e
	}
	f, e := os.Open(name)
	if e != nil {
		return e
	}
	defer f.Close()
	suffix := ""
	if recipient != nil {
		enc, err := os.OpenFile(name+".age", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer enc.Close()
		wtr, err := age.Encrypt(enc, recipient)
		if err != nil {
			return err
		}
		if _, err = io.Copy(wtr, f); err != nil {
			return err
		}
		if err = wtr.Close(); err != nil {
			return err
		}
		if _, err = enc.Seek(0, io.SeekStart); err != nil {
			return err
		}
		f = enc
		suffix = ".age"
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="hopaxis-%s.db%s"`, time.Now().UTC().Format("20060102-150405"), suffix))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "controller.db", time.Now(), f)
	return nil
}
