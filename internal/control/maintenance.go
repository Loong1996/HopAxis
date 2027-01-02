package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

type maintenanceSelection struct {
	Current  string `json:"current"`
	Previous string `json:"previous"`
}

type maintRequest struct {
	Accelerate bool                            `json:"accelerate,omitempty"`
	Expected   map[string]maintenanceSelection `json:"expected,omitempty"`
	Nodes      []string                        `json:"nodes"`
	Action     string                          `json:"action"`
	Version    string                          `json:"version"`
	Proxy      string                          `json:"proxy"`
}

func init() {
	register(module{Schema: `CREATE TABLE IF NOT EXISTS maintenance(
 id TEXT PRIMARY KEY,node TEXT NOT NULL, action TEXT NOT NULL,version TEXT NOT NULL,
 created INTEGER NOT NULL,expires INTEGER NOT NULL,status TEXT NOT NULL,request BLOB,result TEXT NOT NULL DEFAULT '');
 CREATE UNIQUE INDEX IF NOT EXISTS one_task ON maintenance(node) WHERE status='pending';`,
		Routes: (*Server).maintenanceRoutes})
}
func (s *Server) maintenanceRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "POST /maintenance/ssh", s.sshUpgradeCommand)
	mux.HandleFunc("POST /api/v2/node/maintenance-trigger", s.runSSHTicket)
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
			row := map[string]any{"id": id, "node": node, "action": action, "version": version, "created": time.Unix(created, 0), "status": state, "result": result}
			if p, ok := s.delivery.get(id); ok {
				row["download"] = p
			}
			out = append(out, row)
		}
		return out, rows.Err()
	})
	s.adminRoute(mux, "POST /maintenance", func(r *http.Request) (any, error) {
		var req maintRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if req.Action == "rollback" || req.Action == "downgrade" {
			if e := s.requireRecent(r); e != nil {
				return nil, e
			}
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
	return s.db.Update(func(tx *sql.Tx) error { return queueMaintenanceTx(tx, req, "admin") })
}

// Caller owns Server.mu. All authorized channels use the same maintenance
// queue, expected versions, local opt-in and conflict checks.
func queueMaintenanceTx(tx *sql.Tx, req maintRequest, actor string) error {
	return planMaintenance(tx, req, actor, nil)
}
func planMaintenance(tx *sql.Tx, req maintRequest, actor string, wave map[string]string) error {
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
	if req.Expected != nil && len(req.Expected) != len(req.Nodes) {
		return problem(409, "维护范围已变化，请重新选择节点")
	}
	busy, err := pendingMaintenance(tx)
	if err != nil {
		return err
	}
	if req.Action == "upgrade" || req.Action == "rollback" || req.Action == "downgrade" {
		if e := featureCheck(tx, "updates", req.Nodes...); e != nil {
			return e
		}
	}
	var blocks maintenanceChecks
	for _, id := range req.Nodes {
		if busy[id] {
			return problem(409, "节点 "+id+" 有未结束的维护任务")
		}
		n, e := status(tx, id)
		if e != nil {
			return e
		}
		if n.Diverged || n.Update != nil && n.Update.Busy {
			return problem(409, "节点 "+id+" 正在切换或与控制器版本分歧")
		}
		if !n.Online || !slices.Contains(n.Drivers, "maint-v1") {
			return problem(409, "节点 "+id+" 未在线或未启用维护能力")
		}
		if req.Action != "proxy" && req.Action != "cleanup" && !slices.Contains(n.Drivers, "updates-v1") {
			return problem(409, "节点 "+id+" 未在本机授权升级")
		}
		if req.Action == "upgrade" && !updatecenter.Newer(req.Version, n.Version) {
			return problem(409, "节点 "+id+" 仅可升级至更高的正式版本")
		}
		if req.Action == "downgrade" && (!slices.Contains(n.Drivers, spec.LifecycleFeature) || !updatecenter.HistoryTarget(req.Version) || !updatecenter.Newer(n.Version, req.Version)) {
			return problem(409, "节点 "+id+" 需要支持指定版本回退，目标应为 v2.2.0 起较早正式版")
		}
		target := req.Version
		if req.Action == "rollback" && n.Update != nil {
			target = n.Update.Previous
			if target == "" {
				return problem(409, "节点 "+id+" 还没有上一版本")
			}
		}
		if req.Action != "proxy" && req.Action != "cleanup" {
			if err = guardNodeTarget(tx, id, target, &blocks); err != nil {
				return err
			}
		}
		if req.Expected != nil {
			expected, ok := req.Expected[id]
			if !ok || expected.Current != n.Version || req.Action == "rollback" && expected.Previous != target {
				return problem(409, "节点 "+id+" 版本已变化，请重新确认")
			}
		}
		task := spec.Maintenance{Accelerate: req.Action == "upgrade" && req.Accelerate, ID: identity.Random(), Node: id, Action: req.Action, Version: target, Proxy: req.Proxy, Created: now, Expires: now.Add(15 * time.Minute)}
		if req.Action == "cleanup" {
			if !slices.Contains(n.Drivers, spec.LifecycleFeature) {
				return problem(409, "请先升级节点以支持在线清理")
			}
			key, e := managementNodeKey(tx, id)
			if e != nil {
				return e
			}
			if key == "" {
				return problem(409, "未登记节点")
			}
			task.Recipient = key
			task.Expires = now.Add(5 * time.Minute)
		}
		if wave != nil {
			if _, dispatch := wave[id]; !dispatch {
				continue
			}
			wave[id] = task.ID
		}
		raw, e := json.Marshal(task)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO maintenance(id,node,action,version,created,expires,status,request) VALUES(?,?,?,?,?,?,'pending',?)", task.ID, id, task.Action, task.Version, now.Unix(), task.Expires.Unix(), raw); e != nil {
			return problem(409, "该批次重复或节点已有待处理维护任务")
		}
		persist.Notify(tx, "task", id)
		if e = audit(tx, actor, "maintenance_"+task.Action, id); e != nil {
			return e
		}
	}
	return nil
}
func pendingMaintenance(tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.Query("SELECT node FROM maintenance WHERE status='pending' AND expires>?", time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pending := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		pending[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	kernels, err := pendingKernels(tx)
	if err != nil {
		return nil, err
	}
	for id := range kernels {
		pending[id] = true
	}
	idx, err := pendingSSH(tx)
	if err != nil {
		return nil, err
	}
	for id := range idx {
		pending[id] = true
	}
	return pending, nil
}

func maintenanceExchange(tx *sql.Tx, id string, r spec.Report, reply *spec.Reply) error {
	if ack := r.Maintenance; ack != nil {
		if len(ack.Error) > 256 || len(ack.ID) > 80 || len(ack.Version) > 64 || len(ack.ProxyMode) > 15 {
			return problem(400, "无效的维护状态")
		}
		reply.MaintenanceAck = ack.ID
		pending, err := read[spec.Maintenance](tx, "SELECT request FROM maintenance WHERE node=? AND status='pending' AND expires>?", id, time.Now().Unix())
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Delayed receipts may be acknowledged for cleanup, but never
		// modify another operation or turn an expired task into success.
		if pending.ID != ack.ID || pending.Action == repairAction {
			return nil
		}
		state, detail := "succeeded", ack.Version
		if ack.ProxyMode != "" {
			detail = ack.ProxyMode
		}
		if ack.Error != "" {
			state, detail = "failed", ack.Error
		} else if pending.Action == "cleanup" {
			state, detail = "failed", "在线清理未获确认"
			if ok, e := cleanRecipient(tx, id, pending, r); e != nil {
				return e
			} else if ok && ack.Cleaned && reply.Target == nil && r.Status.Error == "" {
				state, detail = "succeeded", "节点已确认转发监听和策略缓存清理"
			}
		} else if pending.Action != "proxy" && (ack.ProxyMode != "" || ack.Version == "" || ack.Version != r.Status.Version || pending.Version != "" && ack.Version != pending.Version) {
			state, detail = "failed", "实际版本与已确认的维护目标不一致"
		}
		if _, e := tx.Exec("UPDATE maintenance SET request=NULL,status=?,result=? WHERE id=? AND node=? AND status='pending'", state, detail, ack.ID, id); e != nil {
			return e
		}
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
	// This reservation belongs to an approved controller-side SSH repair.
	// No command or credentials are ever sent via the Node heartbeat.
	if t.Action == repairAction {
		return nil
	}
	// A policy can be activated between selection and a later Node exchange.
	if t.Action == "cleanup" {
		if ok, e := cleanRecipient(tx, id, t, r); e != nil {
			return e
		} else if !ok {
			_, e = tx.Exec("UPDATE maintenance SET request=NULL,status=?,result=? WHERE id=? AND node=? AND status='pending'", "failed", "身份或目录已变化，清理取消", t.ID, id)
			return e
		}
	} else if t.Action != "proxy" {
		var blocks maintenanceChecks
		if err := guardNodeTarget(tx, id, t.Version, &blocks); err != nil {
			var refusal *fail
			if !errors.As(err, &refusal) {
				return err
			}
			if _, err = tx.Exec("UPDATE maintenance SET request=NULL,status=?,result=? WHERE id=? AND node=? AND status='pending'", "failed", refusal.Error(), t.ID, id); err != nil {
				return err
			}
			return audit(tx, id, "maintenance_incompatible", t.ID)
		}
	}
	// A historical build understands the idempotent upgrade receipt
	// handshake, but cannot decode a new maintenance verb.
	if t.Action == "downgrade" && r.Status.Version == t.Version && !slices.Contains(r.Status.Drivers, spec.LifecycleFeature) {
		t.Action = "upgrade"
	}
	t.Accelerate = false // panel download preference, never part of the node wire format
	reply.Maintenance = &t
	return nil
}
