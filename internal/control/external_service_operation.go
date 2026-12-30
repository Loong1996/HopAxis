package control

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const externalServiceTicketKey = "external-services/preview/v1"
const externalServiceActor = "external:admin"

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /external-services", s.externalServiceDirectory)
		s.adminRoute(mux, "POST /external-services/preview", func(r *http.Request) (any, error) {
			return s.externalServiceOperation(r, false)
		})
		s.adminRoute(mux, "POST /external-services/apply", func(r *http.Request) (any, error) {
			return s.externalServiceOperation(r, true)
		})
	}})
}

// The browser can only select a committed service and a lifecycle action.
// Never accept a local address, target, ACL, process name or restart token.
type externalServiceCommand struct {
	Revision  int64  `json:"revision"`
	ServiceID string `json:"service_id"`
	Action    string `json:"action"`
}

type externalServiceTicket struct {
	Command                          externalServiceCommand
	Digest, Session, Restart, Review string
	Expires                          time.Time
}

type externalServiceEntry struct {
	Node   string `json:"node"`
	Port   int    `json:"port"`
	Health string `json:"health,omitempty"`
}

type externalServiceImpact struct {
	externalServiceCommand
	Profile     string                 `json:"profile"`
	Protocol    string                 `json:"protocol"`
	Target      string                 `json:"target"`
	AccessGroup string                 `json:"access_group,omitempty"`
	Allow       []string               `json:"allow"`
	Entries     []externalServiceEntry `json:"entries"`
	Shared      []string               `json:"shared,omitempty"`
	Ticket      string                 `json:"ticket"`
	Expires     time.Time              `json:"expires_at"`
}

// Node.Apply rebuilds the entire assignment. Check every external listener
// on the affected Nodes, not just the selected service. If a changed endpoint
// is shared, disclose the other consumers in the reload confirmation.
// Stopping the last reference must work even with a broken or missing file.
func (s *Server) externalServiceImpact(tx *sql.Tx, cur, next snapshot, cmd externalServiceCommand, t spec.Template, nodes []string, ordinary map[string]int) (externalServiceImpact, string, error) {
	out := externalServiceImpact{externalServiceCommand: cmd, Profile: t.ExternalProfile, Protocol: t.Protocol}
	touched := map[string]bool{}
	for _, id := range nodes {
		touched[id] = true
	}
	ready := map[string]bool{}
	for _, n := range cur.Catalog.Nodes {
		if touched[n.ID] {
			node, err := s.externalNode(tx, n)
			if err != nil {
				return out, "", err
			}
			ready[n.ID] = node.State == "ready"
		}
	}
	var versions []string
	shared := map[string]bool{}
	for _, l := range next.Plan.Listeners {
		if !touched[l.NodeID] || l.Driver != "external" {
			continue
		}
		p := s.externalServices[l.NodeID].profiles[l.ExternalProfile]
		if !ready[l.NodeID] || p.Name != l.ExternalProfile || p.Protocol != l.Protocol ||
			p.Grant != spec.ExternalServiceGrant(l.ExternalProfile, l.Protocol, l.Target) || p.Health == "conflict" {
			return out, "", problem(409, "节点 "+l.NodeID+" 的授权缺失、过期、端口冲突或与线路不匹配，请核对本机清单")
		}
		if l.ServiceID != cmd.ServiceID && p.Changed {
			_, ok := ordinary[l.ServiceID]
			if !ok || cmd.Action != "reload" || l.ExternalProfile != t.ExternalProfile {
				return out, "", problem(409, "同节点还有其他线路的本机授权已变更，请先核对变更范围")
			}
			shared[l.ServiceID] = true
		}
		if (l.ServiceID == cmd.ServiceID || p.Changed) && (p.Health == "tcp_failed" || p.Health == "unknown") {
			return out, "", problem(409, "节点 "+l.NodeID+" 的本机 TCP 检查未通过，请先核对端口和服务")
		}
		versions = append(versions, p.Version)
	}
	out.Shared = slices.Sorted(maps.Keys(shared))
	plan := next.Plan
	if cmd.Action == "stop" {
		plan = cur.Plan
	}
	for _, l := range plan.Listeners {
		if l.ServiceID != cmd.ServiceID {
			continue
		}
		if !touched[l.NodeID] || l.Driver != "external" || l.Role != "entry" || l.ExternalProfile != t.ExternalProfile || l.Protocol != t.Protocol {
			return out, "", problem(409, "外置服务入口不匹配，请重新核对目录")
		}
		entry := externalServiceEntry{Node: l.NodeID, Port: l.Port}
		if cmd.Action != "stop" {
			entry.Health = s.externalServices[l.NodeID].profiles[t.ExternalProfile].Health
		}
		out.Entries = append(out.Entries, entry)
		out.AccessGroup = l.AccessGroup
		out.Target, out.Allow = l.Target, l.Allow
	}
	if len(out.Entries) == 0 || len(out.Entries) != len(t.Paths) || len(nodes) != len(t.Paths) {
		return out, "", problem(409, "未找到完整的外置服务入口")
	}
	return out, memberHash([]any{next.Plan, nodes, out, versions}), nil
}

func (s *Server) externalServiceOperation(r *http.Request, apply bool) (any, error) {
	var ticket externalServiceTicket
	var in struct {
		Ticket  string `json:"ticket"`
		Confirm bool   `json:"confirm"`
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 1024)
	if apply {
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.Ticket == "" || !in.Confirm {
			return nil, problem(422, "请先预览并明确确认")
		}
	} else {
		if err := decode(r, &ticket.Command); err != nil {
			return nil, err
		}
		if ticket.Command.Action == "reload" {
			ticket.Restart = identity.Random()
		}
	}
	session := browserHash(r, cookieName)
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	err := s.db.Update(func(tx *sql.Tx) error {
		stale := problem(409, "确认已失效或授权有变化，请刷新并重新预览")
		if !time.Now().Before(s.sessions[session]) {
			return problem(401, "请重新登录")
		}
		if apply {
			err := persist.Load(tx, externalServiceTicketKey, &ticket)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if ticket.Session != session || !time.Now().Before(ticket.Expires) || !identity.Matches(ticket.Digest, identity.Hash(in.Ticket)) {
				return stale
			}
		}
		cmd := ticket.Command
		cur, err := current(tx)
		if err != nil {
			return err
		}
		if cmd.Revision != cur.Revision {
			return stale
		}
		d, err := active(tx)
		if err != nil {
			return err
		}
		if d.Job.ID != "" {
			return problem(409, "已有变更正在下发或回退")
		}
		c := cur.Catalog
		ordinary, err := staffServices(tx, c)
		if err != nil {
			return err
		}
		i, ok := ordinary[cmd.ServiceID]
		if !ok {
			return problem(409, "仅支持已有的普通外置线路，请在所属业务页面处理受管线路")
		}
		c.Services = slices.Clone(c.Services)
		v := &c.Services[i]
		t, ok := externalServiceTemplates(c)[v.TemplateID]
		if !ok || v.Targets != nil || t.ExternalProfile == "" {
			return problem(409, "请选择使用本机外置服务的固定线路")
		}
		switch cmd.Action {
		case "enable", "stop":
			if v.Disabled == (cmd.Action == "stop") {
				return problem(409, "线路已处于该状态，请刷新")
			}
			v.Disabled = cmd.Action == "stop"
		case "reload":
			if v.Disabled || ticket.Restart == "" {
				return problem(409, "只能重载已启用的线路")
			}
			v.RestartToken = ticket.Restart
		default:
			return problem(422, "仅支持接入或恢复、停用及重载")
		}
		resolved, err := planner.ResolveCatalog(c)
		if err != nil || !reflect.DeepEqual(c, resolved) {
			return problem(409, "请先核对目录引用")
		}
		if err := authorizeRemoval(tx, externalServiceActor, cur.Catalog, c); err != nil {
			return err
		}
		plan, err := planner.Build(c, cur.Plan)
		if err != nil {
			return problem(422, err.Error())
		}
		if !reflect.DeepEqual(staffOtherPlan(cur.Plan, v.ID), staffOtherPlan(plan, v.ID)) {
			return problem(409, "变更会影响其他线路或端口，请核对端口分配")
		}
		nodes, err := required(tx, cur.Plan, plan)
		if err != nil {
			return err
		}
		next := snapshot{Catalog: c, Plan: plan}
		impact, review, err := s.externalServiceImpact(tx, cur, next, cmd, t, nodes, ordinary)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if !now.Before(s.sessions[session]) {
			return problem(401, "会话已过期，请重新登录")
		}
		if err := r.Context().Err(); err != nil {
			return err
		}
		detail := fmt.Sprintf("service=%s action=%s revision=%d", v.ID, cmd.Action, cur.Revision)
		if !apply {
			impact.Ticket, impact.Expires = identity.Random(), now.Add(2*time.Minute)
			ticket.Digest, ticket.Session, ticket.Review, ticket.Expires = identity.Hash(impact.Ticket), session, review, impact.Expires
			if err := persist.Save(tx, externalServiceTicketKey, ticket); err != nil {
				return err
			}
			result = impact
			return audit(tx, "admin", "external_preview", detail)
		}
		if review != ticket.Review || !now.Before(ticket.Expires) {
			return stale
		}
		job, err := startDeployment(tx, externalServiceActor, identity.Random(), cur, next, nodes)
		if err != nil {
			return err
		}
		if err = persist.Save(tx, externalServiceTicketKey, externalServiceTicket{}); err != nil {
			return err
		}
		result = job
		return audit(tx, "admin", "external_"+cmd.Action, detail+" job="+job.ID)
	})
	return result, err
}
