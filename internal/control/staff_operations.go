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

type staffCommand struct {
	Username  string `json:"username"`
	Version   int64  `json:"version"`
	Revision  int64  `json:"revision"`
	ServiceID string `json:"service_id"`
	Action    string `json:"action"`
}

// Keep only the last preview per operator, bound to one browser session. The
// action, target and restart token come exclusively from the server on apply.
type staffTicket struct {
	Command                       staffCommand
	Digest, Session, RestartToken string
	Expires                       time.Time
}

const staffTicketKey = "staff/preview/v1/"

type staffImpact struct {
	Ticket    string    `json:"ticket"`
	ServiceID string    `json:"service_id"`
	Name      string    `json:"name"`
	Action    string    `json:"action"`
	Revision  int64     `json:"revision"`
	Nodes     int       `json:"nodes"`
	Entries   int       `json:"entries"`
	Public    bool      `json:"public"`
	Expires   time.Time `json:"expires_at"`
}

func (c staffCommand) allowed(a staffAccount) bool {
	if a.Profile.Role != "operator" || c.Username != a.Profile.Username || c.Version != a.Profile.Version {
		return false
	}
	for _, op := range a.Profile.Operations {
		if op.ServiceID == c.ServiceID && slices.Contains(op.Actions, c.Action) {
			return true
		}
	}
	return false
}

// Compare every route and listener outside the target, including shared
// transits and backup exits. A fixed port must not displace an automatic one.
func staffOtherPlan(p spec.Plan, id string) spec.Plan {
	const target, other = 1, 2
	refs := make(map[string]int, len(p.Listeners))
	var out spec.Plan
	for _, r := range p.Routes {
		mask := target
		if r.ServiceID != id {
			out.Routes = append(out.Routes, r)
			mask = other
		}
		for _, key := range r.ListenerIDs {
			refs[key] |= mask
		}
		for _, alt := range r.RelayPaths {
			for _, k := range alt.ListenerIDs {
				refs[k] |= mask
			}
			for _, branch := range alt.Exits {
				for _, listener := range branch.ListenerIDs {
					refs[listener] |= mask
				}
				refs[branch.ListenerID] |= mask
			}
		}
		for _, branch := range r.Exits {
			for _, listener := range branch.ListenerIDs {
				refs[listener] |= mask
			}
			refs[branch.ListenerID] |= mask
		}
	}
	// Reverse tunnel carriers are referenced by the entry's RelayID.
	for _, l := range p.Listeners {
		if l.Tunnel != nil {
			refs[l.Tunnel.RelayID] |= refs[l.ID]
		}
	}
	for _, l := range p.Listeners {
		if refs[l.ID] != target || (l.ServiceID != "" && l.ServiceID != id) {
			out.Listeners = append(out.Listeners, l)
		}
	}
	return out
}

func (t staffTicket) plan(tx *sql.Tx, a staffAccount, cur snapshot) (snapshot, []string, error) {
	cmd := t.Command
	var next snapshot
	denied := problem(403, "该线路或操作未获授权，请联系超级管理员")
	if !cmd.allowed(a) {
		return next, nil, denied
	}
	if cur.Revision != cmd.Revision {
		return next, nil, problem(409, "配置已有更新，请刷新后重新预览")
	}
	index, err := staffServices(tx, cur.Catalog)
	if err != nil {
		return next, nil, err
	}
	i, ok := index[cmd.ServiceID]
	if !ok || a.Bindings[cmd.ServiceID] != staffBinding(cur.Catalog, cur.Catalog.Services[i]) {
		return next, nil, denied
	}
	d, err := active(tx)
	if err != nil {
		return next, nil, err
	}
	if d.Job.ID != "" {
		return next, nil, problem(409, "已有变更正在下发或回退，请稍后重试")
	}
	// Never accept a client-provided catalog, partial service, port or token.
	c := cur.Catalog
	c.Services = slices.Clone(c.Services)
	v := &c.Services[i]
	switch cmd.Action {
	case "start", "stop":
		if v.Disabled == (cmd.Action == "stop") {
			return next, nil, problem(409, "线路已处于该状态，请刷新")
		}
		v.Disabled = cmd.Action == "stop"
	case "restart":
		if v.Disabled || t.RestartToken == "" {
			return next, nil, problem(409, "只能重启已启用的线路")
		}
		v.RestartToken = t.RestartToken
	default:
		return next, nil, denied
	}
	resolved, err := planner.ResolveCatalog(c)
	if err != nil || !reflect.DeepEqual(c, resolved) {
		return next, nil, problem(409, "线路资源需要超级管理员核对")
	}
	if err = authorizeRemoval(tx, "staff:"+cmd.Username, cur.Catalog, c); err != nil {
		return next, nil, problem(409, "资源已受保护，请联系超级管理员")
	}
	plan, err := planner.Build(c, cur.Plan)
	if err != nil || !reflect.DeepEqual(staffOtherPlan(cur.Plan, v.ID), staffOtherPlan(plan, v.ID)) {
		return next, nil, problem(409, "端口不可用或会影响其他线路，请联系超级管理员")
	}
	nodes, err := required(tx, cur.Plan, plan)
	if err != nil || len(nodes) == 0 {
		return next, nil, problem(409, "节点未就绪或缺少所需能力，请联系超级管理员")
	}
	return snapshot{Catalog: c, Plan: plan}, nodes, nil
}

func (t staffTicket) impact(token string, before, after spec.Plan, name string, nodes int) staffImpact {
	cmd := t.Command
	out := staffImpact{Ticket: token, ServiceID: cmd.ServiceID, Name: name, Action: cmd.Action, Revision: cmd.Revision, Nodes: nodes, Expires: t.Expires}
	p := after
	if cmd.Action == "stop" {
		p = before
	}
	for _, l := range p.Listeners {
		if l.ServiceID == cmd.ServiceID && l.Role == "entry" {
			out.Entries++
			for _, source := range l.Allow {
				out.Public = out.Public || strings.HasSuffix(source, "/0")
			}
		}
	}
	return out
}

func (s *Server) staffOperation(r *http.Request, apply bool) (any, error) {
	p := r.Context().Value(principalKey{}).(principal)
	if p.staff == nil || p.scope != "staff" || p.actor != "staff:"+p.staff.Username {
		return nil, problem(403, "请使用已授权的线路运维员账号")
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, problem(401, "请重新登录")
	}
	name := p.staff.Username
	session := staffSessionKey(name, cookie.Value)
	var t staffTicket
	var in struct {
		Ticket string `json:"ticket"`
	}
	if apply {
		if err = decode(r, &in); err != nil {
			return nil, err
		}
	} else if err = decode(r, &t.Command); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	err = s.db.Update(func(tx *sql.Tx) error {
		users, err := readStaff(tx)
		if err != nil {
			return err
		}
		a := users[name]
		live := func(now time.Time) bool {
			return now.Before(s.sessions[session]) && a.active(name, now) && a.Profile.Version == p.staff.Version
		}
		if !live(time.Now()) {
			return problem(401, "会话或授权已失效，请重新登录")
		}
		if apply {
			err := persist.Load(tx, staffTicketKey+name, &t)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if in.Ticket == "" || !identity.Matches(t.Digest, identity.Hash(in.Ticket)) ||
				t.Session != session || !time.Now().Before(t.Expires) {
				return problem(409, "确认已失效，请重新预览")
			}
		} else if t.Command.Action == "restart" {
			t.RestartToken = identity.Random()
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		next, nodes, err := t.plan(tx, a, cur)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if !live(now) {
			return problem(401, "会话已到期，请重新登录")
		}
		cmd := t.Command
		detail := fmt.Sprintf("service=%s action=%s revision=%d version=%d", cmd.ServiceID, cmd.Action, cmd.Revision, cmd.Version) + staffSource(r)
		if !apply {
			token := identity.Random()
			t.Digest, t.Session, t.Expires = identity.Hash(token), session, now.Add(2*time.Minute)
			if err = persist.Save(tx, staffTicketKey+name, t); err != nil {
				return err
			}
			v, _ := meteredService(cur.Catalog, cmd.ServiceID)
			result = t.impact(token, cur.Plan, next.Plan, v.Name, len(nodes))
			return audit(tx, p.actor, "staff_preview", detail)
		}
		if !now.Before(t.Expires) {
			return problem(409, "确认已过期，请重新预览")
		}
		j, err := startDeployment(tx, p.actor, identity.Random(), cur, next, nodes)
		if err != nil {
			return err
		}
		if err = persist.Save(tx, staffTicketKey+name, staffTicket{}); err != nil {
			return err
		}
		result = staffJobStatus{j.ID, j.Status, j.UpdatedAt}
		return audit(tx, p.actor, "staff_"+cmd.Action, detail+" job="+j.ID)
	})
	var f *fail
	if errors.As(err, &f) && f.code == 403 {
		// The failed write transaction has rolled back. Never log unvalidated
		// request fields, confirmation tickets or session identifiers.
		if e := audit(s.db, p.actor, "staff_denied", r.Pattern+staffSource(r)); e != nil {
			return nil, e
		}
	}
	return result, err
}
