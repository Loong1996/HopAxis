package control

import (
	"database/sql"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (cmd selfCommand) check(db persist.DB, r *http.Request, admin bool) (snapshot, selfRecord, error) {
	var cur snapshot
	var rec selfRecord
	if cmd.Account == "" {
		return cur, rec, problem(400, "请提交确认时的账户")
	}
	if !admin {
		uid, err := commercePrincipal(db, r)
		if err != nil || uid != cmd.Account {
			return cur, rec, problem(401, "登录状态已变更")
		}
	} else {
		var enabled bool
		var sponsor sql.NullString
		if err := db.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", cmd.Account).Scan(&enabled, &sponsor); err != nil {
			return cur, rec, err
		}
		if !enabled && cmd.Action == "grant" {
			return cur, rec, problem(409, "账户已停用")
		}
	}
	cur, err := current(db)
	if err != nil {
		return cur, rec, err
	}
	rec, err = selfLoad(db, cmd.Account)
	if err != nil {
		return cur, rec, err
	}
	if cur.Revision != cmd.Revision || rec.Version != cmd.Version {
		return cur, rec, problem(409, "规则或授权已更新，请刷新")
	}
	d, err := active(db)
	if err != nil {
		return cur, rec, err
	}
	if d.Job.ID != "" && cmd.Action != "disable" {
		return cur, rec, problem(409, "变更处理中，请稍后刷新")
	}
	return cur, rec, nil
}

func (s *Server) selfGrantChange(r *http.Request, cmd selfCommand) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		cur, rec, err := cmd.check(tx, r, true)
		if err != nil {
			return err
		}
		switch cmd.Action {
		case "disable":
			rec.Grant.Enabled = false
		case "grant":
			if cmd.Grant == nil {
				return problem(400, "缺少授权范围")
			}
			g := *cmd.Grant
			if g.Limit < 1 || g.Limit > 5000 || g.First < 1 || g.First > g.Last || g.Last > 65535 {
				return problem(422, "请核对规则数量和入口端口范围")
			}
			rec.Binding = selfBinding(cur.Catalog, g)
			if rec.Binding == "" {
				return problem(422, "请明确选择有效模板与落地，并填写公开别名")
			}
			count := 0
			for _, v := range cur.Catalog.Services {
				if !rec.owns(cmd.Account, v) {
					continue
				}
				count++
				if !v.Disabled && !selfAllowed(g, v) {
					return problem(409, "请先停用超出授权范围的规则")
				}
			}
			if count > g.Limit {
				return problem(409, "现有规则超出新限额，请先回收")
			}
			for _, route := range cur.Plan.Routes {
				if rec.Owned[route.ServiceID] && !selfPortAllowed(g, route) {
					return problem(409, "现有规则的映射端口超出授权范围，请先停用")
				}
			}
			g.Enabled = true
			rec.Grant = g
		}
		rec.Version++
		if err = persist.Save(tx, "selfservice/"+cmd.Account, rec); err != nil {
			return err
		}
		return audit(tx, "admin", "selfservice_"+cmd.Action, cmd.Account)
	})
}

func (cmd selfCommand) catalog(cur snapshot, rec selfRecord, admin bool) (spec.Catalog, string, error) {
	c := cur.Catalog
	c.Services = slices.Clone(c.Services)
	index, count := -1, 0
	for i, v := range c.Services {
		if !rec.owns(cmd.Account, v) {
			continue
		}
		count++
		if cmd.ID == v.ID {
			index = i
		}
	}
	if admin {
		switch cmd.Action {
		case "stop_all":
			for i, v := range c.Services {
				if rec.owns(cmd.Account, v) {
					c.Services[i].Disabled = true
				}
			}
		case "delete_all":
			c.Services = slices.DeleteFunc(c.Services, func(v spec.Service) bool { return rec.owns(cmd.Account, v) })
		default:
			return c, "", problem(400, "不支持的操作")
		}
		if count == 0 {
			return c, "", problem(404, "没有自助规则")
		}
		return c, "", nil
	}
	if cmd.Grant != nil {
		return c, "", problem(403, "无权设置授权")
	}
	if cmd.Action != "create" && index < 0 {
		return c, "", problem(404, "未找到规则")
	}
	g := rec.Grant
	id := cmd.ID
	switch cmd.Action {
	case "delete":
		c.Services = slices.Delete(c.Services, index, index+1)
	case "stop":
		c.Services[index].Disabled = true
	case "create", "update", "start":
		if !g.Enabled || rec.Binding == "" || rec.Binding != selfBinding(c, g) {
			return c, "", problem(403, "自助授权不可用，请联系管理员")
		}
		if cmd.Action == "create" {
			if cmd.ID != "" {
				return c, "", problem(400, "规则编号由系统分配")
			}
			if count >= g.Limit {
				return c, "", problem(409, "规则数量已达上限")
			}
			id = "ss-" + identity.Random()
			index = len(c.Services)
			c.Services = append(c.Services, spec.Service{ID: id, Owner: "selfservice-" + cmd.Account})
		}
		v := &c.Services[index]
		if cmd.Action == "start" {
			v.Disabled = false
		} else {
			if !selfName(cmd.Name) {
				return c, "", problem(422, "名称须为 1–60 字，不能包含控制字符或首尾空格")
			}
			v.Name = cmd.Name
			v.TemplateID = selfFind(g.Templates, cmd.Account, "t", cmd.Template)
			v.DestinationID = selfFind(g.Destinations, cmd.Account, "d", cmd.Destination)
			v.Port = cmd.Port
		}
		if !selfAllowed(g, *v) {
			return c, "", problem(403, "模板、落地或端口超出授权范围")
		}
	default:
		return c, "", problem(400, "不支持的操作")
	}
	return c, id, nil
}

// A requested fixed port must not displace existing automatic allocations,
// including subscription routes. NAT public ports must also be in the grant.
func selfPortAllowed(g selfGrant, r spec.Route) bool {
	_, raw, err := net.SplitHostPort(r.Endpoint)
	port, e := strconv.Atoi(raw)
	return err == nil && e == nil && port >= g.First && port <= g.Last
}

func selfCheckRoutes(old, next spec.Plan, rec selfRecord, id string) error {
	byID := map[string][]spec.Route{}
	for _, r := range old.Routes {
		if !rec.Owned[r.ServiceID] {
			byID[r.ServiceID] = append(byID[r.ServiceID], r)
		}
	}
	for _, r := range next.Routes {
		if r.ServiceID == id {
			if !selfPortAllowed(rec.Grant, r) {
				return problem(409, "映射后的端口超出授权范围")
			}
		} else if !rec.Owned[r.ServiceID] {
			rows := byID[r.ServiceID]
			if len(rows) == 0 || !reflect.DeepEqual(rows[0], r) {
				return problem(409, "端口不可用，请更换端口")
			}
			byID[r.ServiceID] = rows[1:]
		}
	}
	for _, rows := range byID {
		if len(rows) > 0 {
			return problem(409, "请更换端口")
		}
	}
	return nil
}

func (s *Server) selfWrite(r *http.Request, admin bool) (any, error) {
	var cmd selfCommand
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	if cmd.Action == "grant" || cmd.Action == "disable" {
		if !admin {
			return nil, problem(403, "需要管理员权限")
		}
		return nil, s.selfGrantChange(r, cmd)
	}
	cur, rec, err := cmd.check(s.db, r, admin)
	if err != nil {
		return nil, err
	}
	c, id, err := cmd.catalog(cur, rec, admin)
	if err != nil {
		return nil, err
	}
	if reflect.DeepEqual(c.Services, cur.Catalog.Services) {
		return nil, problem(409, "规则没有变化，请刷新后重试")
	}
	actor := "selfservice:portal:" + cmd.Account
	if admin {
		actor = "selfservice:admin:" + cmd.Account
	}
	p, err := s.preview(actor, cur.Revision, c, nil)
	if err != nil {
		return nil, problem(409, "无法生成配置，请检查端口及资源组合")
	}
	// Like apply, but session, ownership, grant and audit must be committed
	// alongside the job. Never publish the preview ID or the raw job/plan.
	s.mu.Lock()
	defer s.mu.Unlock()
	defer delete(s.plans, p.ID)
	preview, ok := s.plans[p.ID]
	if !ok || preview.actor != actor || time.Now().After(preview.expires) {
		return nil, problem(409, "预览已过期，请刷新")
	}
	var result any
	err = s.db.Update(func(tx *sql.Tx) error {
		cur, rec, e := cmd.check(tx, r, admin)
		if e != nil {
			return e
		}
		next := preview.next
		if !admin && (cmd.Action == "create" || cmd.Action == "update" || cmd.Action == "start") {
			if e := checkAccountEntries(tx, cmd.Account, id, next.Plan); e != nil {
				return e
			}
		}
		if e = authorizeRemoval(tx, actor, cur.Catalog, next.Catalog); e != nil {
			return problem(409, "资源已受保护，请刷新")
		}
		if e = selfCheckRoutes(cur.Plan, next.Plan, rec, id); e != nil {
			return e
		}
		nodes, e := required(tx, cur.Plan, next.Plan)
		if e != nil {
			return problem(409, "节点暂不可用，请稍后重试或联系管理员")
		}
		row, e := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", p.ID, "{}")
		if e != nil {
			return e
		}
		if next.Revision, e = row.LastInsertId(); e != nil {
			return e
		}
		j := spec.Job{ID: p.ID, Revision: next.Revision, Actor: actor, Changes: next.Plan.Changes, Nodes: nodes, Status: "pending", CreatedAt: time.Now().UTC()}
		d := deployment{Job: j, Previous: cur, Next: next}
		if e = audit(tx, actor, "selfservice_"+cmd.Action, cmd.Account+"/"+id+"/"+p.ID); e != nil {
			return e
		}
		if e = d.advance(tx); e != nil {
			return problem(409, "暂时无法下发规则，请联系管理员")
		}
		// Retain IDs from the committed version until a deletion is ACKed. On
		// rollback the old rules remain manageable. Prune on the next mutation.
		owned := map[string]bool{}
		for _, v := range cur.Catalog.Services {
			if rec.owns(cmd.Account, v) {
				owned[v.ID] = true
			}
		}
		if cmd.Action == "create" {
			owned[id] = true
		}
		rec.Owned = owned
		rec.Job = j.ID
		rec.Version++
		result = map[string]string{"status": d.Job.Status, "id": id}
		return persist.Save(tx, "selfservice/"+cmd.Account, rec)
	})
	return result, err
}
