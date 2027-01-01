package control

import (
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/managementrelay"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type managementChange struct {
	Action string                    `json:"action"`
	Review string                    `json:"review"`
	ID     string                    `json:"id,omitempty"`
	Route  spec.ManagementRelayRoute `json:"route,omitempty"`
	Path   managementPath            `json:"path,omitempty"`
}

type managementApproval struct {
	Request managementChange
	Session string
	Expires time.Time
	Scope   string
}

func init() { register(module{Routes: (*Server).managementRelayRoutes}) }

func (s *Server) managementRelayRoutes(mux *http.ServeMux) {
	approvals := map[string]managementApproval{}
	s.adminRoute(mux, "GET /management-relays", func(r *http.Request) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.managementView()
	})
	s.adminRoute(mux, "GET /management-relays/{id}/authorization", func(r *http.Request) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		p, err := managementPolicies(s.db)
		if err != nil {
			return nil, err
		}
		route, ok := p.route(r.PathValue("id"))
		if !ok || route.Mode != "reverse_ssh" {
			for _, old := range p.Cleanup {
				if old.Route.ID == r.PathValue("id") {
					auth, err := managementrelay.Authorize(old.Route, old.Key)
					if err != nil {
						return nil, problem(409, "无法核对已撤销的授权记录")
					}
					return map[string]string{"remove": auth.Remove}, nil
				}
			}
			return nil, problem(404, "未找到已批准的反向中继")
		}
		view, err := p.viewRoute(s.db, route)
		if err != nil {
			return nil, err
		}
		auth, err := managementrelay.Authorize(route, view.PublicKey)
		if err != nil {
			return nil, problem(409, "请等待授权前置生成中继专用密钥并完成上报")
		}
		if err := audit(s.db, "admin", "management_relay_authorization", route.ID+" "+route.Node); err != nil {
			return nil, err
		}
		return auth, nil
	})
	s.adminRoute(mux, "POST /management-relays/preview", func(r *http.Request) (any, error) {
		var req managementChange
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if req.Action == "create" {
			if req.Route.ID != "" {
				return nil, problem(422, "请由控制器分配中继标识")
			}
			req.Route.ID = identity.Random()
			if req.Route.Mode == "reverse_ssh" && req.Route.Endpoint == "" {
				req.Route.Endpoint = "https://" + req.Route.Listen
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		p, err := s.managementPreview(s.db, req)
		if err != nil {
			return nil, err
		}
		for id, record := range approvals {
			if time.Now().After(record.Expires) {
				delete(approvals, id)
			}
		}
		if len(approvals) >= 128 {
			return nil, problem(429, "预览请求过多，请稍后重试")
		}
		cookie, err := r.Cookie(cookieName)
		if err != nil {
			return nil, problem(403, "需要管理员会话")
		}
		ticket := identity.Random()
		approvals[ticket] = managementApproval{Request: req, Session: identity.Hash(cookie.Value), Expires: time.Now().Add(10 * time.Minute), Scope: packageHash(p)}
		return map[string]any{"approval": ticket, "change": req, "paths": p.Paths}, nil
	})
	s.adminRoute(mux, "POST /management-relays/apply", func(r *http.Request) (any, error) {
		var req struct {
			Approval string `json:"approval"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		record, ok := approvals[req.Approval]
		cookie, err := r.Cookie(cookieName)
		if err != nil || !ok || record.Session != identity.Hash(cookie.Value) || time.Now().After(record.Expires) {
			return nil, problem(409, "管理中继预览已过期或会话不匹配，请重新核对")
		}
		delete(approvals, req.Approval)
		change := record.Request
		err = s.db.Update(func(tx *sql.Tx) error {
			before, err := managementPolicies(tx)
			if err != nil {
				return err
			}
			next, err := s.managementPreview(tx, change)
			if err != nil {
				return err
			}
			if record.Scope != packageHash(next) {
				return problem(409, "中继范围或前置身份已变化，请重新核对")
			}
			if err := s.saveManagementPolicy(tx, before, next, change); err != nil {
				return err
			}
			object := change.ID
			if change.Action == "create" {
				object = change.Route.ID + " " + change.Route.Front + " " + change.Route.Node + " " + change.Route.Mode
				if change.Route.TCP() {
					object += " tcp"
				}
			}
			if change.Action == "path" {
				object = change.Path.Node + " " + change.Path.Primary + " " + change.Path.Backup
				if change.Path.DirectTCP {
					object += " direct_tcp"
				}
				if change.Path.Failback {
					object += " failback"
				}
			}
			return audit(tx, "admin", "management_relay_"+change.Action, object)
		})
		if err != nil {
			return nil, err
		}
		return s.managementView()
	})
}

func (s *Server) managementPreview(db persist.DB, req managementChange) (managementPolicy, error) {
	p, err := managementPolicies(db)
	if err != nil {
		return p, err
	}
	cur, err := current(db)
	if err != nil {
		return p, err
	}
	if req.Review != packageHash([]any{cur.Revision, p}) {
		return p, problem(409, "目录或中继已更新，请刷新后重新预览")
	}
	hasNode := func(id string) bool {
		return slices.ContainsFunc(cur.Catalog.Nodes, func(n spec.Node) bool { return n.ID == id })
	}
	switch req.Action {
	case "create":
		r := req.Route
		if err := r.Validate(); err != nil {
			return p, problem(422, err.Error())
		}
		if !hasNode(r.Node) || !hasNode(r.Front) {
			return p, problem(422, "请先在节点目录中保存前置和 IX")
		}
		if err := featureCheck(db, "relay", r.Front); err != nil {
			return p, err
		}
		if err := guardSelfRelayCreation(db, cur, r); err != nil {
			return p, err
		}
		st, err := status(db, r.Front)
		if err != nil {
			return p, err
		}
		if !st.Online || st.Diverged || !slices.Contains(st.Drivers, spec.ManagementRelayFrontFeature) || !slices.Contains(st.Drivers, spec.ManagementRelayFeature) {
			return p, problem(409, "前置须在线，并在本机启用 --allow-management-relays")
		}
		if r.TCP() {
			if s.nodeTCPPort() == 0 {
				return p, problem(409, "请先在节点管理通道开启控制器 TCP 监听")
			}
			if !relayTCPFront(st.Drivers) {
				return p, problem(409, "前置不支持 TCP 管理中继，请先升级前置")
			}
			ix, err := status(db, r.Node)
			if err != nil {
				return p, err
			}
			if ix.Enrolled && !slices.Contains(ix.Drivers, spec.ManagementRelayTCPFeature) {
				return p, problem(409, "请先升级 IX 节点并解除本机固定管理地址")
			}
		}
		key, err := managementNodeKey(db, r.Front)
		if err != nil {
			return p, err
		}
		if key == "" || p.Grants[r.Front] != "" && p.Grants[r.Front] != key {
			return p, problem(409, "前置身份已变化，请撤销旧授权并重新核对")
		}
		frontCount := 0
		for _, other := range p.Routes {
			if other.Front == r.Node || other.Node == r.Front {
				return p, problem(422, "前置不得同时使用管理中继，禁止链式转发和循环")
			}
			if other.Front == r.Front {
				frontCount++
			}
			if other.ID == r.ID || (r.Mode == "listen" && other.Mode == "listen" && other.Front == r.Front && other.Listen == r.Listen) || (other.Node == r.Node && other.Endpoint == r.Endpoint) {
				return p, problem(409, "该中继地址或监听已被使用，请选择其他端口")
			}
			if other.Mode == "reverse_ssh" && r.Mode == "reverse_ssh" && other.Node == r.Node && other.Listen == r.Listen {
				return p, problem(409, "该中继地址或监听已被使用，请选择其他端口")
			}
			if other.Mode == "reverse_ssh" && r.Mode == "reverse_ssh" && other.Node == r.Node && other.HostFingerprint != r.HostFingerprint {
				return p, problem(409, "同一 IX 的 SSH 主机指纹已改变，请先撤销旧授权")
			}
		}
		if frontCount >= spec.MaxManagementRelays || len(p.Routes) >= 1024 {
			return p, problem(422, "超过可管理的中继数量")
		}
		owner := r.Front
		if r.Mode == "reverse_ssh" {
			owner = r.Node
		}
		listen, _ := netip.ParseAddrPort(r.Listen)
		for _, listener := range cur.Plan.Listeners {
			if listener.NodeID == owner && listener.Port == int(listen.Port()) && listener.Protocol != "udp" {
				return p, problem(409, "中继监听与现有业务端口冲突")
			}
		}
		p.Routes = append(p.Routes, r)
		p.Grants[r.Front] = key
		path := p.Paths[r.Node]
		path.Node = r.Node
		if path.Primary == "" {
			path.DirectTCP = false
			path.Primary = r.ID
		} else if primary, _ := p.route(path.Primary); path.Backup == "" && primary.TCP() == r.TCP() {
			path.Backup = r.ID
		}
		p.Paths[r.Node] = path
	case "path":
		path := req.Path
		if !hasNode(path.Node) || path.Primary == "" && path.Backup != "" || path.Primary != "" && (path.Backup == path.Primary || path.DirectTCP) {
			return p, problem(422, "请核对目标节点和主备中继")
		}
		st, err := status(db, path.Node)
		if err != nil {
			return p, err
		}
		if path.Primary == "" {
			if st.Enrolled && !spec.ValidManagementEndpoint(s.options.Advertise) {
				return p, problem(409, "切回直连前请在控制器配置 --advertise HTTPS 管理地址")
			}
			if path.DirectTCP && (!st.Enrolled || s.links.policy[path.Node].Address != "") {
				return p, problem(409, "直连 TCP 适用于已登记且未指定独立管理地址的节点，请核对节点管理通道")
			}
			if _, ok := p.Paths[path.Node]; !ok {
				return p, problem(409, "该节点没有已分配的管理中继")
			}
		}
		if path.Failback && path.Backup == "" {
			return p, problem(422, "自动回切需要同时选择主备管理中继")
		}
		primary, _ := p.route(path.Primary)
		if (primary.TCP() || path.DirectTCP) && s.nodeTCPPort() == 0 {
			return p, problem(409, "请先在节点管理通道开启控制器 TCP 监听")
		}
		if (primary.TCP() || path.Failback || path.DirectTCP) && st.Enrolled && !slices.Contains(st.Drivers, spec.ManagementRelayTCPFeature) {
			return p, problem(409, "请先升级 IX 节点并解除本机固定管理地址")
		}
		for _, id := range []string{path.Primary, path.Backup} {
			if id == "" {
				continue
			}
			r, ok := p.route(id)
			if ok && r.TCP() != primary.TCP() {
				return p, problem(422, "主备中继须使用同一种管理协议")
			}
			if !ok || r.Node != path.Node {
				return p, problem(422, "请选择已授权给本节点的管理中继")
			}
		}
		p.Paths[path.Node] = path
	case "delete", "check":
		r, ok := p.route(req.ID)
		if !ok {
			return p, problem(404, "未找到中继")
		}
		if req.Action == "delete" {
			path := p.Paths[r.Node]
			st, err := status(db, r.Node)
			if err != nil {
				return p, err
			}
			if st.Enrolled && hasNode(r.Node) {
				receipt, current, err := currentManagementReceipt(db, r.Node)
				if err != nil {
					return p, err
				}
				if !current || !st.Online || st.Diverged || path.Primary == r.ID || path.Backup == r.ID || receipt.Report.Active == r.ID || receipt.Report.Error != "" {
					return p, problem(409, "请先切换管理路径，等 IX 上报新连接后再移除此中继")
				}
			}
			if err := p.drop(db, r); err != nil {
				return p, err
			}
		}
	case "ack_cleanup":
		count := len(p.Cleanup)
		p.Cleanup = slices.DeleteFunc(p.Cleanup, func(old managementCleanup) bool { return old.Route.ID == req.ID })
		if count == len(p.Cleanup) {
			return p, problem(404, "未找到待清理的授权记录")
		}
	default:
		return p, problem(422, "未知的管理中继操作")
	}
	if req.Action != "check" && req.Action != "ack_cleanup" {
		node := req.Route.Node
		if req.Action == "path" {
			node = req.Path.Node
		}
		if req.Action == "delete" {
			old, err := managementPolicies(db)
			if err != nil {
				return p, err
			}
			r, _ := old.route(req.ID)
			node = r.Node
		}
		index, err := pendingSSH(db)
		if err != nil {
			return p, err
		}
		if index[node] != "" {
			return p, problem(409, "该节点正在通过 SSH 接入，请先等待结束或取消安装")
		}
	}
	p.Revision++
	return p, nil
}

// Maintain an indexed assignment per affected Node. Ordinary exchanges do
// not need to deserialize other nodes' SSH public keys or relay policies.
func (s *Server) saveManagementPolicy(tx *sql.Tx, old, p managementPolicy, change managementChange) error {
	affected := map[string]bool{}
	switch change.Action {
	case "ack_cleanup":
		return persist.Save(tx, managementPolicyKey, p)
	case "create":
		affected[change.Route.Node] = true
		affected[change.Route.Front] = true
	case "path":
		affected[change.Path.Node] = true
	default:
		r, _ := old.route(change.ID)
		affected[r.Node] = true
		affected[r.Front] = true
	}
	for id := range affected {
		// Invalidate before writing, but never insert a proposed grant. On
		// rollback the next heartbeat reloads the old committed assignment.
		delete(s.managementRelays, id)
		cfg := spec.ManagementRelayConfig{Revision: p.Revision}
		var last managementAssignment
		err := persist.Load(tx, managementConfigKey+id, &last)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		cfg.Probe = last.Config.Probe
		if change.Action == "check" || change.Action == "path" {
			cfg.Probe++
		}
		for _, r := range p.Routes {
			if r.Front == id {
				cfg.Routes = append(cfg.Routes, r)
			}
		}
		if path, exists := p.Paths[id]; exists {
			cfg.Failback = path.Failback && path.Backup != ""
			for _, routeID := range []string{path.Primary, path.Backup} {
				if r, ok := p.route(routeID); ok {
					cfg.Paths = append(cfg.Paths, spec.ManagementEndpoint{ID: r.ID, Endpoint: r.Endpoint})
				}
			}
			if path.Primary == "" {
				cfg.Direct = s.options.Advertise
				if path.DirectTCP {
					// No user-supplied host or port. Returning to a direct
					// path must never silently change the selected protocol.
					port := s.nodeTCPPort()
					u, e := url.Parse(cfg.Direct)
					if e != nil || !spec.ValidManagementEndpoint(cfg.Direct) || port == 0 {
						return problem(409, "请先在节点管理通道开启控制器 TCP 监听")
					}
					cfg.Direct = "tcp://" + net.JoinHostPort(u.Hostname(), strconv.Itoa(int(port)))
				}
			}
		} else if last.Config.Direct != "" {
			cfg.Direct = last.Config.Direct
		}
		persist.Notify(tx, "task", id)
		if err := persist.Save(tx, managementConfigKey+id, managementAssignment{FrontKey: p.Grants[id], Config: cfg}); err != nil {
			return err
		}
	}
	return persist.Save(tx, managementPolicyKey, p)
}
