package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type maintRequest struct {
	Nodes   []string `json:"nodes"`
	Action  string   `json:"action"`
	Version string   `json:"version"`
	Proxy   string   `json:"proxy"`
}

func init() {
	register(module{Schema: `CREATE TABLE IF NOT EXISTS maintenance(
 id TEXT PRIMARY KEY,node TEXT NOT NULL, action TEXT NOT NULL,version TEXT NOT NULL,
 created INTEGER NOT NULL,expires INTEGER NOT NULL,status TEXT NOT NULL,request BLOB,result TEXT NOT NULL DEFAULT '');
 CREATE UNIQUE INDEX IF NOT EXISTS one_task ON maintenance(node) WHERE status='pending';`,
		Routes: (*Server).maintenanceRoutes})
}
func (s *Server) maintenanceRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /maintenance", func(r *http.Request) (any, error) {
		rows, e := s.db.Query("SELECT id,node,action,version,created,expires,status,result FROM maintenance ORDER BY rowid DESC LIMIT 100")
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id, node, action, version, state, result string
			var created, expires int64
			if e = rows.Scan(&id, &node, &action, &version, &created, &expires, &state, &result); e != nil {
				return nil, e
			}
			if state == "pending" && time.Now().Unix() >= expires {
				state = "expired"
			}
			out = append(out, map[string]any{"id": id, "node": node, "action": action, "version": version, "created": time.Unix(created, 0), "status": state, "result": result})
		}
		return out, rows.Err()
	})
	s.adminRoute(mux, "POST /maintenance", func(r *http.Request) (any, error) {
		var req maintRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return nil, s.queueMaintenance(req)
	})
}
func (s *Server) queueMaintenance(req maintRequest) error {
	if len(req.Nodes) == 0 || len(req.Nodes) > 100 {
		return problem(400, "请选择 1 至 100 个节点")
	}
	switch req.Action {
	case "proxy":
		if req.Proxy == "" {
			return problem(422, "请指定代理、direct 或 system")
		}
		if _, e := spec.ProxyAddress(req.Proxy); e != nil {
			return problem(422, e.Error())
		}
		req.Version = ""
	case "upgrade":
		if !spec.ValidVersion(req.Version) {
			return problem(422, "请输入 v2.x.y 格式的已发布版本")
		}
		req.Proxy = ""
	case "rollback":
		req.Version = ""
		req.Proxy = ""
	default:
		return problem(422, "不支持此维护任务")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		now := time.Now().UTC()
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "当前有变更作业，请等待完成后再维护")
		}
		if _, e = tx.Exec("UPDATE maintenance SET request=NULL,status='expired' WHERE status='pending' AND expires<=?", now.Unix()); e != nil {
			return e
		}
		for _, id := range req.Nodes {
			n, e := status(tx, id)
			if e != nil {
				return e
			}
			if !n.Online || !slices.Contains(n.Drivers, "maint-v1") {
				return problem(409, "节点 "+id+" 未在线或未启用维护能力")
			}
			if req.Action != "proxy" && !slices.Contains(n.Drivers, "updates-v1") {
				return problem(409, "节点 "+id+" 未在本机授权升级")
			}
			if req.Action == "upgrade" && req.Version == n.Version {
				return problem(409, "节点 "+id+" 已在运行该版本")
			}
			task := spec.Maintenance{ID: identity.Random(), Node: id, Action: req.Action, Version: req.Version, Proxy: req.Proxy, Created: now, Expires: now.Add(15 * time.Minute)}
			raw, e := json.Marshal(task)
			if e != nil {
				return e
			}
			if _, e = tx.Exec("INSERT INTO maintenance(id,node,action,version,created,expires,status,request) VALUES(?,?,?,?,?,?,'pending',?)", task.ID, id, task.Action, task.Version, now.Unix(), task.Expires.Unix(), raw); e != nil {
				return problem(409, "该批次重复或节点已有待处理维护任务")
			}
			if e = audit(tx, "admin", "maintenance_"+task.Action, id); e != nil {
				return e
			}
		}
		return nil
	})
}
func maintenanceExchange(tx *sql.Tx, id string, r spec.Report, reply *spec.Reply) error {
	if ack := r.Maintenance; ack != nil {
		if len(ack.Error) > 256 || len(ack.ID) > 80 || len(ack.Version) > 64 || len(ack.ProxyMode) > 15 {
			return problem(400, "无效的维护状态")
		}
		state, detail := "succeeded", ack.Version
		if ack.ProxyMode != "" {
			detail = ack.ProxyMode
		}
		if ack.Error != "" {
			state, detail = "failed", ack.Error
		}
		if _, e := tx.Exec("UPDATE maintenance SET request=NULL,status=?,result=? WHERE id=? AND node=? AND status='pending'", state, detail, ack.ID, id); e != nil {
			return e
		}
		reply.MaintenanceAck = ack.ID
	}
	if reply.Target != nil {
		return nil
	}
	t, e := read[spec.Maintenance](tx, "SELECT request FROM maintenance WHERE node=? AND status='pending' AND expires>?", id, time.Now().Unix())
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	reply.Maintenance = &t
	return nil
}
