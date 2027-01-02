package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// Binding an interface is local to this controller, never inherited from
// an imported main database. Explicit command-line bindings take precedence.
type nodeBinding struct {
	Enabled bool     `json:"enabled"`
	Address string   `json:"address"`
	Allow   []string `json:"allow,omitempty"`
}
type listenerConfig struct {
	Version int64       `json:"version"`
	TCP     nodeBinding `json:"tcp"`
	HTTP    nodeBinding `json:"http"`
}
type listenerState struct {
	nodeBinding
	Active bool   `json:"active"`
	Locked bool   `json:"locked"`
	Count  int    `json:"connections"`
	RX     uint64 `json:"rx"`
	TX     uint64 `json:"tx"`
}

func (v listenerState) activeAddress() string {
	if v.Active {
		return v.Address
	}
	return ""
}

type listenersView struct {
	Docker    *dockerListeners `json:"docker,omitempty"`
	Version   int64            `json:"version"`
	PanelPort int              `json:"panel_port"`
	TCP       listenerState    `json:"tcp"`
	HTTP      listenerState    `json:"http"`
}
type listenerGroup struct {
	recovering bool
	pending    string
	candidate  bool
	deadline   time.Time
	mu         sync.Mutex
	running    bool
	port       int
	cfg        listenerConfig
	active     [2]*managedListener
	next       http.Handler
	tcpPort    atomic.Uint32
}

func (s *Server) nodeTCPPort() uint16 { return uint16(s.links.listeners.tcpPort.Load()) }

type managedListener struct {
	net.Listener
	mu      sync.Mutex
	clients map[*listenerConn]bool
	allow   []netip.Prefix
	rx, tx  atomic.Uint64
}
type listenerConn struct {
	net.Conn
	owner *managedListener
}

func (c *listenerConn) Read(p []byte) (int, error) {
	n, e := c.Conn.Read(p)
	c.owner.rx.Add(uint64(n))
	return n, e
}
func (c *listenerConn) Write(p []byte) (int, error) {
	n, e := c.Conn.Write(p)
	c.owner.tx.Add(uint64(n))
	return n, e
}
func (c *listenerConn) Close() error {
	c.owner.mu.Lock()
	delete(c.owner.clients, c)
	c.owner.mu.Unlock()
	return c.Conn.Close()
}
func (l *managedListener) accepts(c net.Conn) bool {
	a, ok := c.RemoteAddr().(*net.TCPAddr)
	return ok && (len(l.allow) == 0 || slices.ContainsFunc(l.allow, func(p netip.Prefix) bool { return p.Contains(a.AddrPort().Addr().Unmap()) }))
}
func (l *managedListener) Accept() (net.Conn, error) {
	for {
		raw, e := l.Listener.Accept()
		if e != nil {
			return nil, e
		}
		l.mu.Lock()
		if l.clients != nil && l.accepts(raw) {
			c := &listenerConn{raw, l}
			l.clients[c] = true
			l.mu.Unlock()
			return c, nil
		}
		l.mu.Unlock()
		raw.Close()
	}
}
func (l *managedListener) restrict(allow []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.allow = nil
	for _, v := range allow {
		l.allow = append(l.allow, netip.MustParsePrefix(v))
	}
	for c := range l.clients {
		if !l.accepts(c) {
			_ = c.Conn.Close()
		}
	}
}
func (l *managedListener) Close() error {
	e := l.Listener.Close()
	l.mu.Lock()
	defer l.mu.Unlock()
	for c := range l.clients {
		_ = c.Conn.Close()
	}
	l.clients = nil
	return e
}
func (g *listenerGroup) stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, l := range g.active {
		if l != nil {
			_ = l.Close()
			g.active[i] = nil
		}
	}
	g.tcpPort.Store(0)
	g.running = false
}
func (s *Server) listenerFile() string {
	return filepath.Join(s.options.DataDir, "node-listeners.json")
}
func (s *Server) bindings(c listenerConfig) [2]nodeBinding {
	b := [2]nodeBinding{c.TCP, c.HTTP}
	for i, address := range []string{s.options.NodeTCP, s.options.NodeHTTP} {
		if address != "" {
			b[i] = nodeBinding{Enabled: true, Address: address}
		}
	}
	return b
}
func (s *Server) listenerView() listenersView {
	g := &s.links.listeners
	g.mu.Lock()
	defer g.mu.Unlock()
	out := listenersView{Version: g.cfg.Version, PanelPort: g.port, Docker: s.dockerListeners()}
	if out.Docker != nil && g.pending != "" {
		out.Docker.Busy = true
	}
	for i, b := range s.bindings(g.cfg) {
		v := listenerState{nodeBinding: b, Locked: []string{s.options.NodeTCP, s.options.NodeHTTP}[i] != ""}
		base := g.port
		if out.Docker != nil && out.Docker.Panel != 0 {
			base = int(out.Docker.Panel)
		}
		if v.Address == "" && base+i+1 <= 65535 {
			v.Address = net.JoinHostPort([]string{"0.0.0.0", "127.0.0.1"}[i], strconv.Itoa(base+i+1))
		}
		if l := g.active[i]; l != nil {
			l.mu.Lock()
			v.Active = l.clients != nil
			v.Count = len(l.clients)
			l.mu.Unlock()
			v.RX, v.TX = l.rx.Load(), l.tx.Load()
			v.Address = l.Addr().String()
		}
		if i == 0 {
			out.TCP = v
		} else {
			out.HTTP = v
		}
	}
	return out
}

func (b *nodeBinding) normalize() error {
	if !b.Enabled && b.Address == "" && len(b.Allow) == 0 {
		return nil
	}
	a, e := netip.ParseAddrPort(strings.TrimSpace(b.Address))
	if e != nil || a.Addr().Zone() != "" || a.Addr().Is4In6() || a.Addr().IsMulticast() || a.Port() == 0 {
		return problem(422, "请填写本机 IPv4 或 IPv6 地址和 1–65535 端口")
	}
	b.Address = a.String()
	if len(b.Allow) > 128 {
		return problem(422, "每项监听最多允许 128 个来源")
	}
	for i, src := range b.Allow {
		src = strings.TrimSpace(src)
		if ip, e := netip.ParseAddr(src); e == nil && ip.Zone() == "" {
			src = netip.PrefixFrom(ip, ip.BitLen()).String()
		}
		p, e := netip.ParsePrefix(src)
		if e != nil || p.Addr().Is4In6() || p.Addr().IsMulticast() || p.Addr().Is4() != a.Addr().Is4() || p.Masked() != p {
			return problem(422, "来源需为同一地址族的 IP 或规范 CIDR 网络段")
		}
		b.Allow[i] = p.String()
	}
	slices.Sort(b.Allow)
	b.Allow = slices.Compact(b.Allow)
	return nil
}
func (s *Server) bindNodes(i int, b nodeBinding) (*managedListener, error) {
	network := "tcp"
	if []string{s.options.NodeTCP, s.options.NodeHTTP}[i] == "" {
		if netip.MustParseAddrPort(b.Address).Addr().Is4() {
			network = "tcp4"
		} else {
			network = "tcp6"
		}
	}
	raw, err := net.Listen(network, b.Address)
	if err != nil {
		return nil, problem(409, "无法绑定 "+b.Address+"，请检查本机地址、端口占用和权限")
	}
	l := &managedListener{Listener: raw, clients: map[*listenerConn]bool{}}
	l.restrict(b.Allow)
	return l, nil
}
func (s *Server) serveNodes(l *managedListener, i int, next http.Handler) {
	if i == 1 {
		srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.upgradeSecure(w, r, next) })}
		_ = srv.Serve(l)
		return
	}
	for {
		raw, e := l.Accept()
		if e != nil {
			if errors.Is(e, net.ErrClosed) {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		ctx, slot := s.channels.enter(time.Now())
		if slot == nil {
			raw.Close()
			continue
		}
		go s.serveSecure(context.WithValue(ctx, secureModeKey{}, "tcp"), slot, raw, next)
	}
}
func (s *Server) activateListeners(cfg listenerConfig, next [2]*managedListener) {
	g := &s.links.listeners
	g.cfg = cfg
	for i, b := range s.bindings(cfg) {
		old := g.active[i]
		if old == next[i] {
			if old != nil {
				old.restrict(b.Allow)
			}
			continue
		}
		if old != nil {
			_ = old.Close()
		}
		g.active[i] = next[i]
		if next[i] != nil {
			go s.serveNodes(next[i], i, g.next)
		}
	}
	if next[0] == nil {
		g.tcpPort.Store(0)
	} else {
		g.tcpPort.Store(uint32(next[0].Addr().(*net.TCPAddr).Port))
	}
}

func (s *Server) StartNodeListeners(port ...int) (func(), error) {
	g := &s.links.listeners
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running {
		return nil, errors.New("节点监听已启动")
	}
	g.port = 9800
	if len(port) > 0 {
		g.port = port[0]
	}
	var cfg listenerConfig
	if raw, e := os.ReadFile(s.listenerFile()); e == nil {
		if len(raw) > 65536 || json.Unmarshal(raw, &cfg) != nil || cfg.TCP.normalize() != nil || cfg.HTTP.normalize() != nil {
			return nil, errors.New("请检查本机 node-listeners.json 配置")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	if e := s.loadListenerStage(&cfg); e != nil {
		return nil, e
	}
	var next [2]*managedListener
	for i, b := range s.bindings(cfg) {
		if !b.Enabled {
			continue
		}
		l, e := s.bindNodes(i, b)
		if e != nil {
			// A stale UI-managed address must never block access to the panel.
			if []string{s.options.NodeTCP, s.options.NodeHTTP}[i] == "" {
				continue
			}
			for _, prev := range next {
				if prev != nil {
					prev.Close()
				}
			}
			return nil, e
		}
		next[i] = l
	}
	g.next = s.Handler()
	g.running = true
	s.activateListeners(cfg, next)
	return g.stop, nil
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /security/listeners", func(r *http.Request) (any, error) {
			if !s.primaryAdmin(r) {
				return nil, problem(403, "仅主管理员可以管理节点监听")
			}
			return s.listenerView(), nil
		})
		s.adminRoute(m, "POST /security/listeners", s.changeListeners)
	}})
}

type listenerChange struct {
	Version   int64                  `json:"version"`
	TCP       *nodeBinding           `json:"tcp"`
	HTTP      *nodeBinding           `json:"http"`
	Interrupt bool                   `json:"interrupt"`
	Ports     *updatecenter.PortPlan `json:"ports"`
	Rebuild   bool                   `json:"rebuild"`
}

func (s *Server) changeListeners(r *http.Request) (any, error) {
	var cmd struct {
		lifecycleApproval
		listenerChange
	}
	if e := decode(r, &cmd); e != nil {
		return nil, e
	}
	return s.applyListeners(cmd.listenerChange, nil, func(apply func(*sql.Tx) error, commit func()) error {
		return s.approveLifecycle(r, cmd.lifecycleApproval, apply, commit)
	})
}

// Both paths reserve sockets before committing. The wizard commits the
// password, settings and authorization to publish in the same transaction.
func (s *Server) applyListeners(cmd listenerChange, first *PanelHost, authorize func(func(*sql.Tx) error, func()) error) (any, error) {
	g := &s.links.listeners
	var next [2]*managedListener
	var staged []*managedListener
	var cfg listenerConfig
	var temp string
	var intent updateIntent
	var queued error
	locked := false
	defer func() {
		if locked {
			g.mu.Unlock()
		}
		for _, l := range staged {
			_ = l.Close()
		}
		if temp != "" {
			_ = os.Remove(temp)
		}
	}()
	// Serialize with shutdown inside the authenticated transaction. Reserve
	// new sockets first; no old listener is closed before approval commits.
	err := authorize(func(tx *sql.Tx) error {
		g.mu.Lock()
		locked = true
		if !g.running || g.pending != "" || cmd.Version != g.cfg.Version {
			return problem(409, "监听设置已更新，请刷新")
		}
		cfg = g.cfg
		cfg.Version++
		for i, item := range []*nodeBinding{cmd.TCP, cmd.HTTP} {
			if item == nil {
				continue
			}
			if []string{s.options.NodeTCP, s.options.NodeHTTP}[i] != "" {
				return problem(409, "启动参数固定的监听请在主机上修改")
			}
			if e := item.normalize(); e != nil {
				return e
			}
			if i == 0 {
				cfg.TCP = *item
			} else {
				cfg.HTTP = *item
			}
		}
		old := s.bindings(g.cfg)
		for i, b := range s.bindings(cfg) {
			if old[i].Enabled && (!b.Enabled || old[i].Address != b.Address || !slices.Equal(b.Allow, old[i].Allow)) && !cmd.Interrupt {
				return problem(409, "更改可能中断已连接节点和中继，请核对后确认")
			}
			if !b.Enabled {
				continue
			}
			if old[i].Address == b.Address && g.active[i] != nil {
				next[i] = g.active[i]
				continue
			}
			l, e := s.bindNodes(i, b)
			if e != nil {
				return e
			}
			staged = append(staged, l)
			next[i] = l
		}
		var err error
		intent, err = s.planListeners(tx, cfg, cmd.Ports, cmd.Rebuild)
		if err != nil {
			return err
		}
		var data any = cfg
		if intent.Ticket != "" {
			data = listenerStage{ID: intent.Ticket, Ports: intent.Ports, listenerConfig: cfg}
			if err := audit(tx, "admin", "docker_ports", fmt.Sprintf("%s TCP %d HTTP %d", intent.Ticket, intent.Ports.TCP, intent.Ports.HTTP)); err != nil {
				return err
			}
		}
		raw, e := json.Marshal(data)
		if e != nil {
			return e
		}
		f, e := os.CreateTemp(s.options.DataDir, ".node-listeners-*")
		if e != nil {
			return e
		}
		temp = f.Name()
		_, e = f.Write(raw)
		if e == nil {
			e = f.Sync()
		}
		if e = errors.Join(e, f.Close()); e != nil {
			return e
		}
		return audit(tx, "admin", "node_listeners", fmt.Sprintf("v%d TCP %t %s HTTP %t %s", cfg.Version, cfg.TCP.Enabled, cfg.TCP.Address, cfg.HTTP.Enabled, cfg.HTTP.Address))
	}, func() {
		if intent.Ticket == "" {
			return
		}
		if e := os.Rename(temp, s.stageFile()); e != nil {
			queued = e
			return
		}
		temp = ""
		if first != nil {
			// A password change necessarily reopens the Server. Do not submit
			// before the new in-process instance can acknowledge the supervisor.
			first.setupPorts = intent
			g.pending = intent.Ticket
			g.deadline = intent.Expires
			return
		}
		queued = updatecenter.SubmitPorts(s.options.UpdateBridge, s.options.Version, intent.Ticket, intent.Generation, intent.Ports)
		if queued != nil {
			_ = os.Remove(s.stageFile())
			return
		}
		s.updates.approved = intent
		g.pending = intent.Ticket
		g.deadline = intent.Expires
	})
	if err != nil {
		return nil, err
	}
	if queued != nil {
		return nil, problem(409, "端口变更未提交，请检查更新服务并刷新")
	}
	if intent.Ticket != "" {
		g.mu.Unlock()
		locked = false
		return s.listenerView(), nil
	}
	if e := os.Rename(temp, s.listenerFile()); e != nil {
		return nil, problem(500, "监听配置未能保存，已保留原监听")
	}
	temp = ""
	s.activateListeners(cfg, next)
	staged = nil
	g.mu.Unlock()
	locked = false
	return s.listenerView(), nil
}
