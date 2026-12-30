package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const targetTicketKey = "target-policy/preview/v1"

func init() { register(module{Routes: (*Server).targetPolicyRoutes}) }

type targetCommand struct {
	DisabledMethods []string `json:"disabled_methods"`
	Revision        *int64   `json:"revision"`
	Version         *int64   `json:"version"`
	Action          string   `json:"action"`
	Targets         []string `json:"targets"`
	Services        []string `json:"services"`
	Automatic       *bool    `json:"automatic"`
	Managed         bool     `json:"managed"`
}

type targetTicket struct {
	Command                 targetCommand
	Session, Digest, Review string
	Expires                 time.Time
}

type targetService struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Target    string      `json:"target"`
	Hits      []targetHit `json:"hits,omitempty"`
	Cleared   []targetHit `json:"cleared,omitempty"`
	Disabled  bool        `json:"disabled"`
	Stopped   bool        `json:"stopped"`
	Protected string      `json:"protected,omitempty"`
	Action    string      `json:"action,omitempty"`
	Automatic bool        `json:"automatic,omitempty"`
	Planned   string      `json:"planned,omitempty"`
	Skip      string      `json:"skip,omitempty"`
}

type targetReview struct {
	Options   []forwardMethod `json:"method_options,omitempty"`
	Suspended []string        `json:"suspended,omitempty"`
	Resumed   []string        `json:"resumed,omitempty"`
	targetPolicy
	Revision int64           `json:"revision"`
	Services []targetService `json:"services"`
	Added    []string        `json:"added,omitempty"`
	Removed  []string        `json:"removed,omitempty"`
	Changes  []string        `json:"changes,omitempty"`
	Nodes    []string        `json:"nodes,omitempty"`
	Ticket   string          `json:"ticket,omitempty"`
	Expires  *time.Time      `json:"expires_at,omitempty"`
	Last     *targetOutcome  `json:"last,omitempty"`
	run      targetRun
}

func targetProtection(v spec.Service) string {
	id := strings.ToLower(v.ID)
	switch {
	case strings.HasPrefix(v.Owner, "portal-") || strings.HasPrefix(id, "cs-"):
		return "请在「订阅与订单」核对并停用订阅"
	case strings.HasPrefix(v.Owner, "selfservice-") || strings.HasPrefix(id, "ss-"):
		return "请在「自助转发」管理该账户的规则"
	case strings.HasPrefix(v.Owner, "metered-") || strings.HasPrefix(id, "metered-"):
		return "请在「按流量计费」终止授权并等待停服确认"
	default:
		return "请先核对线路归属、订阅与计费授权，受保护线路需在原业务中处理"
	}
}

func targetReport(db persist.DB, cur snapshot, policy targetPolicy, stops targetStops, cmd targetCommand) (targetReview, error) {
	out := targetReview{Options: forwardMethods, targetPolicy: policy, Revision: cur.Revision, Services: []targetService{}}
	if cmd.Action != "set" && (cmd.Automatic != nil || cmd.Managed || cmd.DisabledMethods != nil) {
		return out, problem(422, "只能在编辑名单时设置联动授权")
	}
	if cmd.Action == "retry" && (!policy.Automatic || cmd.Targets != nil || cmd.Services != nil) {
		return out, problem(422, "请先开启联动，重试不能修改名单或指定线路")
	}
	if cmd.Action == "set" {
		if cmd.Services != nil {
			return out, problem(422, "更新禁止列表不能同时修改线路")
		}
		targets, err := canonicalTargets(cmd.Targets)
		if err != nil {
			return out, err
		}
		if policy.Automatic && cmd.Automatic == nil {
			return out, problem(422, "当前已启用联动，请显式确认本次联动授权")
		}
		out.Automatic, out.Managed = cmd.Automatic != nil && *cmd.Automatic, cmd.Managed
		if out.Managed && !out.Automatic {
			return out, problem(422, "请先启用自动联动再授权托管线路")
		}
		if cmd.DisabledMethods != nil {
			out.DisabledMethods, err = normalizeMethods(cmd.DisabledMethods)
			if err != nil {
				return out, err
			}
			for _, k := range out.DisabledMethods {
				if !slices.Contains(policy.DisabledMethods, k) {
					out.Suspended = append(out.Suspended, k)
				}
			}
			for _, k := range policy.DisabledMethods {
				if !slices.Contains(out.DisabledMethods, k) {
					out.Resumed = append(out.Resumed, k)
				}
			}
		}
		if len(out.Suspended)+len(out.Resumed) == 0 && slices.Equal(targets, policy.Targets) && out.Automatic == policy.Automatic && out.Managed == policy.Managed {
			return out, problem(409, "禁止列表与联动授权没有变化")
		}
		for _, addr := range policy.Targets {
			if _, ok := slices.BinarySearch(targets, addr); !ok {
				out.Removed = append(out.Removed, addr)
			}
		}
		for _, addr := range targets {
			if _, ok := slices.BinarySearch(policy.Targets, addr); !ok {
				out.Added = append(out.Added, addr)
			}
		}
		out.Targets = targets
		out.Version++
	}
	ordinary, err := staffServices(db, cur.Catalog)
	if err != nil {
		return out, err
	}
	selected := map[string]bool{}
	if cmd.Action == "stop" || cmd.Action == "restore" || cmd.Action == "keep" {
		if cmd.Targets != nil || len(cmd.Services) == 0 || len(cmd.Services) > spec.MaxServices {
			return out, problem(422, "请明确选择要处理的线路，不可同时变更禁止列表")
		}
		for _, id := range cmd.Services {
			if id == "" || selected[id] {
				return out, problem(422, "线路编号为空或重复")
			}
			selected[id] = true
		}
	}
	idx := out.targetPolicy.index(cur.Catalog)
	removed := (targetPolicy{Targets: out.Removed, DisabledMethods: out.Resumed}).index(cur.Catalog)
	binding := targetBindings(cur.Catalog)
	for _, v := range cur.Catalog.Services {
		if len(selected) > 0 && !selected[v.ID] {
			continue
		}
		row := targetService{ID: v.ID, Name: v.Name, Target: v.Target, Disabled: v.Disabled, Hits: idx.hits(v)}
		if len(out.Removed)+len(out.Resumed) > 0 {
			row.Cleared = removed.hits(v)
		}
		row.Stopped = v.Disabled && stops.Stopped[v.ID] != "" && stops.Stopped[v.ID] == binding(v)
		_, automatic := stops.Auto[v.ID]
		row.Automatic = row.Stopped && automatic
		if _, ok := ordinary[v.ID]; !ok {
			row.Protected = targetProtection(v)
			if row.Automatic {
				row.Protected = "托管线路已由联动暂停。解除全部命中后需授权托管联动并复核原业务资格。"
			}
		} else if !row.Disabled && len(row.Hits) != 0 {
			row.Action = "stop"
		} else if row.Stopped && len(row.Hits) == 0 {
			row.Action = "restore"
			if targetExpired(v) {
				row.Action, row.Protected = "", "线路已到期，请先核对有效期"
			}
		}
		if cmd.Action == "keep" && row.Automatic && stops.Auto[v.ID].Kind == "ordinary" {
			row.Action = "keep"
		}
		if selected[v.ID] && row.Action != cmd.Action {
			if row.Protected != "" {
				return out, problem(409, row.Protected)
			}
			return out, problem(409, "只能停用当前命中的普通线路，或恢复由本策略停用且已无命中的原线路")
		}
		if len(row.Hits) != 0 || len(row.Cleared) != 0 || row.Stopped {
			out.Services = append(out.Services, row)
		}
	}
	if len(selected) > 0 && len(selected) != len(out.Services) {
		return out, problem(409, "所选线路已变化，请重新核对")
	}
	return out, nil
}

// A fixed-port restore could otherwise move an unrelated automatic port.
// Include listeners on shared and standby paths, including reverse carriers.
func targetUnaffected(p spec.Plan, selected map[string]bool) spec.Plan {
	var out spec.Plan
	refs := map[string]bool{}
	for _, r := range p.Routes {
		if !selected[r.ServiceID] {
			out.Routes = append(out.Routes, r)
			memberListeners(r, refs)
		}
	}
	for _, l := range p.Listeners {
		if l.Tunnel != nil && refs[l.ID] {
			refs[l.Tunnel.RelayID] = true
		}
	}
	for _, l := range p.Listeners {
		if refs[l.ID] || l.ServiceID != "" && !selected[l.ServiceID] {
			out.Listeners = append(out.Listeners, l)
		}
	}
	return out
}

func (cmd targetCommand) plan(tx *sql.Tx, cur snapshot, report *targetReview, stops targetStops) (snapshot, error) {
	if cmd.Action == "set" || cmd.Action == "retry" {
		if report.Automatic {
			return report.autoPlan(tx, cur, stops, cmd.Action == "retry")
		}
		return snapshot{}, nil
	}
	if cmd.Action == "keep" {
		return snapshot{}, nil
	}
	steps := map[string]targetStep{}
	for _, id := range cmd.Services {
		steps[id] = targetStep{Action: cmd.Action}
	}
	return report.build(tx, cur, steps, false)
}

func (report *targetReview) build(tx *sql.Tx, cur snapshot, steps map[string]targetStep, automatic bool) (snapshot, error) {
	var next snapshot
	selected := map[string]bool{}
	for id := range steps {
		selected[id] = true
	}
	c := cur.Catalog
	c.Services = slices.Clone(c.Services)
	for i, v := range c.Services {
		if selected[v.ID] {
			c.Services[i].Disabled = steps[v.ID].Action == "stop"
		}
	}
	if err := refreshSelfRelayTargets(tx, &c, func(v spec.Service) bool {
		return steps[v.ID].Action == "restore"
	}); err != nil {
		return next, err
	}
	resolved, err := planner.ResolveCatalog(c)
	if err != nil || !reflect.DeepEqual(c, resolved) {
		return next, problem(409, "目录需重新解析，请先核对线路与落地资源")
	}
	if automatic {
		// Only the Disabled bits approved by autoPlan can change. The stock
		// admin path rejects all managed toggles and sees the old deny list.
		err = guardTargetChanges(report.targetPolicy, cur.Catalog, c)
	} else {
		err = authorizeRemoval(tx, "admin", cur.Catalog, c)
	}
	if err != nil {
		return next, err
	}
	// Pin the old listener on this build only. Without the hint a lower
	// free port would win even if the approved port were still available.
	// The committed catalog must retain the original allocation mode.
	planning := c
	if automatic {
		planning.Services = slices.Clone(c.Services)
		for i, v := range planning.Services {
			if step := steps[v.ID]; step.Action == "restore" && v.Port == 0 {
				planning.Services[i].Port = step.Permit.Port
			}
		}
	}
	plan, err := planner.Build(planning, cur.Plan)
	if err != nil {
		return next, problem(422, err.Error())
	}
	if !reflect.DeepEqual(targetUnaffected(cur.Plan, selected), targetUnaffected(plan, selected)) {
		return next, problem(409, "本次操作会改变其他线路的端口或共享监听，请先核对端口与路径")
	}
	nodes, err := required(tx, cur.Plan, plan)
	if err != nil {
		return next, err
	}
	report.Nodes, report.Changes = nodes, plan.Changes
	return snapshot{Catalog: c, Plan: plan}, nil
}

func (s *Server) targetPolicyRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /target-policy", func(r *http.Request) (any, error) {
		return s.targetOperation(r, "read")
	})
	s.adminRoute(mux, "POST /target-policy/preview", func(r *http.Request) (any, error) {
		return s.targetOperation(r, "preview")
	})
	s.adminRoute(mux, "POST /target-policy/apply", func(r *http.Request) (any, error) {
		return s.targetOperation(r, "apply")
	})
}

func (s *Server) targetOperation(r *http.Request, mode string) (any, error) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, problem(401, "请重新登录")
	}
	session := identity.Hash(cookie.Value)
	var t targetTicket
	var in struct {
		Ticket string `json:"ticket"`
	}
	switch mode {
	case "preview":
		if err := decode(r, &t.Command); err != nil {
			return nil, err
		}
		if t.Command.Revision == nil || t.Command.Version == nil || !slices.Contains([]string{"set", "stop", "restore", "retry", "keep"}, t.Command.Action) {
			return nil, problem(422, "请提供目录版本、名单版本及有效操作")
		}
	case "apply":
		if err := decode(r, &in); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	err = s.db.Update(func(tx *sql.Tx) error {
		if !time.Now().Before(s.sessions[session]) {
			return problem(401, "会话已失效，请重新登录")
		}
		if mode == "apply" {
			err := persist.Load(tx, targetTicketKey, &t)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if in.Ticket == "" || !identity.Matches(t.Digest, identity.Hash(in.Ticket)) ||
				t.Session != session || !time.Now().Before(t.Expires) {
				return problem(409, "确认已失效，请重新预览")
			}
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		policy, err := loadTargetPolicy(tx)
		if err != nil {
			return err
		}
		stops, err := loadTargetStops(tx)
		if err != nil {
			return err
		}
		cmd := t.Command
		if mode != "read" {
			if cmd.Revision == nil || *cmd.Revision != cur.Revision || cmd.Version == nil || *cmd.Version != policy.Version {
				return problem(409, "目录或禁止列表已有变化，请刷新后重新预览")
			}
			d, err := active(tx)
			if err != nil {
				return err
			}
			if d.Job.ID != "" {
				return problem(409, "请等待当前作业下发或回退完成")
			}
		}
		report, err := targetReport(tx, cur, policy, stops, cmd)
		if err != nil {
			return err
		}
		if mode == "read" {
			report.Last, err = targetLast(tx)
			result = report
			return err
		}
		next, err := cmd.plan(tx, cur, &report, stops)
		if err != nil {
			return err
		}
		digest := memberHash([]any{report, next.Plan, report.run})
		detail := fmt.Sprintf("action=%s revision=%d version=%d added=%d removed=%d services=%d", cmd.Action, cur.Revision, report.Version, len(report.Added), len(report.Removed), len(report.Services))
		if len(report.Resumed)+len(report.Suspended) > 0 {
			detail += fmt.Sprintf(" suspend=%v resume=%v", report.Suspended, report.Resumed)
		}
		detail += fmt.Sprintf(" automatic=%t managed=%t planned=%d skipped=%d", report.Automatic, report.Managed, len(report.run.Steps), len(report.run.Skipped))
		now := time.Now().UTC()
		if mode == "preview" {
			report.Ticket = identity.Random()
			t.Session, t.Digest, t.Review, t.Expires = session, identity.Hash(report.Ticket), digest, now.Add(5*time.Minute)
			report.Expires = &t.Expires
			if err = persist.Save(tx, targetTicketKey, t); err != nil {
				return err
			}
			result = report
			return audit(tx, "admin", "target_policy_preview", detail)
		}
		if !now.Before(t.Expires) || digest != t.Review {
			return problem(409, "预览已过期或影响范围有变化，请重新预览")
		}
		switch cmd.Action {
		case "set", "retry":
			if cmd.Action == "set" {
				if err = persist.Save(tx, targetPolicyKey, report.targetPolicy); err != nil {
					return err
				}
			}
			if len(report.run.Steps)+len(report.run.Skipped) != 0 {
				if len(report.run.Steps) != 0 {
					report.run.Job = identity.Random()
					detail += " job=" + report.run.Job
				}
				if err = persist.Save(tx, targetRunKey, report.run); err != nil {
					return err
				}
				if report.run.Job != "" {
					if _, err = startDeployment(tx, targetAutoActor, report.run.Job, cur, next, report.Nodes); err != nil {
						return err
					}
				}
				if report.Last, err = targetLast(tx); err != nil {
					return err
				}
			}
			result = struct {
				targetPolicy
				Last *targetOutcome `json:"last,omitempty"`
			}{report.targetPolicy, report.Last}
		case "keep":
			for _, id := range cmd.Services {
				delete(stops.Auto, id)
				delete(stops.Stopped, id)
			}
			if err = persist.Save(tx, targetStopsKey, stops); err != nil {
				return err
			}
			result = report.targetPolicy
		default:
			id := identity.Random()
			if cmd.Action == "stop" {
				stops.Pending, stops.Services = id, cmd.Services
				if err = persist.Save(tx, targetStopsKey, stops); err != nil {
					return err
				}
			}
			job, err := startDeployment(tx, "admin", id, cur, next, report.Nodes)
			if err != nil {
				return err
			}
			result = jobSummary(job)
			detail += " job=" + id
		}
		if err = persist.Save(tx, targetTicketKey, targetTicket{}); err != nil {
			return err
		}
		return audit(tx, "admin", "target_policy_"+cmd.Action, detail)
	})
	return result, err
}
