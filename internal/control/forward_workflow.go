package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type forwardInput struct {
	Revision int64           `json:"revision"`
	Version  int64           `json:"version"`
	Action   string          `json:"action"`
	Group    forwardingGroup `json:"group"`
}
type forwardApproval struct {
	Input                 forwardInput
	Session, Digest, Hash string
	Expires               int64
}
type forwardPreview struct {
	State   forwardState `json:"state"`
	Nodes   []string     `json:"nodes"`
	Changes []string     `json:"changes"`
	Ticket  string       `json:"ticket,omitempty"`
	Public  []spec.Route `json:"public"`
	Next    snapshot     `json:"-"`
}

func flowCheckExisting(c spec.Catalog, g forwardingGroup, b forwardBook) error {
	if !groupSlug.MatchString(g.ID) {
		return problem(422, "组编号格式无效")
	}
	if _, ok := b.Groups[g.ID]; !ok {
		for _, s := range c.Services {
			if strings.HasPrefix(s.ID, g.prefix()) {
				return problem(409, "生成的线路编号已被占用")
			}
		}
		for _, t := range c.Templates {
			if strings.HasPrefix(t.ID, g.prefix()) {
				return problem(409, "生成的模板编号已被占用")
			}
		}
	}
	return nil
}

func buildForwardPreview(tx *sql.Tx, cur snapshot, b forwardBook, in forwardInput) (forwardPreview, error) {
	var result forwardPreview
	if cur.Revision != in.Revision || b.Version != in.Version {
		return result, problem(409, "目录或转发组已改变，请刷新后重新预览")
	}
	g := in.Group
	if e := flowCheckExisting(cur.Catalog, g, b); e != nil {
		return result, e
	}
	prev, exists := b.Groups[g.ID]
	if !exists && in.Action != "create" {
		return result, problem(404, "未找到转发组")
	}
	var c spec.Catalog
	var e error
	switch in.Action {
	case "create":
		if exists || len(b.Groups) >= 64 {
			return result, problem(409, "组编号已存在或超过 64 组")
		}
	case "edit":
	case "delete":
		g = prev.Group
		c = cleanForwardGroup(cur.Catalog, g)
		result.State = prev
	case "switch", "auto":
		choice := g.Selected
		g = prev.Group
		if g.Paused || g.Selected == choice || prev.Signature != groupBinding(cur.Catalog, g) {
			return result, problem(409, "组已暂停、成员未改变或模板有更新，请先同步")
		}
		for _, v := range cur.Catalog.Services {
			if v.Owner == g.owner() && v.Disabled {
				return result, problem(409, "子规则已停用，请复核目标限制后重新同步")
			}
		}
		states, e := inspectForward(tx, cur, prev, time.Now())
		if e != nil {
			return result, e
		}
		if !slices.ContainsFunc(states, func(v groupSignal) bool { return v.Member == choice && v.OK }) {
			return result, problem(409, "所选成员未通过全部节点检查")
		}
		g.Selected = choice
	case "sync":
		g = prev.Group
	case "pause":
		g = prev.Group
		g.Paused = true
	case "resume":
		g = prev.Group
		g.Paused = false
	default:
		return result, problem(422, "不支持的转发组操作")
	}
	if in.Action == "edit" && !prev.Group.Paused && !g.Paused && g.Selected != prev.Group.Selected &&
		slices.ContainsFunc(prev.Group.Members, func(m forwardMember) bool { return m.ID == g.Selected }) {
		samples, e := inspectForward(tx, cur, prev, time.Now())
		if e != nil {
			return result, e
		}
		if !slices.ContainsFunc(samples, func(v groupSignal) bool { return v.Member == g.Selected && v.OK }) {
			return result, problem(409, "选择的备用成员尚未就绪，请先同步并核对回执")
		}
	}
	if in.Action != "delete" {
		result.State, c, e = compileForward(cur, g)
		if e != nil {
			return result, e
		}
	}
	next, e := checkedCatalog(tx, g.owner(), cur, c)
	if e != nil {
		return result, e
	}
	if in.Action == "switch" || in.Action == "auto" {
		// During a selection change, previously reviewed internal stages and
		// every unrelated service are immutable. A full resync has its own review.
		selected := map[string]bool{}
		for _, r := range g.Rules {
			selected[g.service(r.ID, "", 0)] = true
		}
		if !reflect.DeepEqual(targetUnaffected(cur.Plan, selected), targetUnaffected(next.Plan, selected)) {
			return result, problem(409, "选择成员还会调整其他监听，请重新预览并同步")
		}
	}
	// A new child may not silently displace another customer's automatic port.
	ruleID := map[string]string{}
	for _, x := range g.Rules {
		ruleID[g.service(x.ID, "", 0)] = x.ID
	}
	shown := map[string][]string{}
	before := map[[2]string]string{}
	for _, r := range cur.Plan.Routes {
		if !strings.HasPrefix(r.ServiceID, g.prefix()) {
			before[[2]string{r.ServiceID, r.Entry}] = r.Endpoint
		}
	}
	for _, r := range next.Plan.Routes {
		k := [2]string{r.ServiceID, r.Entry}
		if v, ok := before[k]; ok && v != r.Endpoint {
			return result, problem(409, "此次编排会挪用其他线路已分配的端口")
		}
		if key := ruleID[r.ServiceID]; key != "" {
			shown[key] = append(shown[key], r.Endpoint)
			result.Public = append(result.Public, r)
		}
	}
	result.State.Public = nil
	for _, v := range g.Rules {
		if len(shown[v.ID]) > 0 {
			result.State.Public = append(result.State.Public, groupPublic{Rule: v.ID, Endpoints: shown[v.ID]})
		}
	}
	result.Nodes, e = required(tx, cur.Plan, next.Plan)
	if e != nil {
		return result, e
	}
	beforeOrder, e := orderForwardStages(cur.Plan, prev)
	if e != nil {
		return result, e
	}
	afterOrder, e := orderForwardStages(next.Plan, result.State)
	if e != nil {
		return result, e
	}
	sortForwardNodes(result.Nodes, beforeOrder, afterOrder)
	result.Changes = next.Plan.Changes
	if len(result.Changes) == 0 {
		result.Changes = []string{"仅保存转发组、成员顺序和切换策略"}
	}
	result.Next = next
	return result, nil
}

func submitForward(tx *sql.Tx, cur snapshot, p forwardPreview, action string) (spec.Job, error) {
	job := identity.Random()
	if err := persist.Save(tx, groupJobKey, forwardPending{Job: job, Action: action, State: p.State}); err != nil {
		return spec.Job{}, err
	}
	if err := audit(tx, "admin", "forward_group_"+action, fmt.Sprintf("group=%s choice=%s job=%s", p.State.Group.ID, p.State.Group.Selected, job)); err != nil {
		return spec.Job{}, err
	}
	return startDeployment(tx, p.State.Group.owner(), job, cur, p.Next, p.Nodes)
}

func init() { register(module{Routes: (*Server).forwardRoutes, Run: runForwardMonitor}) }
func (s *Server) forwardRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "POST /forward-groups/speed", s.forwardSpeed)
	s.adminRoute(mux, "GET /forward-groups", func(r *http.Request) (any, error) { return s.forwardOperation(r, "read") })
	s.adminRoute(mux, "POST /forward-groups/preview", func(r *http.Request) (any, error) { return s.forwardOperation(r, "preview") })
	s.adminRoute(mux, "POST /forward-groups/apply", func(r *http.Request) (any, error) { return s.forwardOperation(r, "apply") })
}
func (s *Server) forwardOperation(r *http.Request, mode string) (any, error) {
	cookie, e := r.Cookie(cookieName)
	if e != nil {
		return nil, problem(403, "仅限主管理员会话")
	}
	session := identity.Hash(cookie.Value)
	var input forwardInput
	var reply any
	var receipt struct {
		Ticket string `json:"ticket"`
	}
	if mode == "preview" {
		if e = decode(r, &input); e != nil {
			return nil, e
		}
		if input.Action == "auto" {
			return nil, problem(422, "请使用手动切换")
		}
		if input.Action == "create" && input.Group.ID == "" {
			input.Group.ID = "fg-" + identity.Random()
		}
	} else if mode == "apply" {
		if e = decode(r, &receipt); e != nil {
			return nil, e
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e = s.db.Update(func(tx *sql.Tx) error {
		now := time.Now()
		if !now.Before(s.sessions[session]) {
			return problem(401, "登录已过期")
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		b, e := readForwardBook(tx)
		if e != nil {
			return e
		}
		if mode == "read" {
			for id, v := range b.Groups {
				v.Samples, e = inspectForward(tx, cur, v, now)
				if e != nil {
					return e
				}
				if groupBinding(cur.Catalog, v.Group) != v.Signature {
					v.Warning = "模板、规则组或主机有变化，请预览同步"
				}
				b.Groups[id] = v
			}
			reply = struct {
				forwardBook
				Revision int64 `json:"revision"`
			}{b, cur.Revision}
			return nil
		}
		if active, e := active(tx); e != nil {
			return e
		} else if active.Job.ID != "" {
			return problem(409, "有配置作业尚未完成，请等待节点回执")
		}
		var ticket forwardApproval
		if mode == "apply" {
			e = persist.Load(tx, groupPreviewKey, &ticket)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			if receipt.Ticket == "" || ticket.Expires <= now.Unix() || ticket.Session != session || !identity.Matches(ticket.Digest, identity.Hash(receipt.Ticket)) {
				return problem(409, "确认已过期、已使用或不属于本次会话")
			}
			input = ticket.Input
		}
		p, e := buildForwardPreview(tx, cur, b, input)
		if e != nil {
			return e
		}
		sig := memberHash([]any{input, p.State, p.Nodes, p.Next.Catalog, p.Next.Plan.Listeners})
		if mode == "preview" {
			p.Ticket = identity.Random()
			ticket = forwardApproval{Input: input, Session: session, Digest: identity.Hash(p.Ticket), Hash: sig, Expires: now.Add(5 * time.Minute).Unix()}
			reply = p
			return persist.Save(tx, groupPreviewKey, ticket)
		}
		if sig != ticket.Hash {
			return problem(409, "影响范围变化，请重新预览")
		}
		job, e := submitForward(tx, cur, p, input.Action)
		if e != nil {
			return e
		}
		reply = jobSummary(job)
		return persist.Save(tx, groupPreviewKey, forwardApproval{})
	})
	return reply, e
}
func runForwardMonitor(ctx context.Context, s *Server) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if e := s.monitorForward(now); e != nil {
				log.Print("转发组状态更新失败，请核对控制器存储和作业")
			}
		}
	}
}
