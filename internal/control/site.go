package control

import (
	"database/sql"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dashboard"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const siteKey = "website/v1"

type sitePage struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Mode  string   `json:"mode"`
	Icon  string   `json:"icon"`
	Roles []string `json:"roles"`
	URL   string   `json:"url"`
}
type siteContent struct {
	Enabled bool            `json:"enabled"`
	Layout  string          `json:"layout"`
	Title   string          `json:"title"`
	Text    string          `json:"text"`
	Body    planDescription `json:"body"`
	Pages   []sitePage      `json:"pages"`
}
type siteRelease struct {
	At     int64       `json:"at"`
	Number uint64      `json:"number"`
	Site   siteContent `json:"site"`
}
type siteHistory struct {
	Version   uint64        `json:"version"`
	Draft     siteContent   `json:"draft"`
	Published []siteRelease `json:"published"`
}
type siteAction struct {
	Version uint64      `json:"version"`
	Action  string      `json:"action"`
	From    uint64      `json:"from"`
	Site    siteContent `json:"site"`
	Proof   string      `json:"proof"`
}
type siteHome struct {
	WidgetsRevision string            `json:"widgets_revision,omitempty"`
	Title           string            `json:"title"`
	Text            string            `json:"text"`
	Layout          string            `json:"layout"`
	Content         []descriptionNode `json:"content"`
	Links           []spec.SiteLink   `json:"links"`
	Portal          bool              `json:"portal"`
	Status          bool              `json:"status"`
}

// Anonymous callers never reparse the editable source, even under load.
// The renderer receives no raw HTML, permissions or outbound URLs.
type siteSnapshot struct {
	siteRelease
	home siteHome
}
type siteRuntime struct{ active atomic.Pointer[siteSnapshot] }

func (r *siteRuntime) set(v siteHistory) {
	if len(v.Published) == 0 {
		r.active.Store(nil)
		return
	}
	current := v.Published[0]
	home, e := current.Site.project("", "")
	if e != nil {
		// A backup with an invalid legacy site must leave the original console reachable.
		r.active.Store(nil)
		return
	}
	r.active.Store(&siteSnapshot{current, home})
}
func loadSite(db persist.DB) (siteHistory, error) {
	h := siteHistory{Draft: siteContent{Layout: "atlas", Title: "连接你的服务", Text: "在用户中心查看转发线路、用量和订阅。", Body: planDescription{Format: "html"}}}
	e := tgLoad(db, siteKey, &h)
	return h, e
}
func (r *siteRuntime) load(db persist.DB) error {
	h, e := loadSite(db)
	if e == nil {
		r.set(h)
	}
	return e
}
func siteHostname(s string) string {
	if host, _, e := net.SplitHostPort(s); e == nil {
		return strings.TrimSuffix(strings.ToLower(host), ".")
	}
	return strings.TrimSuffix(strings.ToLower(s), ".")
}
func siteLinkURL(raw, host, advertise string) (*url.URL, error) {
	bad := problem(422, "请使用独立站点的 HTTPS 地址。不得包含登录信息、查询参数、片段、私网或本面板地址")
	u, e := url.Parse(raw)
	if e != nil || descriptionLink(raw) == "" || u.Scheme != "https" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil || u.Opaque != "" || u.String() != raw || strings.Contains(raw, "#") {
		return nil, bad
	}
	h := u.Hostname()
	if h == "" || strings.EqualFold(h, siteHostname(host)) || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".localhost") {
		return nil, bad
	}
	if a, e := url.Parse(advertise); e == nil && a.Hostname() != "" && strings.EqualFold(h, strings.TrimSuffix(a.Hostname(), ".")) {
		return nil, bad
	}
	canon, e := spec.SelfDomain(h)
	if e != nil || h != canon || u.Host != h && u.Host != h+":443" {
		return nil, bad
	}
	return u, nil
}
func validSiteRoles(roles []string) bool {
	if len(roles) == 0 || len(roles) > 8 {
		return false
	}
	for i, role := range roles {
		if slices.Contains(roles[:i], role) || !slices.Contains([]string{"public", "customer", "admin", "observer", "auditor", "operator", "custom"}, role) {
			return false
		}
	}
	return true
}
func (v siteContent) project(host, advertise string) (siteHome, error) {
	var out siteHome
	if !slices.Contains([]string{"atlas", "journal"}, v.Layout) || strings.TrimSpace(v.Title) == "" || !textOps(v.Title, 72) || !textOps(v.Text, 320) || len(v.Pages) > 24 {
		return out, problem(422, "请核对首页模板、标题、简介及导航项目数量")
	}
	nodes, e := v.Body.render()
	if e != nil {
		return out, problem(422, "请检查 HTML 内容、嵌套层数和 16 KiB 长度上限")
	}
	// HTML in the public home never installs links or attributes. Outbound
	// navigation is controlled by the independently reviewed page entries.
	var clean func([]descriptionNode)
	clean = func(ns []descriptionNode) {
		for i := range ns {
			if ns[i].Tag == "a" {
				ns[i].Tag = "strong"
				ns[i].URL = ""
			}
			clean(ns[i].Children)
		}
	}
	clean(nodes)
	keys := map[string]bool{}
	for _, item := range v.Pages {
		if !spec.WireGuardName(item.ID) || keys[item.ID] || !textOps(item.Name, 42) || strings.TrimSpace(item.Name) == "" || !validSiteRoles(item.Roles) || !slices.Contains([]string{"link", "globe", "history", "bell", "pulse", "routes", "card", "people", "info", "display", "package"}, item.Icon) || !slices.Contains([]string{"embed", "window"}, item.Mode) {
			return out, problem(422, "导航项需使用独立编号、名称、已知图标、显示方式和至少一个可见角色")
		}
		if _, e = siteLinkURL(item.URL, host, advertise); e != nil {
			return out, e
		}
		keys[item.ID] = true
	}
	return siteHome{Title: v.Title, Text: v.Text, Layout: v.Layout, Content: nodes, Links: v.menu("public")}, nil
}
func (v siteContent) menu(role string) []spec.SiteLink {
	var links []spec.SiteLink
	for _, p := range v.Pages {
		if !slices.Contains(p.Roles, role) || !spec.WireGuardName(p.ID) {
			continue
		}
		links = append(links, spec.SiteLink{Name: p.Name, Icon: p.Icon, Path: "/pages/" + role + "/" + p.ID, NewWindow: p.Mode == "window"})
	}
	return links
}
func (s *Server) siteMenu(role string) []spec.SiteLink {
	active := s.site.active.Load()
	if active == nil {
		return nil
	}
	return active.Site.menu(role)
}
func (s *Server) withHome(w http.ResponseWriter, r *http.Request, fallback http.Handler) {
	v := s.site.active.Load()
	if r.URL.Path == "/" && v != nil && v.Site.Enabled && (r.Method == "GET" || r.Method == "HEAD") {
		// The native clients intentionally restrict top-level navigation
		// to the origin root. This product token only chooses the public
		// login shell. It grants no session or API privileges.
		w.Header().Add("Vary", "User-Agent")
		if !slices.Contains(strings.Fields(r.UserAgent()), "HopAxisMobile/1") {
			dashboard.Homepage(w, r)
			return
		}
	}
	if r.URL.Path == "/admin" {
		r = r.Clone(r.Context())
		r.URL.Path = "/"
		r.URL.RawPath = ""
	}
	fallback.ServeHTTP(w, r)
}

var viewerPage = template.Must(template.New("viewer").Parse(`<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Name}}</title><link rel="stylesheet" href="/assets/site-viewer.css"></head>
<body><header><a href="{{.Back}}">返回</a><strong>{{.Name}}</strong><a href="{{.URL}}" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer">在新窗口打开</a></header>
<iframe src="{{.URL}}" title="{{.Name}}" sandbox="allow-scripts" referrerpolicy="no-referrer" allow="camera 'none'; microphone 'none'; geolocation 'none'; payment 'none'"></iframe></body>
</html>`))

func (s *Server) siteVisit(w http.ResponseWriter, r *http.Request) {
	httpError := func() { http.NotFound(w, r) }
	current := s.site.active.Load()
	if current == nil || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
		httpError()
		return
	}
	role, id := r.PathValue("audience"), r.PathValue("id")
	back := "/"
	switch role {
	case "public":
		if !current.Site.Enabled {
			httpError()
			return
		}
	case "customer":
		if !s.appEnabled("commerce") || supportMode(r) != nil {
			httpError()
			return
		}
		if _, e := commercePrincipal(s.db, r); e != nil {
			httpError()
			return
		}
		back = "/portal"
	default:
		p, ok := s.authenticate(r)
		if !ok || p.staff != nil && (role == "admin" || p.staff.Role != role) || p.staff == nil && (p.scope != "admin" || role != "admin") {
			httpError()
			return
		}
		back = "/admin"
	}
	for _, item := range current.Site.Pages {
		if item.ID != id || !slices.Contains(item.Roles, role) {
			continue
		}
		u, e := siteLinkURL(item.URL, r.Host, s.options.Advertise)
		if e != nil {
			httpError()
			return
		}
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		if item.Mode == "window" {
			w.Header().Set("Location", u.String())
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		if item.Mode != "embed" {
			httpError()
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; frame-src https://"+u.Host+"; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		_ = viewerPage.Execute(w, map[string]string{"Name": item.Name, "URL": item.URL, "Back": back})
		return
	}
	httpError()
}
func (s *Server) siteStatus(db persist.DB) bool {
	if !s.appEnabled("statusboard") {
		return false
	}
	var b boardPublication
	return loadBoard(db, boardPublicKey, &b) == nil && len(b.Items) > 0
}
func (s *Server) siteWrite(r *http.Request) (any, error) {
	var cmd siteAction
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	session := browserHash(r, cookieName)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.sessions[session]) {
		return nil, problem(401, "管理员登录已过期")
	}
	var result any
	var active siteHistory
	e := s.db.Update(func(tx *sql.Tx) error {
		h, e := loadSite(tx)
		if e != nil {
			return e
		}
		if cmd.Version != h.Version {
			return problem(409, "页面内容已有更新，请刷新后重新核对")
		}
		if cmd.From != 0 {
			i := slices.IndexFunc(h.Published, func(rel siteRelease) bool { return rel.Number == cmd.From })
			if i < 0 {
				return problem(409, "历史版本已变化")
			}
			cmd.Site = h.Published[i].Site
		}
		preview, e := cmd.Site.project(r.Host, s.options.Advertise)
		if e != nil {
			return e
		}
		preview.Portal = s.appEnabled("commerce")
		preview.Status = s.siteStatus(tx)
		proof := memberHash([]any{session, cmd.Version, cmd.From, cmd.Site})
		switch cmd.Action {
		case "preview":
			result = map[string]any{"proof": proof, "home": preview, "enabled": cmd.Site.Enabled, "pages": cmd.Site.Pages}
			return nil
		case "publish":
			if cmd.Proof == "" || !identity.Matches(proof, cmd.Proof) {
				return problem(409, "请重新预览当前内容和可见角色")
			}
			v := siteRelease{At: time.Now().Unix(), Site: cmd.Site, Number: h.Version + 1}
			h.Published = append([]siteRelease{v}, h.Published...)
			h.Published = h.Published[:min(len(h.Published), 10)]
		case "draft":
			if cmd.From != 0 {
				return problem(422, "请选择当前草稿")
			}
		default:
			return problem(422, "无效的首页操作")
		}
		h.Draft = cmd.Site
		h.Version++
		if e = persist.Save(tx, siteKey, h); e != nil {
			return e
		}
		active = h
		result = map[string]uint64{"version": h.Version}
		return audit(tx, "admin", "website_"+cmd.Action, cmd.Site.Layout)
	})
	if e == nil && cmd.Action == "publish" {
		s.site.set(active)
	}
	return result, e
}
func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /site", func(*http.Request) (any, error) { return loadSite(s.db) })
		s.adminRoute(m, "POST /site", s.siteWrite)
		m.HandleFunc("GET /pages/{audience}/{id}", s.siteVisit)
		m.HandleFunc("GET /api/v2/public/home", func(w http.ResponseWriter, r *http.Request) {
			v := s.site.active.Load()
			if v == nil || !v.Site.Enabled {
				write(w, nil, problem(404, "公开首页未启用"))
				return
			}
			out := v.home
			out.WidgetsRevision = s.widgetRevision(nil, "public")
			out.Portal = s.appEnabled("commerce")
			out.Status = s.siteStatus(s.db)
			write(w, out, nil)
		})
	}})
}
