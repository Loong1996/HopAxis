package control

import (
	"database/sql"
	"net"
	"net/http"
	"reflect"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (cmd selfCommand) check(db persist.DB, r *http.Request, admin bool) (snapshot, selfRecord, error) {
	var cur snapshot
	var rec selfRecord
	if cmd.Account == "" {
		return cur, rec, problem(400, "请提交确认时的账户")
	}
	if !admin && r != nil {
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
		if !enabled && (!admin || cmd.Action != "delete" && cmd.Action != "stop" && cmd.Action != "stop_all" && cmd.Action != "delete_all" && cmd.Action != "disable" && cmd.Action != "revoke") {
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
	if d.Job.ID != "" && cmd.Action != "disable" && !(cmd.Action == "batch" && cmd.Batch != nil && cmd.Batch.Background && !admin && r != nil) {
		return cur, rec, problem(409, "变更处理中，请稍后刷新")
	}
	return cur, rec, nil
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
