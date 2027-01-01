package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const maxPluginScopes = 512

type pluginScope struct {
	Action  string `json:"action"`
	Node    string `json:"node,omitempty"`
	Service string `json:"service,omitempty"`
}
type pluginBinding struct {
	pluginTarget
	pluginScope
	Revision string `json:"revision"`
}
type pluginConsent struct {
	pluginBinding
	Allow   *bool `json:"allow"`
	Confirm bool  `json:"confirm"`
}
type pluginGrant struct {
	pluginScope
	Identity string
	Shape    string
}
type pluginTrust struct {
	Revision  string
	Digest    string
	Publisher string
	Grants    []pluginGrant
}
type pluginService struct {
	ID       string `json:"id"`
	Node     string `json:"node"`
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
}
type pluginPermissions struct {
	pluginTarget
	Revision       string              `json:"revision"`
	RepositoryHost string              `json:"repository_host,omitempty"`
	RepositoryPin  string              `json:"repository_pin,omitempty"`
	Declarations   []plugins.Operation `json:"operations"`
	Granted        []pluginScope       `json:"granted"`
	Stale          []pluginScope       `json:"stale"`
	Nodes          []string            `json:"nodes"`
	Services       []pluginService     `json:"services"`
}
type pluginOperationReview struct {
	pluginScope
	Review   string    `json:"review"`
	Expires  time.Time `json:"expires"`
	Revision int64     `json:"catalog_revision"`
	Changes  []string  `json:"changes,omitempty"`
}
type pluginRun struct {
	Review  string `json:"review"`
	Confirm bool   `json:"confirm"`
}

func (p pluginItem) trustKey() string     { return "plugin.operations/v1/" + p.Source + "/" + p.ID }
func (p pluginItem) target() pluginTarget { return pluginTarget{p.ID, p.Source, p.SHA256} }
func (p pluginItem) publisher(db persist.DB) (string, error) {
	signed, err := loadRemotePlugins(db)
	if err != nil {
		return "", err
	}
	cfg := configuredPluginCatalogs(db)
	if cfg.err != nil {
		return "", problem(409, "签名来源配置无效，请先修复")
	}
	mark, hasMark := signed.signer(p)
	source := cfg.lookup(signed, p.Source)
	if source == nil && !hasMark && cfg.byID[p.Source] == nil {
		return "offline", nil
	}
	if source == nil || !hasMark || mark.Source != p.Source || mark.Fingerprint != source.Fingerprint() {
		return "", problem(409, "签名来源已变化，请重新验签并复核权限")
	}
	return mark.Fingerprint, nil
}
func (p pluginItem) trust(db persist.DB) (pluginTrust, error) {
	var state pluginTrust
	err := persist.Load(db, p.trustKey(), &state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return state, err
	}
	if len(state.Grants) > maxPluginScopes {
		return state, problem(409, "插件授权记录异常")
	}
	return state, nil
}

func resetPluginTrust(tx *sql.Tx, p pluginItem) error {
	if e := saveSidebar(tx, p, nil); e != nil {
		return e
	}
	if e := resetWidget(tx, p.ID); e != nil {
		return e
	}
	if p.ID == ingressPlugin {
		if e := revokeIngress(tx, ""); e != nil {
			return e
		}
	}
	if len(p.Operations) == 0 {
		return nil
	}
	return persist.Save(tx, p.trustKey(), pluginTrust{Revision: identity.Random(), Digest: p.SHA256})
}
func (s *Server) operationItem(tx *sql.Tx, target pluginTarget) (pluginItem, error) {
	p, e := installedPlugin(tx, target.ID)
	if e != nil {
		return p, e
	}
	if !p.Enabled || p.target() != target || len(p.Operations) == 0 {
		return p, problem(409, "插件已停用或安装版本已变化")
	}
	if e = s.checkPluginRuntime(tx, p); e != nil {
		return p, e
	}
	return p, nil
}
func (q pluginScope) task() bool {
	return q.Action == plugins.NodeInformation || q.Action == plugins.NodeTCP
}
func (q pluginScope) panel() bool {
	return q.Action == plugins.CrispWidget || q.Action == plugins.LiveWidget
}
func (q pluginScope) service() bool { return strings.HasPrefix(q.Action, "service.") }
func (q pluginScope) description() string {
	return strings.TrimSpace(q.Action + " " + q.Node + " " + q.Service)
}
func (q pluginScope) actor(id string) string { return "plugin:" + id + ":" + q.Action }

func operationTemplates(c spec.Catalog) map[string]spec.Template {
	templates := map[string]spec.Template{}
	for _, t := range c.Templates {
		// A plugin grant for one host can never implicitly control a
		// shared relay, a merchant mapping or a different entry.
		if len(t.Paths) != 1 || t.EntryGroup != "" || t.ExitGroup != "" || t.Policy != nil || t.Driver != "native" || t.WireGuard != "" || t.Paths[0].Mapping != "" || len(t.Paths[0].Hops)+len(t.Paths[0].HopCandidates) != 0 {
			continue
		}
		templates[t.ID] = t
	}
	return templates
}
func operationService(c spec.Catalog, q pluginScope) (int, string, error) {
	templates := operationTemplates(c)
	for i, item := range c.Services {
		if item.ID != q.Service {
			continue
		}
		t, ok := templates[item.TemplateID]
		if !ok || item.Owner != "" || item.Self != nil || t.Paths[0].Entry != q.Node {
			break
		}
		// Pausing, resuming and requesting a listener restart do not
		// change the authorized target. Any other edit requires review.
		item.Disabled = false
		item.RestartToken = ""
		raw, e := json.Marshal(struct {
			Rule     spec.Service
			Template spec.Template
		}{item, t})
		if e != nil {
			return -1, "", e
		}
		return i, identity.Hash(string(raw)), nil
	}
	return -1, "", problem(403, "仅允许所选节点上的普通单入口内置线路")
}
func pluginSeal(db persist.DB, c spec.Catalog, q pluginScope) (pluginGrant, error) {
	grant := pluginGrant{pluginScope: q}
	if q.panel() || q.Action == plugins.CatalogCheck {
		if q.Node != "" || q.Service != "" {
			return grant, problem(422, "页面组件不接受节点或线路")
		}
		return grant, nil
	}
	if q.Node == "" || len(q.Node) > 96 || q.service() != (q.Service != "") {
		return grant, problem(422, "请核对节点和线路范围")
	}
	node, ok := getNode(c, q.Node)
	if !ok {
		return grant, problem(404, "节点不存在")
	}
	key, e := managementNodeKey(db, q.Node)
	if e != nil {
		return grant, e
	}
	if key == "" {
		return grant, problem(409, "节点尚未登记")
	}
	grant.Identity = key
	if q.service() {
		_, shape, e := operationService(c, q)
		if e != nil {
			return grant, e
		}
		host, e := json.Marshal(node)
		if e != nil {
			return grant, e
		}
		grant.Shape = identity.Hash(shape + string(host))
	}
	return grant, nil
}
func checkPluginTrust(db persist.DB, p pluginItem, state pluginTrust, q pluginScope, cur spec.Catalog) error {
	if !p.Enabled || !p.Declares(q.Action) || state.Digest != p.SHA256 {
		return problem(403, "操作未声明或尚未信任")
	}
	signer, e := p.publisher(db)
	if e != nil {
		return e
	}
	if state.Publisher != signer {
		return problem(403, "来源已更新，请重新核对权限")
	}
	if !slices.ContainsFunc(state.Grants, func(g pluginGrant) bool { return g.pluginScope == q }) {
		return problem(403, "目标不在当前信任范围")
	}
	grant, e := pluginSeal(db, cur, q)
	if e != nil {
		return e
	}
	if q.Action == plugins.CatalogCheck {
		remote, e := pluginPublisherRemote(db, p)
		if e != nil {
			return e
		}
		grant.Shape = remote.EndpointPin()
	}
	if !slices.Contains(state.Grants, grant) {
		return problem(403, "目标或身份不在当前信任范围")
	}
	return nil
}
func (s *Server) requirePluginBinding(tx *sql.Tx, b pluginBinding, cur snapshot) (pluginItem, error) {
	p, e := s.operationItem(tx, b.pluginTarget)
	if e != nil {
		return p, e
	}
	state, e := p.trust(tx)
	if e != nil {
		return p, e
	}
	if b.Revision == "" || b.Revision != state.Revision {
		return p, problem(409, "插件权限已变化，请重新核对")
	}
	return p, checkPluginTrust(tx, p, state, b.pluginScope, cur.Catalog)
}
func (s *Server) pluginPermissions(target pluginTarget) (pluginPermissions, error) {
	var out pluginPermissions
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Update(func(tx *sql.Tx) error {
		p, e := s.operationItem(tx, target)
		if e != nil {
			return e
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		st, e := p.trust(tx)
		if e != nil {
			return e
		}
		out = pluginPermissions{pluginTarget: target, Revision: st.Revision, Declarations: p.Operations, Granted: []pluginScope{}, Stale: []pluginScope{}, Nodes: []string{}, Services: []pluginService{}}
		if p.Declares(plugins.CatalogCheck) {
			if remote, e := pluginPublisherRemote(tx, p); e == nil {
				out.RepositoryHost = remote.Host()
				out.RepositoryPin = remote.EndpointPin()
			}
		}
		for _, g := range st.Grants {
			if e = checkPluginTrust(tx, p, st, g.pluginScope, cur.Catalog); e == nil {
				out.Granted = append(out.Granted, g.pluginScope)
			} else {
				out.Stale = append(out.Stale, g.pluginScope)
			}
		}
		for _, host := range cur.Catalog.Nodes {
			out.Nodes = append(out.Nodes, host.ID)
		}
		templates := operationTemplates(cur.Catalog)
		for _, v := range cur.Catalog.Services {
			if t, ok := templates[v.TemplateID]; ok && v.Owner == "" && v.Self == nil {
				out.Services = append(out.Services, pluginService{v.ID, t.Paths[0].Entry, v.Name, v.Disabled})
			}
		}
		return nil
	})
	return out, err
}
func (s *Server) changePluginTrust(cmd pluginConsent) error {
	if cmd.Allow == nil || !cmd.Confirm || cmd.Revision == "" {
		return problem(422, "请明确确认本项插件权限")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		p, e := s.operationItem(tx, cmd.pluginTarget)
		if e != nil {
			return e
		}
		if !p.Declares(cmd.Action) {
			return problem(403, "插件未声明该操作")
		}
		state, e := p.trust(tx)
		if e != nil {
			return e
		}
		if cmd.Revision != state.Revision || state.Digest != p.SHA256 {
			return problem(409, "插件权限已变化，请重新核对")
		}
		desired := cmd.pluginScope
		index := slices.IndexFunc(state.Grants, func(g pluginGrant) bool { return g.pluginScope == desired })
		action := "plugin_revoke"
		if *cmd.Allow {
			signer, e := p.publisher(tx)
			if e != nil {
				return e
			}
			if state.Publisher != signer {
				state.Grants = nil
				state.Publisher = signer
				index = -1
			}
			cur, e := current(tx)
			if e != nil {
				return e
			}
			grant, e := pluginSeal(tx, cur.Catalog, desired)
			if e != nil {
				return e
			}
			if cmd.Action == plugins.CatalogCheck {
				remote, e := pluginPublisherRemote(tx, p)
				if e != nil {
					return e
				}
				grant.Shape = remote.EndpointPin()
			}
			if index < 0 {
				if len(state.Grants) >= maxPluginScopes {
					return problem(409, "插件授权项已满，请先撤销未使用项")
				}
				state.Grants = append(state.Grants, grant)
			} else {
				state.Grants[index] = grant
			}
			action = "plugin_trust"
		} else {
			if index < 0 {
				return problem(404, "未找到该项信任")
			}
			state.Grants = slices.Delete(state.Grants, index, index+1)
			if cmd.panel() {
				if e = resetWidget(tx, p.ID); e != nil {
					return e
				}
			}
			if cmd.Action == plugins.IngressPolicy {
				if e = revokeIngress(tx, cmd.Node); e != nil {
					return e
				}
			}
			if cmd.task() {
				if _, e = tx.Exec("UPDATE plugin_jobs SET status='cancelled' WHERE plugin=? AND status='pending' AND (?='' OR node=?)", p.ID, cmd.Node, cmd.Node); e != nil {
					return e
				}
			}
		}
		state.Revision = identity.Random()
		if e = persist.Save(tx, p.trustKey(), state); e != nil {
			return e
		}
		return audit(tx, "admin", action, p.reference()+" "+desired.description())
	})
}

func (s *Server) pluginOperationRead(req pluginBinding) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var output any
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		p, e := s.requirePluginBinding(tx, req, cur)
		if e != nil {
			return e
		}
		node, e := status(tx, req.Node)
		if e != nil {
			return e
		}
		switch req.Action {
		case plugins.HostTraffic:
			output = map[string]any{"online": node.Online, "last_seen": node.LastSeen, "revision": node.Revision, "rx_rate": node.RXRate, "tx_rate": node.TXRate}
		case plugins.HostStatus:
			output = map[string]any{"online": node.Online, "last_seen": node.LastSeen, "revision": node.Revision, "healthy": node.Online && !node.Diverged && node.Error == ""}
		case plugins.ServiceStatus:
			index, _, e := operationService(cur.Catalog, req.pluginScope)
			if e != nil {
				return e
			}
			v := cur.Catalog.Services[index]
			active := false
			for _, route := range cur.Plan.Routes {
				if route.Entry == req.Node && route.ServiceID == v.ID {
					active = true
					break
				}
			}
			output = map[string]any{"service": v.ID, "disabled": v.Disabled, "assigned": active, "online": node.Online, "revision": cur.Revision}
		default:
			return problem(403, "该操作不能通过读取接口执行")
		}
		return audit(tx, "admin", "plugin_read", p.reference()+" "+req.description())
	})
	return output, err
}

func (s *Server) pluginOperationPreview(req pluginBinding, session string) (pluginOperationReview, error) {
	var cur snapshot
	result := pluginOperationReview{pluginScope: req.pluginScope, Expires: time.Now().UTC().Add(2 * time.Minute)}
	s.mu.Lock()
	e := s.db.Update(func(tx *sql.Tx) error {
		var err error
		cur, err = current(tx)
		if err != nil {
			return err
		}
		if _, err = s.requirePluginBinding(tx, req, cur); err != nil {
			return err
		}
		st, err := status(tx, req.Node)
		if err != nil {
			return err
		}
		if !st.Online || st.Diverged {
			return problem(409, "请选择已同步的在线节点")
		}
		if req.task() && !slices.Contains(st.Drivers, spec.PluginFeature) {
			return problem(409, "节点尚未支持此动作")
		}
		return nil
	})
	s.mu.Unlock()
	if e != nil {
		return result, e
	}
	actor := req.actor(req.ID)
	result.Revision = cur.Revision
	switch req.Action {
	case plugins.ServiceRestart, plugins.ServicePause, plugins.ServiceResume:
		i, _, err := operationService(cur.Catalog, req.pluginScope)
		if err != nil {
			return result, err
		}
		v := &cur.Catalog.Services[i]
		if v.Disabled != (req.Action == plugins.ServiceResume) {
			return result, problem(409, "当前线路状态不允许此操作")
		}
		switch req.Action {
		case plugins.ServiceRestart:
			v.RestartToken = identity.Random()
		case plugins.ServicePause:
			v.Disabled = true
		case plugins.ServiceResume:
			v.Disabled = false
		}
		plan, err := s.preview(actor, cur.Revision, cur.Catalog, nil)
		if err != nil {
			return result, err
		}
		result.Review = plan.ID
		result.Changes = slices.Clone(plan.Plan.Changes)
	case plugins.NodeInformation, plugins.NodeTCP:
		result.Review = identity.Random()
	default:
		return result, problem(403, "此动作不允许通过通用预览执行")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if session == "" || !time.Now().Before(s.sessions[session]) {
		delete(s.plans, result.Review)
		return result, problem(401, "登录已过期")
	}
	planned, exists := s.plans[result.Review]
	if req.task() {
		for key, x := range s.plans {
			if time.Now().After(x.expires) {
				delete(s.plans, key)
			}
		}
		if len(s.plans) >= 128 {
			return result, problem(429, "请等待未确认预览到期")
		}
		planned = preview{actor: actor, base: cur.Revision}
	} else if !exists || planned.actor != actor {
		return result, problem(409, "预览已失效")
	}
	planned.session, planned.expires, planned.plugin = session, result.Expires, &req
	s.plans[result.Review] = planned
	return result, nil
}
func (s *Server) confirmPluginOperation(tx *sql.Tx, cur snapshot, p preview, ids []string) error {
	b := p.plugin
	if b == nil {
		return nil
	}
	item, e := s.requirePluginBinding(tx, *b, cur)
	if e != nil {
		return e
	}
	if !b.service() || len(ids) != 1 || ids[0] != b.Node {
		return problem(409, "实际执行范围超出插件信任，请使用普通编辑器")
	}
	return audit(tx, "admin", "plugin_execute", item.reference()+" "+b.description())
}

func (s *Server) pluginOperationExecute(req pluginRun, session string) (any, error) {
	if req.Review == "" || !req.Confirm {
		return nil, problem(422, "请确认本次操作")
	}
	s.mu.Lock()
	p, ok := s.plans[req.Review]
	if !ok || p.plugin == nil || p.session != session || !time.Now().Before(s.sessions[session]) || !time.Now().Before(p.expires) {
		s.mu.Unlock()
		return nil, problem(409, "确认已用、已过期或所属会话不同")
	}
	b := *p.plugin
	if !b.task() {
		s.mu.Unlock()
		job, err := s.applyInSession(p.actor, req.Review, session)
		return map[string]any{"job": job}, err
	}
	defer s.mu.Unlock()
	var c spec.PluginCommand
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if cur.Revision != p.base {
			return problem(409, "目录已变化，请重新预览")
		}
		item, e := s.requirePluginBinding(tx, b, cur)
		if e != nil {
			return e
		}
		st, e := status(tx, b.Node)
		if e != nil {
			return e
		}
		if !st.Online || st.Diverged || !slices.Contains(st.Drivers, spec.PluginFeature) {
			return problem(409, "节点不可用")
		}
		now := time.Now().UTC()
		if _, e = tx.Exec("UPDATE plugin_jobs SET status='expired' WHERE status='pending' AND expires<=?", now.Unix()); e != nil {
			return e
		}
		c = spec.PluginCommand{ID: identity.Random(), Node: b.Node, Action: spec.PluginInfo, Expires: now.Add(time.Minute)}
		if b.Action == plugins.NodeTCP {
			c.Action = spec.PluginInspect
		}
		raw, e := json.Marshal(c)
		if e != nil {
			return e
		}
		res, e := tx.Exec(`INSERT INTO plugin_jobs(id,node,plugin,digest,status,created,expires,command)
  VALUES(?,?,?,?,'pending',?,?,?) ON CONFLICT DO NOTHING`, c.ID, c.Node, item.ID, item.SHA256, now.Unix(), c.Expires.Unix(), raw)
		if e != nil {
			return e
		}
		if count, e := res.RowsAffected(); e != nil || count != 1 {
			return problem(409, "节点已有未完成插件任务")
		}
		persist.Notify(tx, "task", c.Node)
		return audit(tx, "admin", "plugin_execute", item.reference()+" "+b.description()+" "+c.ID)
	})
	if err == nil {
		delete(s.plans, req.Review)
	}
	return map[string]any{"task": c.ID}, err
}

func validPluginActionGrant(tx *sql.Tx, item pluginItem, c spec.PluginCommand) bool {
	if slices.Contains(item.Actions, c.Action) {
		return item.checkSelection(tx) == nil
	}
	action := plugins.NodeInformation
	if c.Action == spec.PluginInspect {
		action = plugins.NodeTCP
	}
	if (c.Action != spec.PluginInfo && c.Action != spec.PluginInspect) || c.Target != nil || c.IncludeBackup || c.BBRProbe || c.BBRAdvanced || c.Approval != nil || !item.Declares(action) {
		return false
	}
	state, e := item.trust(tx)
	if e != nil {
		return false
	}
	cur, e := current(tx)
	if e != nil {
		return false
	}
	return checkPluginTrust(tx, item, state, pluginScope{Action: action, Node: c.Node}, cur.Catalog) == nil
}

func pluginRollbackWarnings(db persist.DB) ([]string, error) {
	entries, e := list[plugins.Package](db, "SELECT body FROM plugin_sources ORDER BY id")
	if e != nil {
		return nil, e
	}
	var warnings []string
	for _, pkg := range entries {
		m, e := pkg.Verify()
		if e != nil {
			return nil, e
		}
		if len(m.Operations) > 0 || len(m.Assets) > 0 || slices.ContainsFunc(m.Pages, func(page plugins.Page) bool { return page.Sidebar || len(page.Assets)+len(page.Operations) > 0 }) {
			warnings = append(warnings, "请先停用和卸载操作插件并移除旧版无法解析的商店清单 "+m.ID)
		}
	}
	return warnings, nil
}

func init() {
	registerRollbackCheck("controlled-plugins", pluginRollbackWarnings)
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /plugins/market", func(*http.Request) (any, error) { return plugins.Market(), nil })
		s.adminRoute(mux, "POST /plugins/permissions", func(r *http.Request) (any, error) {
			var target pluginTarget
			if e := runtimeRequest(r, &target); e != nil {
				return nil, e
			}
			return s.pluginPermissions(target)
		})
		s.adminRoute(mux, "POST /plugins/permissions/change", func(r *http.Request) (any, error) {
			var req pluginConsent
			if e := runtimeRequest(r, &req); e != nil {
				return nil, e
			}
			return nil, s.changePluginTrust(req)
		})
		for _, path := range []string{"read", "preview", "apply"} {
			s.adminRoute(mux, "POST /plugins/operations/"+path, func(r *http.Request) (any, error) {
				if path == "apply" {
					var cmd pluginRun
					if e := runtimeRequest(r, &cmd); e != nil {
						return nil, e
					}
					return s.pluginOperationExecute(cmd, pluginSession(r))
				}
				var b pluginBinding
				if e := runtimeRequest(r, &b); e != nil {
					return nil, e
				}
				if path == "read" {
					if b.Action == plugins.CatalogCheck {
						return s.pluginCatalogCheck(r.Context(), b)
					}
					return s.pluginOperationRead(b)
				}
				return s.pluginOperationPreview(b, pluginSession(r))
			})
		}
	}})
}

// Check only this signed plugin's own catalog. GET has no request body,
// credentials, custom headers, redirects or interpolation from the manifest.
func (s *Server) pluginCatalogCheck(ctx context.Context, b pluginBinding) (any, error) {
	var remote *pluginCatalog
	var version string
	verify := func(final bool) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.db.Update(func(tx *sql.Tx) error {
			cur, e := current(tx)
			if e != nil {
				return e
			}
			p, e := s.requirePluginBinding(tx, b, cur)
			if e != nil {
				return e
			}
			source, e := pluginPublisherRemote(tx, p)
			if e != nil {
				return e
			}
			if final {
				if remote.EndpointPin() != source.EndpointPin() || remote.Fingerprint() != source.Fingerprint() {
					return problem(409, "签名来源已变化")
				}
				return audit(tx, "admin", "plugin_read", p.reference()+" "+b.description())
			}
			remote = source
			version = p.Version
			return nil
		})
	}
	if e := verify(false); e != nil {
		return nil, e
	}
	c, e := remote.Fetch(ctx)
	if e != nil {
		return nil, problem(502, e.Error())
	}
	result, e := s.processCatalog(c, remote.Fingerprint(), pluginCatalogPreview, remote.pin)
	if e != nil {
		return nil, e
	}
	if e = verify(true); e != nil {
		return nil, e
	}
	for _, entry := range result.Items {
		if entry.ID == b.ID {
			return map[string]any{"revision": result.Revision, "version": entry.Version, "installed": version, "update": plugins.Newer(entry.Version, version)}, nil
		}
	}
	return nil, problem(409, "目录未包含当前插件")
}
