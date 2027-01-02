package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const databaseArchiveLimit int64 = 2 << 30

var databaseSHA = regexp.MustCompile("^[a-f0-9]{64}$")

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /database/health", s.databaseHealth)
		s.adminRoute(m, "GET /database/managed", s.managedProgress)
		s.adminRoute(m, "POST /database/managed", s.managedDatabase)
		s.adminRoute(m, "POST /database/test", s.databaseTest)
		s.adminRoute(m, "POST /database/review", s.reviewSite)
		s.adminRoute(m, "POST /database/apply", s.databaseApply)
		m.HandleFunc("POST /api/v2/database/upload", func(w http.ResponseWriter, r *http.Request) {
			data, err := s.databaseUpload(w, r)
			write(w, data, err)
		})
		m.HandleFunc("GET /api/v2/database/download/{id}", s.databaseDownload)
	}})
}

func primarySchema() string { return schema + observeSchema + moduleSchema() }

func (s *Server) databaseHealth(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅限主管理员操作")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	start := time.Now()
	p, job, err := s.db.Primary()
	if err == nil {
		err = s.db.VerifyPrimary(ctx)
	}
	var revision int64
	if err == nil {
		var c credentials
		if err = persist.Load(s.db, "auth", &c); err == nil && c.Root != s.auth.Root {
			err = errors.New("身份校验失败")
		}
	}
	if err == nil {
		current, e := current(s.db)
		revision, err = current.Revision, e
	}
	issue := persist.PrimaryIssue(err)
	profiles, profileErr := persist.PrimaryProfiles(s.options.DataDir)
	for _, raw := range s.databaseProfiles() {
		profiles = append(profiles, raw.Profile())
	}
	d := &s.database
	d.mu.Lock()
	restart := d.restart != nil
	last := d.job
	d.mu.Unlock()
	result := map[string]any{"driver": p.Driver, "profile": p.Name, "last_switch": job, "version": s.options.Version, "revision": revision, "fingerprint": s.fingerprint, "health": issue, "latency_ms": time.Since(start).Milliseconds(), "profiles": profiles, "restart": restart, "job": last, "limit": databaseArchiveLimit}
	s.storageInfo(result, p)
	result["can_import"] = s.emptyInstallation()
	if ha := s.haInfo(p); ha != nil {
		result["ha"] = ha
	}
	if profileErr != nil {
		result["profiles_issue"] = persist.PrimaryIssue(profileErr)
	}
	if job != "" {
		if receipt := s.databaseReceipt(job); receipt != nil {
			result["receipt"] = receipt
		}
	}
	return result, nil
}

func (s *Server) databaseTest(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅限主管理员操作")
	}
	var req struct {
		Pin          string `json:"pin"`
		IncludeAudit bool   `json:"include_audit"`
		Action       string `json:"action"`
		Target       string `json:"target"`
		SHA256       string `json:"sha256"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if s.options.HAEnabled() && req.Action != "export" {
		return nil, problem(409, haMaintenance)
	}
	if req.Action != "copy" && req.Action != "restore" && req.Action != "import" && !isExport(req.Action) || (req.Action == "restore" || req.Action == "import") && !databaseSHA.MatchString(req.SHA256) {
		return nil, problem(422, "请指定主库操作，恢复须提供可信的完整密文 SHA-256")
	}
	if req.Action == "import" && (!s.emptyInstallation() || !databaseSHA.MatchString(req.Pin) || s.panelSession(r) == nil) {
		return nil, problem(409, "仅可在首次安装的空面板导入，请核对原控制器指纹")
	}
	if req.Action == "package" && (s.startup.Required || s.panelSession(r) == nil) {
		return nil, problem(409, "请先完成初始化")
	}
	if !s.factorAttempt("database-test:" + browserHash(r, cookieName)) {
		return nil, problem(429, "主库测试过于频繁，请稍后再试")
	}
	src, _, err := s.db.Primary()
	if err == nil {
		err = s.db.VerifyPrimary(context.WithoutCancel(r.Context()))
	}
	if err != nil {
		return nil, problem(409, persist.PrimaryIssue(err).Advice)
	}
	cur, err := current(s.db)
	if err != nil {
		return nil, problem(409, persist.PrimaryIssue(err).Advice)
	}
	factor, err := readAdminFactor(s.db)
	if err != nil {
		return nil, problem(409, "无法读取主管理员验证状态")
	}
	tk := databaseTicket{panel: s.panelSession(r), pin: req.Pin, includeAudit: req.IncludeAudit, token: rand.Text(), session: browserHash(r, cookieName), action: req.Action, backup: req.SHA256, driver: src.Driver, revision: cur.Revision}
	if !isExport(req.Action) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		values := s.setting("db-profiles")
		web := s.databaseProfiles()
		tk.profilesRevision = values.Revision
		p, digest, e := persist.CheckPrimary(ctx, s.options.DataDir, req.Target, primarySchema(), web...)
		if e != nil {
			issue := persist.PrimaryIssue(e)
			return nil, problem(409, issue.Code+" · "+issue.Advice)
		}
		tk.target, tk.driver, tk.digest = p.Name, p.Driver, digest
	}
	d := &s.database
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.busy || d.closing || d.uploading {
		return nil, problem(409, "已有主库任务，请稍后再试")
	}
	d.clearTicket()
	tk.expires = time.Now().Add(5 * time.Minute)
	d.ticket = tk
	token := tk.token
	d.cleanup = time.AfterFunc(5*time.Minute, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.ticket.token == token {
			d.clearTicket()
		}
	})
	return map[string]any{"source": src.Driver, "action": tk.action, "target": tk.target, "driver": tk.driver, "ticket": tk.token, "expires": tk.expires, "revision": tk.revision, "fingerprint": s.fingerprint, "otp": factor.Mode == "enabled", "restart": d.restart != nil, "sha256": tk.backup}, nil
}

func (t databaseTicket) valid(session, token string) bool {
	return token != "" && identity.Matches(t.token, token) && t.session == session && time.Now().Before(t.expires)
}

func (s *Server) databaseUpload(w http.ResponseWriter, r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅限主管理员操作")
	}
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/octet-stream" || r.ContentLength > databaseArchiveLimit {
		return nil, problem(422, "请上传不超过 2 GiB 的加密快照")
	}
	session, token := browserHash(r, cookieName), r.Header.Get("X-HopAxis-Ticket")
	d := &s.database
	d.mu.Lock()
	tk := d.ticket
	if d.closing || d.busy || d.uploading || (tk.action != "restore" && tk.action != "import") || !tk.valid(session, token) || tk.file != "" {
		d.mu.Unlock()
		return nil, problem(409, "请重新测试恢复目标")
	}
	d.uploading = true
	d.mu.Unlock()
	defer func() { d.mu.Lock(); d.uploading = false; d.mu.Unlock() }()
	f, err := os.CreateTemp(s.options.DataDir, ".database-upload-")
	if err != nil {
		return nil, problem(409, "无法创建加密暂存文件")
	}
	defer f.Close()
	keep := false
	defer func() {
		if !keep {
			os.Remove(f.Name())
		}
	}()
	// Only an authenticated, ticket-bound upload may extend the short
	// controller-wide default body timeout, never past its approval window.
	response := http.NewResponseController(w)
	_ = response.SetReadDeadline(tk.expires)
	_ = response.SetWriteDeadline(tk.expires.Add(5 * time.Second))
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), http.MaxBytesReader(w, r.Body, databaseArchiveLimit))
	if err != nil || n == 0 || fmt.Sprintf("%x", hash.Sum(nil)) != tk.backup || f.Sync() != nil {
		return nil, problem(422, "上传失败、超限或与可信密文摘要不匹配")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.ticket.valid(session, token) || d.closing {
		return nil, problem(409, "主库测试已过期")
	}
	d.ticket.file = f.Name()
	keep = true
	return map[string]any{"bytes": n, "sha256": tk.backup}, nil
}

func (s *Server) databaseApply(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅限主管理员操作")
	}
	var req struct {
		IncludeAudit bool   `json:"include_audit"`
		Isolated     bool   `json:"isolated"`
		Ticket       string `json:"ticket"`
		Confirm      bool   `json:"confirm"`
		Action       string `json:"action"`
		Target       string `json:"target"`
		Password     string `json:"password"`
		OTP          string `json:"otp"`
		Passphrase   string `json:"passphrase"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if s.options.HAEnabled() && req.Action != "export" {
		return nil, problem(409, haMaintenance)
	}
	if !req.Confirm || req.Ticket == "" {
		return nil, problem(422, "请明确批准本次主库操作")
	}
	session := browserHash(r, cookieName)
	reuse := sessionMode(r, req.Password, req.OTP) && s.primaryAdmin(r)
	if !reuse && !s.factorAttempt("admin-database:"+session) {
		return nil, problem(429, "验证次数过多，请稍后再试")
	}
	if !reuse && !s.sameAdminPassword(req.Password) {
		return nil, problem(403, "管理密码错误")
	}
	d := &s.database
	d.mu.Lock()
	defer d.mu.Unlock()
	tk := d.ticket
	if d.closing || d.busy || d.uploading || !tk.valid(session, req.Ticket) || tk.action != req.Action || tk.target != req.Target || tk.action == "restore" && tk.file == "" {
		return nil, problem(409, "测试授权已过期、目标不符或未上传备份，请重新测试")
	}
	if tk.action == "package" {
		tk.includeAudit = tk.includeAudit || req.IncludeAudit
	}
	if tk.action == "import" && (!tk.reviewed || tk.file == "" || !req.Isolated || !s.emptyInstallation()) {
		return nil, problem(409, "请核对预览，停用旧面板并确认已隔离原写入端")
	}
	if !isExport(tk.action) && tk.profilesRevision != s.setting("db-profiles").Revision {
		return nil, problem(409, "备用连接已更新，请重新测试目标库")
	}
	if tk.action != "copy" && (len(req.Passphrase) < 16 || len(req.Passphrase) > 1024 || s.sameAdminPassword(req.Passphrase)) {
		return nil, problem(422, "请使用 16 到 1024 字节的独立备份口令")
	}
	if !isExport(tk.action) && d.restart == nil {
		return nil, problem(409, "当前运行方式无法自动重开控制器，请使用标准 controller 服务")
	}
	job := databaseJob{Fingerprint: s.fingerprint, Action: tk.action, ID: rand.Text(), Phase: "queued", Driver: tk.driver, At: time.Now().UTC()}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.checkVerification(session, reuse); e != nil {
		return nil, e
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		if e := s.readyToUpdate(tx, tk.revision); e != nil {
			return e
		}
		if !reuse {
			if e := consumeAdminProof(tx, req.OTP); e != nil {
				return e
			}
		}
		return audit(tx, "admin", "database_"+tk.action, job.ID+" / "+job.Driver)
	}); err != nil {
		return nil, err
	}
	d.ticket.file = ""
	d.clearTicket()
	d.owner, d.busy, d.job = session, true, job
	pass := req.Passphrase
	d.wg.Go(func() { s.runDatabaseJob(tk, job, pass) })
	return job, nil
}

func (s *Server) databaseDownload(w http.ResponseWriter, r *http.Request) {
	if err := s.requireRecent(r); err != nil {
		write(w, nil, err)
		return
	}
	d := &s.database
	d.mu.Lock()
	j, owner := d.job, d.owner
	d.mu.Unlock()
	if owner != browserHash(r, cookieName) || !isExport(j.Action) || j.Phase != "ready" || r.PathValue("id") != j.ID || time.Since(j.At) > time.Hour {
		write(w, nil, problem(404, "请重新生成加密备份"))
		return
	}
	f, err := os.Open(filepath.Join(s.options.DataDir, "database-history", j.ID, "source.age"))
	if err != nil {
		write(w, nil, problem(404, "加密快照已移除"))
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	prefix := "hopaxis-"
	if j.Action == "package" {
		prefix = "hopaxis-site-"
	}
	w.Header().Set("Content-Disposition", "attachment; filename="+prefix+j.ID+".age")
	w.Header().Set("X-HopAxis-SHA256", j.SHA256)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
	http.ServeContent(w, r, "source.age", j.At, f)
}
