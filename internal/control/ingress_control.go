package control

import (
	"database/sql"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type ingressRow struct {
	Node     string              `json:"node"`
	Revision string              `json:"revision"`
	Online   bool                `json:"online"`
	Backends []string            `json:"backends"`
	Access   map[string]string   `json:"access_groups,omitempty"`
	Choices  []spec.IngressRule  `json:"choices"`
	Active   *spec.IngressPolicy `json:"active,omitempty"`
	Pending  bool                `json:"pending"`
	Previous bool                `json:"previous"`
	Error    string              `json:"error,omitempty"`
	Updated  time.Time           `json:"updated"`
}
type ingressDashboard struct {
	Data      geodata.Metadata `json:"data"`
	Provinces []string         `json:"provinces"`
	Nodes     []ingressRow     `json:"nodes"`
	Issue     string           `json:"issue,omitempty"`
}
type ingressRequest struct {
	Node      string              `json:"node"`
	Revision  string              `json:"revision"`
	Operation string              `json:"operation"`
	Policy    *spec.IngressPolicy `json:"policy,omitempty"`
}
type ingressBatch struct {
	pluginTarget
	Revision string           `json:"revision"`
	Requests []ingressRequest `json:"requests"`
}
type ingressChange struct {
	Node      string              `json:"node"`
	Operation string              `json:"operation"`
	Policy    *spec.IngressPolicy `json:"policy,omitempty"`
	IPv4      int                 `json:"ipv4"`
	IPv6      int                 `json:"ipv6"`
}
type ingressReview struct {
	Review  string          `json:"review"`
	Expires time.Time       `json:"expires"`
	Changes []ingressChange `json:"changes"`
	base    int64
	session string
	batch   ingressBatch
}

func (s *Server) ingressDashboard(target pluginTarget) (ingressDashboard, error) {
	view := ingressDashboard{Nodes: []ingressRow{}, Provinces: geodata.Provinces()}
	data, e := geodata.Ingress()
	if e != nil {
		view.Issue = "本机入站地址库不可用，仅支持清除规则"
	} else {
		view.Data = data.Metadata()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e = s.db.Update(func(tx *sql.Tx) error {
		p, e := s.operationItem(tx, target)
		if e != nil {
			return e
		}
		if p.ID != ingressPlugin || !p.Declares(plugins.IngressPolicy) {
			return problem(403, "清单不支持区域入站")
		}
		grants, e := p.trust(tx)
		if e != nil {
			return e
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		for _, g := range grants.Grants {
			if g.Action != plugins.IngressPolicy || checkPluginTrust(tx, p, grants, g.pluginScope, cur.Catalog) != nil {
				continue
			}
			n, e := status(tx, g.Node)
			if e != nil {
				return e
			}
			x, e := ingressRead(tx, g.Node)
			if e != nil {
				return e
			}
			row := ingressRow{Node: g.Node, Revision: x.Revision, Online: n.Online && !n.Diverged && n.Error == "", Backends: []string{}, Choices: ingress.Options(g.Node, cur.Plan.Listeners), Pending: x.Pending != nil, Previous: x.PreviousKnown, Error: x.Error, Updated: x.Updated}
			if !slices.Contains(n.Drivers, spec.IngressManaged) {
				row.Choices = slices.DeleteFunc(row.Choices, func(v spec.IngressRule) bool { return v.Driver != "" })
			}
			row.Access = map[string]string{}
			for _, l := range cur.Plan.Listeners {
				if l.NodeID == g.Node && l.Role == "entry" && l.AccessGroup != "" {
					row.Access[l.ID] = l.AccessGroup
				}
			}
			if x.Active != nil && !x.Revoking {
				row.Active = x.Active.Policy
			}
			for _, key := range []string{"nft", "iptables"} {
				if ingressSupports(n.Drivers, key) {
					row.Backends = append(row.Backends, key)
				}
			}
			view.Nodes = append(view.Nodes, row)
		}
		return nil
	})
	return view, e
}

func (s *Server) ingressPlan(tx *sql.Tx, b ingressBatch, base int64, store bool) ([]ingressChange, int64, error) {
	if b.ID != ingressPlugin || len(b.Requests) < 1 || len(b.Requests) > 8 {
		return nil, 0, problem(422, "每批选择一至八台已授权主机")
	}
	cur, e := current(tx)
	if e != nil {
		return nil, 0, e
	}
	if store && base != cur.Revision {
		return nil, 0, problem(409, "业务目录已变化，请重新预览")
	}
	changes := make([]ingressChange, 0, len(b.Requests))
	nodes := map[string]bool{}
	for _, req := range b.Requests {
		if nodes[req.Node] {
			return nil, 0, problem(422, "同批主机重复")
		}
		nodes[req.Node] = true
		binding := pluginBinding{pluginTarget: b.pluginTarget, pluginScope: pluginScope{Action: plugins.IngressPolicy, Node: req.Node}, Revision: b.Revision}
		if _, e := s.requirePluginBinding(tx, binding, cur); e != nil {
			return nil, 0, e
		}
		x, e := ingressRead(tx, req.Node)
		if e != nil {
			return nil, 0, e
		}
		if x.Revision != req.Revision {
			return nil, 0, problem(409, "入站状态有变化，请重新预览")
		}
		if x.Pending != nil && req.Operation != "clear" {
			return nil, 0, problem(409, "该节点正在处理上次任务，请先等待或清除")
		}
		var p *spec.IngressPolicy
		switch req.Operation {
		case "set":
			if err := featureCheck(tx, "ingress", req.Node); err != nil {
				return nil, 0, err
			}
			if req.Policy == nil {
				return nil, 0, problem(422, "缺少入站策略")
			}
			p = req.Policy
		case "clear":
			if req.Policy != nil {
				return nil, 0, problem(422, "清除不能附加策略")
			}
		case "rollback":
			if !x.PreviousKnown || req.Policy != nil {
				return nil, 0, problem(409, "缺少可回退的上一版本")
			}
			p = x.Previous
		default:
			return nil, 0, problem(422, "不支持此入站动作")
		}
		if p != nil {
			n, e := status(tx, req.Node)
			if e != nil {
				return nil, 0, e
			}
			if !n.Online || n.Diverged || n.Error != "" || !ingressSupports(n.Drivers, p.Backend) {
				return nil, 0, problem(409, "主机尚未在线、同步或授权对应入站后端")
			}
			if !ingressCompatible(n.Drivers, p) {
				return nil, 0, problem(409, "所选业务驱动需升级节点后再配置")
			}
			if e = ingress.Authorize(req.Node, cur.Plan.Listeners, *p); e != nil {
				return nil, 0, problem(422, e.Error())
			}
			index, e := geodata.Ingress()
			if e != nil || index.Metadata().Digest != p.Digest {
				return nil, 0, problem(409, "地址库摘要变化或不可用")
			}
		}
		changes = append(changes, ingressChange{Node: req.Node, Operation: req.Operation, Policy: p})
		if !store {
			continue
		}
		x.Identity, e = managementNodeKey(tx, req.Node)
		if e != nil {
			return nil, 0, e
		}
		x.Target = b.pluginTarget
		x.Error, x.Revoking = "", false
		x.Pending = &spec.IngressCommand{ID: identity.Random(), Policy: p}
		if e = ingressSave(tx, req.Node, x); e != nil {
			return nil, 0, e
		}
		if e = audit(tx, "admin", "ingress_"+req.Operation, req.Node+" "+x.Pending.ID); e != nil {
			return nil, 0, e
		}
		persist.Notify(tx, "task", req.Node)
	}
	return changes, cur.Revision, nil
}
func (s *Server) previewIngress(b ingressBatch, session string) (ingressReview, error) {
	var out ingressReview
	// Cold data expansion and range compaction must not block heartbeats.
	index, _ := geodata.Ingress()
	s.mu.Lock()
	e := s.db.Update(func(tx *sql.Tx) error {
		var e error
		out.Changes, out.base, e = s.ingressPlan(tx, b, 0, false)
		return e
	})
	s.mu.Unlock()
	if e != nil {
		return out, e
	}
	for i, v := range out.Changes {
		if v.Policy != nil {
			networks, e := ingress.Networks(index, *v.Policy)
			if e != nil {
				return out, problem(422, e.Error())
			}
			out.Changes[i].IPv4, out.Changes[i].IPv6 = len(networks.IPv4), len(networks.IPv6)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if session == "" || !now.Before(s.sessions[session]) {
		return out, problem(401, "请重新登录")
	}
	if s.ingressReviews == nil {
		s.ingressReviews = map[string]ingressReview{}
	}
	for key, v := range s.ingressReviews {
		if !now.Before(v.Expires) {
			delete(s.ingressReviews, key)
		}
	}
	if len(s.ingressReviews) >= 32 {
		return out, problem(429, "请等待未确认入站预览过期")
	}
	out.Review, out.Expires, out.session, out.batch = identity.Random(), now.Add(2*time.Minute), session, b
	s.ingressReviews[out.Review] = out
	return out, nil
}
func (s *Server) applyIngress(req pluginRun, session string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	review, ok := s.ingressReviews[req.Review]
	if !ok || !req.Confirm || session == "" || review.session != session || !time.Now().Before(review.Expires) || !time.Now().Before(s.sessions[session]) {
		return nil, problem(409, "确认已使用、过期或不属于当前会话")
	}
	e := s.db.Update(func(tx *sql.Tx) error {
		changes, _, e := s.ingressPlan(tx, review.batch, review.base, true)
		if e != nil {
			return e
		}
		if len(changes) != len(review.Changes) {
			return problem(409, "批次范围已变化")
		}
		return nil
	})
	if e == nil {
		delete(s.ingressReviews, req.Review)
	}
	return map[string]any{"queued": len(review.Changes)}, e
}

func init() {
	registerRollbackCheck("regional-ingress", ingressRollbackWarnings)
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "POST /plugins/ingress/status", func(r *http.Request) (any, error) {
			var v pluginTarget
			if e := runtimeRequest(r, &v); e != nil {
				return nil, e
			}
			return s.ingressDashboard(v)
		})
		s.adminRoute(mux, "POST /plugins/ingress/preview", func(r *http.Request) (any, error) {
			var b ingressBatch
			const limit = 128 << 10
			raw, e := io.ReadAll(io.LimitReader(r.Body, limit+1))
			if e != nil || len(raw) > limit || r.URL.RawQuery != "" || !plugins.DecodeStrict(raw, &b) {
				return nil, problem(400, "请提供 128 KiB 以内的入站批次")
			}
			return s.previewIngress(b, pluginSession(r))
		})
		s.adminRoute(mux, "POST /plugins/ingress/apply", func(r *http.Request) (any, error) {
			var req pluginRun
			if e := runtimeRequest(r, &req); e != nil {
				return nil, e
			}
			return s.applyIngress(req, pluginSession(r))
		})
	}})
}
