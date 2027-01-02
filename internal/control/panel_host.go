package control

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The HTTPS binding is a machine-local decision. Never inherit it from
// an imported database or allow a browser to supply a path or bind IP.
type panelBinding struct {
	Grant   string `json:"grant,omitempty"`
	Origin  string `json:"origin"`
	Port    int    `json:"port"`
	Upload  string `json:"upload,omitempty"`
	Builtin bool   `json:"builtin,omitempty"`
	// Uncommitted leaf. Confirmed built-in leaves live in auth, preserving
	// the regular renewal, installation, backup and handoff paths.
	Self string `json:"-"`
}

type panelTrial struct {
	next            panelBinding
	pin, digest, id string
	deadline        time.Time
}

// PanelHost survives database reopens, but only an explicitly accepted
// binding survives process restart. A trial cannot strand a cold boot.
type PanelHost struct {
	setupLogin struct {
		session, pin, job string
		expiry, verified  time.Time
	}
	root       string
	setupPorts updateIntent
	base       Options
	addr       string
	saved      panelBinding
	trial      *panelTrial
	reserved   net.Listener
}

func NewPanelHost(base Options, addr string) (*PanelHost, error) {
	root := base.DataDir
	dir, err := installationDir(root)
	if err != nil {
		return nil, err
	}
	base.DataDir = dir
	h := &PanelHost{base: base, addr: addr, root: root}
	path := h.path()
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 128<<10 {
		return nil, errors.New("请检查私有文件 panel-https.json")
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &h.saved) != nil || !h.bootstrapAllowed(h.saved) {
		return nil, errors.New("panel-https.json 与本机授权不符，请检查管理入口和端口，或停服后移走该文件恢复启动配置")
	}
	return h, nil
}
func (h *PanelHost) path() string { return filepath.Join(h.base.DataDir, "panel-https.json") }
func (h *PanelHost) Close() {
	if h.reserved != nil {
		h.reserved.Close()
		h.reserved = nil
	}
	if h.trial != nil && h.trial.next.Upload != h.saved.Upload {
		h.cleanUpload(h.trial.next.Upload)
	}
	h.trial = nil
}
func (h *PanelHost) origins(extra ...panelAccess) []string {
	origins := []string{}
	add := func(x string) {
		if spec.ValidManagementEndpoint(x) && !slices.Contains(origins, x) {
			origins = append(origins, x)
		}
	}
	add(h.base.Advertise)
	for _, x := range strings.Split(os.Getenv("HOPAXIS_MANAGEMENT_ORIGINS"), ",") {
		add(strings.TrimSpace(x))
	}
	for _, set := range extra {
		for _, x := range set.origins {
			add(x)
		}
	}
	ip, _, _ := net.SplitHostPort(h.addr)
	if h.base.Advertise == "" && net.ParseIP(ip).IsLoopback() {
		// An explicit local origin list must never grow from a web-selected port.
		if os.Getenv("HOPAXIS_MANAGEMENT_ORIGINS") != "" {
			extra = nil
		}
		for _, port := range h.ports(extra...) {
			add("https://" + net.JoinHostPort(ip, strconv.Itoa(port)))
		}
	}
	return origins
}
func (h *PanelHost) ports(extra ...panelAccess) []int {
	_, p, _ := net.SplitHostPort(h.addr)
	n, _ := strconv.Atoi(p)
	ports := []int{n}
	for _, v := range strings.Split(os.Getenv("HOPAXIS_PANEL_PORTS"), ",") {
		if i, e := strconv.Atoi(strings.TrimSpace(v)); e == nil && i >= 1024 && i <= 65535 && !slices.Contains(ports, i) {
			ports = append(ports, i)
		}
	}
	for _, set := range extra {
		for _, x := range set.ports {
			if !slices.Contains(ports, x) {
				ports = append(ports, x)
			}
		}
	}
	return ports
}
func (h *PanelHost) allowed(b panelBinding, extra ...panelAccess) bool {
	return b.Port > 0 && b.Port <= 65535 && slices.Contains(h.ports(extra...), b.Port) && slices.Contains(h.origins(extra...), b.Origin) && (b.Upload == "" || !b.Builtin && panelUploadID.MatchString(b.Upload))
}
func (h *PanelHost) bind(port int) string {
	host, _, _ := net.SplitHostPort(h.addr)
	return net.JoinHostPort(host, strconv.Itoa(port))
}
func (h *PanelHost) save(b panelBinding) error {
	raw, e := json.Marshal(b)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(h.base.DataDir, ".panel-https-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
	if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
		return e
	}
	if e = os.Rename(f.Name(), h.path()); e != nil {
		return e
	}
	b.Self = ""
	h.saved = b
	if e = syncDirectory(h.base.DataDir); e != nil {
		log.Print("管理入口已更改，但目录同步失败，请检查存储并核对 panel-https.json")
	}
	return nil
}

// Open holds only one primary at a time. A failed trial automatically
// reopens the last committed address, without modifying startup options.
func (h *PanelHost) Open() (*Server, net.Listener, *PanelSession, error) {
	for {
		s, l, p, e := h.open()
		if e == nil || h.trial == nil {
			return s, l, p, e
		}
		log.Print("试用管理入口启动失败，已撤销并恢复原入口")
		h.Close()
	}
}

func (h *PanelHost) open() (*Server, net.Listener, *PanelSession, error) {
	b := h.saved
	if h.trial != nil {
		b = h.trial.next
	}
	o, addr := h.base, h.addr
	if b.Port != 0 {
		if !h.bootstrapAllowed(b) {
			return nil, nil, nil, errors.New("管理地址或端口授权已改变")
		}
		o.Advertise, addr = b.Origin, h.bind(b.Port)
		if b.Upload != "" {
			if err := h.uploadOptions(&o, b.Upload); err != nil {
				return nil, nil, nil, err
			}
		} else if b.Builtin {
			o.CertFile, o.KeyFile = "", ""
		}
	}
	s, e := Open(o)
	if e != nil {
		return nil, nil, nil, e
	}
	if s.siteImported {
		next, err := NewPanelHost(h.base, h.addr)
		if err != nil {
			s.Close()
			return nil, nil, nil, err
		}
		if next.saved != b {
			if err = s.Close(); err != nil {
				return nil, nil, nil, err
			}
			h.saved = next.saved
			return h.open()
		}
	}
	if !s.verifyPanelGrant(b) {
		s.Close()
		return nil, nil, nil, errors.New("管理入口授权与控制器身份不一致，请核对本机确认记录")
	}
	h.base.Password = ""
	p := &PanelSession{host: h, s: s, binding: b, trial: h.trial, config: s.TLSConfig()}
	if b.Self != "" {
		pair := identity.Pair{Cert: b.Self, Key: s.auth.Server.Key}
		pair, e = s.auth.Root.RenewPanel(pair, time.Now())
		if e == nil {
			var c tls.Certificate
			if c, e = pair.TLS(); e == nil {
				p.config.Certificates = []tls.Certificate{c}
				identity.RefreshPanelTLS(p.config, s.auth.Root, time.Now)
			}
		}
	}
	if e == nil {
		var c *tls.Certificate
		c, e = p.certificate()
		if e == nil && p.trial != nil && (p.trial.pin != s.Fingerprint() || p.trial.digest != identity.Hash(string(c.Leaf.Raw)) || !time.Now().Before(p.trial.deadline)) {
			e = errors.New("试用证书已变更或已超时")
		}
	}
	if e != nil {
		s.Close()
		return nil, nil, nil, e
	}
	l := h.reserved
	h.reserved = nil
	if l == nil {
		l, e = net.Listen("tcp", addr)
	}
	if e != nil {
		s.Close()
		return nil, nil, nil, e
	}
	// Only an in-process reopen can inherit the exact one-shot approval.
	// An on-disk pending file by itself never authorizes a publication.
	if intent := h.setupPorts; intent.Ticket != "" {
		h.setupPorts = updateIntent{}
		s.resumeSetupPorts(intent)
	}
	if login := &h.setupLogin; login.session != "" {
		if _, job, err := s.db.Primary(); err == nil && job == login.job && s.fingerprint == login.pin && s.startup.Required && time.Now().Before(login.expiry) {
			s.mu.Lock()
			s.sessions[login.session] = login.expiry
			s.verified = map[string]time.Time{login.session: login.verified}
			s.mu.Unlock()
		}
		login.session = ""
	}
	p.port = l.Addr().(*net.TCPAddr).Port
	if _, port, _ := net.SplitHostPort(h.addr); b.Port == 0 && port == "0" {
		h.addr = h.bind(p.port)
	}
	return s, l, p, nil
}

type PanelSession struct {
	host    *PanelHost
	s       *Server
	binding panelBinding
	port    int
	config  *tls.Config
	trial   *panelTrial
	stopped atomic.Bool
	mu      sync.Mutex
	preview *panelPreview
	cleanup *time.Timer
}

type panelContextKey struct{}

func (s *Server) panelSession(r *http.Request) *PanelSession {
	p, _ := r.Context().Value(panelContextKey{}).(*PanelSession)
	if p == nil || p.s != s {
		return nil
	}
	return p
}

func (p *PanelSession) TLSConfig() *tls.Config { return p.config }
func (p *PanelSession) certificate() (*tls.Certificate, error) {
	if p.config.GetCertificate != nil {
		return p.config.GetCertificate(nil)
	}
	return &p.config.Certificates[0], nil
}

func (p *PanelSession) Handler() http.Handler {
	next := p.s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.stopped.Load() {
			w.Header().Set("Cache-Control", "no-store")
			write(w, nil, problem(503, "管理服务正在重开，请稍候"))
			return
		}
		if p.trial != nil && !trialRoute(r) {
			w.Header().Set("Cache-Control", "no-store")
			write(w, nil, problem(503, "管理入口试用中，请先确认或撤销"))
			return
		}
		if p.s.startup.Required && !p.allowSetupRequest(w, r) {
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v2/database/") || r.URL.Path == "/api/v2/admin/factor/setup" || r.URL.Path == "/api/v2/state" || strings.HasPrefix(r.URL.Path, "/api/v2/panel/") || strings.HasPrefix(r.URL.Path, "/api/v2/setup/") {
			r = r.WithContext(context.WithValue(r.Context(), panelContextKey{}, p))
		}
		next.ServeHTTP(w, r)
	})
}

// Keep a trial read-only apart from authentication, authenticated node
// traffic and the decision itself. Never enroll a node on a temporary pin.
func trialRoute(r *http.Request) bool {
	if r.URL.Path == "/api/v2/node/channel" {
		return false
	}
	switch r.URL.Path {
	case "/api/v2/login", "/api/v2/logout", "/api/v2/panel/decision", "/api/v2/node/exchange", "/api/v2/node/renew", "/api/v2/node/origin":
		return true
	}
	return r.Method == "GET" || r.Method == "HEAD"
}

func (p *PanelSession) WatchExpiry() func() {
	if p.trial == nil {
		return func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.clearPreview()
		}
	}
	done := make(chan struct{})
	timer := time.AfterFunc(time.Until(p.trial.deadline), func() {
		defer close(done)
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.stopped.Load() {
			return
		}
		d := &p.s.database
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.closing {
			_ = audit(p.s.db, "system", "panel_timeout", p.trial.next.Origin)
			p.host.Close()
			p.restart()
		}
	})
	return func() {
		if !timer.Stop() {
			<-done
		}
	}
}

// Caller holds the database task lock. Publishing closing under that
// lock prevents a competing primary switch from reusing this channel.
func (p *PanelSession) restart() {
	d := &p.s.database
	p.stopped.Store(true)
	d.closing = true
	p.s.mu.Lock()
	clear(p.s.sessions)
	p.s.mu.Unlock()
	close(d.restart)
}
func (p *PanelSession) available() error {
	d := &p.s.database
	if d.closing || d.busy || d.uploading || d.restart == nil || p.stopped.Load() {
		return problem(409, "请在标准控制器上操作，等待主库任务结束")
	}
	return nil
}

func samePanelHost(host, origin string) bool {
	u, e := url.Parse(origin)
	if e != nil {
		return false
	}
	return strings.EqualFold(host, u.Host) ||
		(u.Port() == "443" && strings.EqualFold(host, strings.TrimSuffix(u.Host, ":443"))) ||
		(u.Port() == "" && strings.EqualFold(host, u.Host+":443"))
}
