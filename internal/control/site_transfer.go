package control

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// A whole panel package and a same-identity database restore deliberately
// use different actions. Only a fresh installation may replace its identity.
const siteTransferKey = "panel/site-activation/v1"

type siteFile struct {
	Name   string
	Bytes  int64
	SHA256 string
}
type siteArchive struct {
	externalIdentity
	Site *siteContents `json:"site,omitempty"`
}
type siteContents struct {
	Format    int                   `json:"format"`
	Name      string                `json:"name"`
	Version   string                `json:"version"`
	Driver    string                `json:"driver"`
	Nodes     int                   `json:"nodes"`
	At        time.Time             `json:"at"`
	Files     []siteFile            `json:"files,omitempty"`
	Listeners listenerConfig        `json:"listeners"`
	Binding   panelBinding          `json:"binding"`
	Ports     updatecenter.PortPlan `json:"ports"`
}
type siteActivation struct {
	Job   string
	Files []siteFile
}

func isExport(action string) bool { return action == "export" || action == "package" }

func (s *Server) emptyInstallation() bool {
	if s.options.HAEnabled() || !s.startup.Required {
		return false
	}
	pending, err := setupPending(s.db)
	if err != nil || !pending {
		return false
	}
	cur, err := current(s.db)
	if err != nil || len(cur.Catalog.Nodes) > 0 || len(cur.Catalog.Services) > 0 {
		return false
	}
	for _, name := range []string{"panel-https.json", "node-listeners.json", "node-listeners.json.pending", "security/audit.db", "widget-library", "panel-tls"} {
		if _, err := os.Lstat(filepath.Join(s.options.DataDir, name)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// Only the application-owned files needed to open this exact identity.
// Never include host paths, cached programs, previous backups or DB credentials.
func sitePath(name string) bool {
	switch name {
	case "security/audit.db", "node-listeners.json", "panel-https.json":
		return true
	}
	parts := strings.Split(name, "/")
	if len(parts) != 3 || !panelUploadID.MatchString(parts[1]) {
		return false
	}
	switch parts[0] {
	case "widget-library":
		return parts[2] == "assets" || parts[2] == "renderer"
	case "panel-tls":
		return parts[2] == "server.crt" || parts[2] == "server.key"
	}
	return false
}

func (s *Server) writeSitePrefix(ctx context.Context, w io.Writer, id externalIdentity, tk databaseTicket, stage string) error {
	current, err := current(s.db)
	if err != nil {
		return err
	}
	if s.startup.Required || tk.panel == nil || tk.panel.trial != nil {
		return problem(409, "请在完成初始化的正式面板导出整站迁移包")
	}
	v := siteContents{Format: 1, Name: s.startup.Name, At: time.Now().UTC(), Version: s.options.Version, Driver: tk.driver, Nodes: len(current.Catalog.Nodes), Binding: tk.panel.binding}
	if docker := s.dockerListeners(); docker != nil && docker.Managed {
		v.Ports = docker.PortPlan
	}
	dir := s.options.DataDir
	names := []string{}
	if v.Binding.Port != 0 {
		names = append(names, "panel-https.json")
		if key := v.Binding.Upload; key != "" {
			names = append(names, "panel-tls/"+key+"/server.crt", "panel-tls/"+key+"/server.key")
		}
	}
	if id.CustomTLS && v.Binding.Upload == "" {
		return problem(409, "请先通过面板配置证书，主机指定的私钥不随迁移包导出")
	}
	if raw, e := os.ReadFile(s.listenerFile()); e == nil {
		if json.Unmarshal(raw, &v.Listeners) != nil {
			return problem(409, "请检查管理监听配置")
		}
		names = append(names, "node-listeners.json")
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	var widget liveRecord
	if err = tgLoad(s.db, liveLibraryKey, &widget); err != nil {
		return err
	}
	if widget.Bundle != "" {
		names = append(names, "widget-library/"+widget.Revision+"/assets")
		if widget.Runtime != "" && widget.Preset {
			names = append(names, "widget-library/"+widget.Revision+"/renderer")
		}
	}
	auditPath := filepath.Join(stage, "audit.snapshot")
	if tk.includeAudit {
		if s.options.AuditServer != "" || s.options.AuditDir != "" {
			return problem(409, "仅支持面板默认目录的本地审计归档，外置审计库请独立迁移")
		}
		if _, e := os.Lstat(filepath.Join(dir, "security", "audit.db")); e == nil {
			archive, e := s.archiveDB()
			if e != nil {
				return e
			}
			defer os.Remove(auditPath)
			if _, e = archive.ExecContext(ctx, "VACUUM INTO ?", auditPath); e != nil {
				return e
			}
			names = append(names, "security/audit.db")
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	var readers []*os.File
	var total int64
	for _, name := range names {
		if !sitePath(name) {
			return problem(409, "无法识别的迁移文件")
		}
		path := name
		if name == "security/audit.db" {
			path = filepath.Join("database-history", filepath.Base(stage), "audit.snapshot")
		}
		fi, e := root.Lstat(path)
		if e != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > databaseArchiveLimit-total {
			return problem(409, "请检查迁移文件、空间和 2 GiB 限制")
		}
		f, e := root.Open(path)
		if e != nil {
			return e
		}
		defer f.Close()
		digest, e := archiveChecksum(f)
		if e != nil {
			return e
		}
		total += fi.Size()
		v.Files = append(v.Files, siteFile{name, fi.Size(), digest})
		readers = append(readers, f)
	}
	header, e := json.Marshal(siteArchive{id, &v})
	if e != nil {
		return e
	}
	if _, e = w.Write(header); e != nil {
		return e
	}
	for i, f := range readers {
		if _, e = f.Seek(0, io.SeekStart); e != nil {
			return e
		}
		if _, e = io.CopyN(w, f, v.Files[i].Bytes); e != nil {
			return e
		}
	}
	return nil
}

// The header and attachments are authenticated by age. A primary archive
// from before the package format is accepted with no machine-local files.
func openSite(f *os.File, pass, pin string) (siteArchive, io.Reader, error) {
	var header siteArchive
	if _, e := f.Seek(0, io.SeekStart); e != nil {
		return header, nil, e
	}
	plain, err := decryptExternal(f, pass)
	invalid := problem(422, "请核对原面板指纹、迁移包和独立口令")
	if err != nil {
		return header, nil, invalid
	}
	limited := &io.LimitedReader{R: plain, N: 256 << 10}
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if dec.Decode(&header) != nil || header.Fingerprint != pin || !databaseSHA.MatchString(pin) || header.Revision < 0 {
		return header, nil, invalid
	}
	if header.Site == nil {
		if header.CustomTLS {
			return header, nil, problem(422, "自定义证书请使用含证书的整站迁移包")
		}
		header.Site = &siteContents{}
	}
	return header, io.MultiReader(dec.Buffered(), plain), nil
}

func (s *Server) checkSite(tk databaseTicket, h siteArchive) error {
	v := h.Site
	if !s.emptyInstallation() || tk.panel == nil || tk.panel.trial != nil || s.options.CertFile != "" || s.options.KeyFile != "" {
		return problem(409, "整站导入仅限全新空面板，不能覆盖本机已有数据或外置证书")
	}
	if v.Format == 0 && (len(v.Files) != 0 || v.Ports != (updatecenter.PortPlan{}) || v.Binding != (panelBinding{})) || v.Format != 0 && (v.Format != 1 || v.Version != s.options.Version) {
		return problem(409, "请先将新旧面板升级到相同版本")
	}
	if v.Binding.Port != 0 && (v.Binding.Port != tk.panel.port || !tk.panel.host.bootstrapAllowed(v.Binding)) {
		return problem(409, "原面板 HTTPS 地址或端口与本机不匹配，请先核对监听和授权")
	}
	if v.Listeners.TCP.normalize() != nil || v.Listeners.HTTP.normalize() != nil || s.options.NodeTCP != "" || s.options.NodeHTTP != "" {
		return problem(409, "请检查本机节点监听配置")
	}
	var opened []net.Listener
	defer func() {
		for _, l := range opened {
			l.Close()
		}
	}()
	for _, b := range []nodeBinding{v.Listeners.TCP, v.Listeners.HTTP} {
		if !b.Enabled {
			continue
		}
		l, e := net.Listen("tcp", b.Address)
		if e != nil {
			return problem(409, "原节点监听地址或端口无法在此主机绑定")
		}
		opened = append(opened, l)
	}
	if v.Ports != (updatecenter.PortPlan{}) {
		if d := s.dockerListeners(); d != nil {
			if !d.Managed || d.Busy || !v.Ports.Valid(d.Panel) || v.Ports.TCP != 0 && v.Ports.TCP != publishedPort(v.Listeners.TCP) || v.Ports.HTTP != 0 && v.Ports.HTTP != publishedPort(v.Listeners.HTTP) {
				return problem(409, "请核对宿主监管服务和原面板端口映射")
			}
		}
	}
	seen := map[string]bool{}
	var total int64
	for _, f := range v.Files {
		if !sitePath(f.Name) || seen[f.Name] || f.Bytes <= 0 || f.Bytes > databaseArchiveLimit-total || !databaseSHA.MatchString(f.SHA256) {
			return problem(422, "迁移包文件清单无效")
		}
		total += f.Bytes
		seen[f.Name] = true
		if f.Name == "security/audit.db" && (s.options.AuditServer != "" || s.options.AuditDir != "") {
			return problem(409, "请在默认审计目录恢复审计归档")
		}
	}
	if seen["panel-https.json"] != (v.Binding.Port != 0) || h.CustomTLS != (v.Binding.Upload != "") || !seen["node-listeners.json"] && (v.Listeners.TCP.Enabled || v.Listeners.HTTP.Enabled) {
		return problem(422, "迁移包缺少原配置")
	}
	return nil
}

func (s *Server) reviewSite(r *http.Request) (any, error) {
	var q struct {
		Ticket     string `json:"ticket"`
		Passphrase string `json:"passphrase"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if err := s.requireRecent(r); err != nil {
		return nil, err
	}
	session := browserHash(r, cookieName)
	if !s.factorAttempt("site:"+session) || len(q.Passphrase) < 16 || len(q.Passphrase) > 1024 {
		return nil, problem(422, "请检查备份口令或稍后重试")
	}
	d := &s.database
	d.mu.Lock()
	tk := d.ticket
	if d.busy || d.uploading || d.closing || !tk.valid(session, q.Ticket) || tk.action != "import" || tk.file == "" {
		d.mu.Unlock()
		return nil, problem(409, "请先上传整站迁移包")
	}
	d.uploading = true
	d.mu.Unlock()
	defer func() { d.mu.Lock(); d.uploading = false; d.mu.Unlock() }()
	f, e := os.Open(tk.file)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	defer debug.FreeOSMemory()
	h, raw, e := openSite(f, q.Passphrase, tk.pin)
	if e != nil {
		return nil, e
	}
	if e = s.checkSite(tk, h); e != nil {
		return nil, e
	}
	if _, e = io.Copy(io.Discard, raw); e != nil {
		return nil, problem(422, "文件截断或完整性验证失败")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.ticket.valid(session, q.Ticket) {
		return nil, problem(409, "预览已过期，请重新导入")
	}
	d.ticket.reviewed = true
	v := h.Site
	// Do not return internal grants, file paths or identities from the archive.
	return map[string]any{"name": v.Name, "version": v.Version, "driver": v.Driver, "at": v.At, "nodes": v.Nodes, "origin": v.Binding.Origin, "revision": h.Revision, "ports": v.Ports, "listeners": v.Listeners, "files": len(v.Files)}, nil
}

func siteDigest(path string, entry siteFile) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.Bytes {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sum, err := archiveChecksum(f)
	return err == nil && sum == entry.SHA256
}

func (s *Server) prepareSite(tk databaseTicket, f *os.File, pass, stage string) (siteArchive, io.Reader, error) {
	h, raw, err := openSite(f, pass, tk.pin)
	if err != nil {
		return h, nil, err
	}
	if err = s.checkSite(tk, h); err != nil {
		return h, nil, err
	}
	dst := filepath.Join(stage, "site")
	if err = os.Mkdir(dst, 0700); err != nil {
		return h, nil, err
	}
	for _, entry := range h.Site.Files {
		path := filepath.Join(dst, entry.Name)
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return h, nil, err
		}
		out, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return h, nil, e
		}
		_, e = io.CopyN(out, raw, entry.Bytes)
		if errors.Join(e, out.Sync(), out.Close(), syncDirectory(filepath.Dir(path))) != nil || !siteDigest(path, entry) {
			return h, nil, problem(422, "迁移附件不完整，请核对来源和存储空间")
		}
		switch entry.Name {
		case "node-listeners.json":
			var listeners listenerConfig
			if e = readLocalJSON(path, &listeners); e != nil || !reflect.DeepEqual(listeners, h.Site.Listeners) {
				return h, nil, problem(422, "监听摘要不一致")
			}
		case "panel-https.json":
			var b panelBinding
			if e = readLocalJSON(path, &b); e != nil || b != h.Site.Binding {
				return h, nil, problem(422, "面板绑定与摘要不一致")
			}
		}
	}
	return h, raw, syncDirectory(dst)
}
func readLocalJSON(path string, v any) error {
	if info, err := os.Lstat(path); err != nil || info.Size() > 128<<10 {
		return errors.New("迁移配置过大")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}

func (s *Server) validateSite(db persist.DB, h siteArchive, stage, job string) error {
	c, err := externalCredentials(db)
	if err != nil {
		return err
	}
	tmp := &Server{auth: c, db: s.db}
	tmp.options.DataDir = filepath.Join(stage, "site")
	if !tmp.verifyPanelGrant(h.Site.Binding) {
		return problem(409, "原面板绑定与备份身份不一致")
	}
	cert, err := c.Server.TLS()
	if h.CustomTLS {
		dir := filepath.Join(tmp.options.DataDir, "panel-tls", h.Site.Binding.Upload)
		cert, err = identity.LoadTLS(filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key"))
	}
	if err != nil || identity.Fingerprint(cert.Leaf) != h.Fingerprint {
		return problem(422, "原控制器证书与可信指纹不符")
	}
	if pending, err := setupPending(db); err != nil || pending {
		return problem(422, "未完成安装的身份不能作为迁移源")
	}
	if err = tmp.verifyPrimary(db, h.externalIdentity); err != nil {
		return err
	}
	for _, file := range h.Site.Files {
		if file.Name == "security/audit.db" {
			a, e := evidence.Open(filepath.Join(tmp.options.DataDir, "security"), c.Root.Key)
			if e != nil {
				return problem(422, "审计库密钥与原控制器不匹配")
			}
			if e = a.Close(); e != nil {
				return e
			}
			// SQLite may update its header while verifying the key.
			f, e := os.Open(filepath.Join(tmp.options.DataDir, file.Name))
			if e != nil {
				return e
			}
			stat, e := f.Stat()
			if e == nil {
				file.Bytes = stat.Size()
				file.SHA256, e = archiveChecksum(f)
			}
			f.Close()
			if e != nil {
				return e
			}
			for i, o := range h.Site.Files {
				if o.Name == file.Name {
					h.Site.Files[i] = file
				}
			}
		}
	}
	var widget liveRecord
	if e := tgLoad(db, liveLibraryKey, &widget); e != nil {
		return e
	}
	if widget.Bundle != "" {
		if _, e := tmp.readLiveSnapshot(widget); e != nil {
			return problem(409, "请先核对看板素材及本机运行时授权")
		}
	}
	return persist.Save(db, siteTransferKey, siteActivation{job, h.Site.Files})
}

// The same primary-switch journal that selects the new writer binds file
// activation to a specific job. A crash can resume a partial rename. A
// previous site, a second import or a copied database cannot replay it.
func (s *Server) activateSite() error {
	var receipt siteActivation
	if err := tgLoad(s.db, siteTransferKey, &receipt); err != nil || receipt.Job == "" {
		return err
	}
	_, job, err := s.db.Primary()
	if err != nil || job != receipt.Job || !panelUploadID.MatchString(job) {
		return errors.New("整站迁移记录与本机主库不一致，请保留现场")
	}
	dir := s.options.DataDir
	for _, entry := range receipt.Files {
		if !sitePath(entry.Name) {
			return errors.New("整站迁移附件名称无效")
		}
		src := filepath.Join(dir, "database-history", job, "site", entry.Name)
		dst := filepath.Join(dir, entry.Name)
		if _, e := os.Lstat(dst); !errors.Is(e, os.ErrNotExist) {
			if siteDigest(dst, entry) {
				continue
			}
			return errors.New("整站迁移目标已存在，已停止写入")
		}
		if !siteDigest(src, entry) {
			return errors.New("整站迁移暂存文件校验失败")
		}
		if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err = os.Rename(src, dst); err != nil {
			return err
		}
		if err = syncDirectory(filepath.Dir(dst)); err != nil {
			return err
		}
	}
	if err = syncDirectory(dir); err != nil {
		return err
	}
	s.siteImported = true
	return persist.Save(s.db, siteTransferKey, siteActivation{})
}

func (s *Server) stageSitePorts(h siteArchive) (updateIntent, error) {
	var intent updateIntent
	d := s.dockerListeners()
	if d == nil || !d.Managed || d.PortPlan == h.Site.Ports {
		return intent, nil
	}
	st, e := s.updateHost()
	if e != nil {
		return intent, e
	}
	intent = updateIntent{Ticket: identity.Random(), Action: updatecenter.PublishPorts, Target: st.Version, Current: st.Version, Generation: st.Generation, Revision: h.Revision, Expires: time.Now().Add(time.Minute), Ports: h.Site.Ports}
	raw, e := json.Marshal(listenerStage{ID: intent.Ticket, Ports: intent.Ports, listenerConfig: h.Site.Listeners})
	if e != nil {
		return intent, e
	}
	f, e := os.OpenFile(s.stageFile(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return intent, e
	}
	_, e = f.Write(raw)
	e = errors.Join(e, f.Sync(), f.Close())
	if e != nil {
		os.Remove(s.stageFile())
	}
	return intent, e
}
