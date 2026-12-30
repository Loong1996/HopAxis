package control

import (
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type healthRequest struct {
	Order   []string         `json:"order,omitempty"`
	Confirm bool             `json:"confirm,omitempty"`
	Action  string           `json:"action"`
	Node    string           `json:"node"`
	Version int64            `json:"version"`
	ID      string           `json:"id,omitempty"`
	Check   *healthCheckSpec `json:"check,omitempty"`
}
type healthDetail struct {
	Node      string              `json:"node"`
	Version   int64               `json:"version"`
	Online    bool                `json:"online"`
	Supported bool                `json:"supported"`
	Manifest  spec.HealthManifest `json:"manifest"`
	Active    string              `json:"active,omitempty"`
	Checks    []healthCheck       `json:"checks"`
}

func (b healthBook) view(st spec.NodeStatus) healthDetail {
	v := healthDetail{Node: st.ID, Version: b.Version, Online: st.Online && !st.Diverged, Supported: slices.Contains(st.Drivers, spec.HealthFeature), Manifest: b.Manifest, Checks: b.Checks}
	if b.Active != nil {
		v.Active = b.Active.Check
	}
	if v.Checks == nil {
		v.Checks = []healthCheck{}
	}
	return v
}
func (s *Server) healthRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /health-probes", s.healthRead)
	s.adminRoute(mux, "POST /health-probes", s.healthChange)
}
func (s *Server) healthRead(r *http.Request) (any, error) {
	node := r.URL.Query().Get("node")
	if node == "" || len(node) > 64 {
		return nil, problem(400, "请选择检测主机")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, e := current(s.db)
	if e != nil {
		return nil, e
	}
	if _, ok := getNode(cur.Catalog, node); !ok {
		return nil, problem(404, "未找到节点")
	}
	st, e := status(s.db, node)
	if e != nil {
		return nil, e
	}
	b, e := readHealth(s.db, node)
	if e != nil {
		return nil, e
	}
	return b.view(st), nil
}
func (s *Server) healthChange(r *http.Request) (any, error) {
	var req healthRequest
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if req.Action != "reorder" && req.Order != nil || req.Node == "" || len(req.Node) > 64 || req.Action == "save" && req.ID != "" || req.Action != "save" && req.Check != nil {
		return nil, problem(400, "请核对检测操作与主机")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result healthDetail
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if _, ok := getNode(cur.Catalog, req.Node); !ok {
			return problem(404, "未找到节点")
		}
		st, e := status(tx, req.Node)
		if e != nil {
			return e
		}
		b, e := readHealth(tx, req.Node)
		if e != nil {
			return e
		}
		if req.Version != b.Version {
			return problem(409, "检测配置或本机权限已更新，请刷新")
		}
		if req.Action == "reorder" {
			if req.ID != "" || len(req.Order) == 0 || len(req.Order) != len(b.Checks) {
				return problem(422, "请按当前列表完整排序")
			}
			rows := make([]healthCheck, 0, len(b.Checks))
			for i, id := range req.Order {
				v := b.find(id)
				if v == nil || slices.Contains(req.Order[:i], id) {
					return problem(422, "检查顺序包含重复或未知项目")
				}
				rows = append(rows, *v)
			}
			b.Checks = rows
			b.Version++
			if err := b.save(tx, s, req.Node); err != nil {
				return err
			}
			result = b.view(st)
			return audit(tx, "admin", "health_reorder", req.Node+"/"+memberHash(req.Order))
		}
		if req.Action != "delete" && req.Action != "pause" {
			if !slices.Contains(st.Drivers, spec.HealthFeature) {
				return problem(409, "此节点尚未支持独立检测")
			}
			if !st.Online || st.Diverged {
				return problem(409, "节点离线或配置尚未同步")
			}
		}
		now := time.Now().Unix()
		id := req.ID
		if req.Action == "save" {
			if req.Check == nil || !req.Check.valid() {
				return problem(422, "请核对名称、目标、状态码、间隔、超时和连续次数")
			}
			id = req.Check.ID
		}
		c := b.find(id)
		if c == nil && (req.Action != "save" || id != "") {
			return problem(404, "未找到检测项")
		}
		if req.Action == "save" || req.Action == "resume" || req.Action == "retest" {
			check := req.Check
			if check == nil {
				check = &c.healthCheckSpec
			}
			if !b.permits(*check) {
				return problem(403, "本机未授权该检测目标，请先核对本机许可文件")
			}
			if check.Managed != "" {
				if !req.Confirm {
					return problem(403, "请确认受管网址授权")
				}
				if req.Action == "retest" && now < b.ManagedAfter {
					return problem(429, "受管网址检查需要间隔至少 10 秒")
				}
				if ok, e := managedHealthAllowed(tx, req.Node, *check); e != nil {
					return e
				} else if !ok {
					return problem(403, "未找到当前节点已应用的自管直连 HTTPS 服务，或服务已暂停")
				}
			}
			hosts, e := s.healthProtected(tx)
			if e != nil {
				return e
			}
			if healthEndpointProtected(check.Endpoint, hosts) {
				return problem(403, "禁止检测本机、管理地址或保留地址")
			}
		}
		if c != nil && req.Action != "retest" {
			if e := clearHealthAlert(tx, req.Node, *c); e != nil {
				return e
			}
			if b.Active != nil && b.Active.Check == c.ID {
				b.Active = nil
			}
		}
		switch req.Action {
		case "save":
			if slices.ContainsFunc(b.Checks, func(v healthCheck) bool {
				return v.ID != id && (v.Alias == req.Check.Alias || v.Endpoint == req.Check.Endpoint)
			}) {
				return problem(409, "检测名称或目标重复")
			}
			if c == nil {
				if len(b.Checks) >= 32 {
					return problem(409, "每台主机最多 32 个独立检查项")
				}
				b.Checks = append(b.Checks, healthCheck{Enabled: true})
				c = &b.Checks[len(b.Checks)-1]
				id = identity.Random()
			}
			c.healthCheckSpec = *req.Check
			c.ID = id
			c.invalidate(req.Node)
		case "pause":
			c.Enabled = false
			c.Alert = false
			c.Requested = false
			c.Next = now
		case "resume":
			if c.Enabled {
				return problem(409, "该检查已启用")
			}
			c.Enabled = true
			c.invalidate(req.Node)
		case "retest":
			if !c.Enabled {
				return problem(409, "请先恢复检查")
			}
			if c.Requested || b.Active != nil && b.Active.Check == id || now-c.LastRequest < 10 {
				return problem(429, "该检查已排队或复测过于频繁")
			}
			c.LastRequest = now
			c.Requested = true
			c.Next = now
		case "delete":
			b.Checks = slices.DeleteFunc(b.Checks, func(item healthCheck) bool { return item.ID == id })
		default:
			return problem(400, "未知检测操作")
		}
		b.Version++
		if e := healthRemember(tx, req.Node, len(b.Checks)+len(b.Queue) > 0 || b.Active != nil); e != nil {
			return e
		}
		if e := b.save(tx, s, req.Node); e != nil {
			return e
		}
		persist.Notify(tx, "task", req.Node)
		result = b.view(st)
		return audit(tx, "admin", "health_"+req.Action, req.Node+"/"+id+"/"+memberHash(req.Check))
	})
	return result, err
}
func clearHealthAlert(tx *sql.Tx, node string, c healthCheck) error {
	return recordProbeAlert(tx, nodeProbeEvent{ID: c.ID, Config: c.Config, Node: node, Kind: c.Endpoint.Kind, Alias: c.Alias, EventID: identity.Random(), State: "paused", At: time.Now().Unix()})
}
func emitHealthSample(tx *sql.Tx, node string, c healthCheck) error {
	item := c.History[len(c.History)-1]
	if item.Manual {
		return nil
	}
	if e := checkQuality(tx, c, item); e != nil {
		return e
	}
	return recordProbeAlert(tx, nodeProbeEvent{ID: c.ID, Config: c.Config, Node: node, Kind: c.Endpoint.Kind, Alias: c.Alias, EventID: item.EventID, State: item.State, At: item.At, Message: healthReason[item.Code], LatencyMS: item.LatencyMS, Transition: item.Transition})
}
func (s *Server) revokeHealth(tx *sql.Tx, node string) error {
	b, e := readHealth(tx, node)
	if e != nil {
		return e
	}
	if b.Manifest.State == "" && len(b.Checks)+len(b.Queue) == 0 && b.Active == nil {
		return nil
	}
	for _, c := range b.Checks {
		if e := clearHealthAlert(tx, node, c); e != nil {
			return e
		}
	}
	if b.Active != nil {
		b.Queue = append(b.Queue, *b.Active)
	}
	for _, j := range b.Queue {
		if j.Check != "" {
			continue
		}
		if e := s.healthComplete(tx, node, &b, j, spec.HealthResult{ID: j.Task.ID, State: "unavailable", Code: "authorization"}, time.Now().Unix()); e != nil {
			return e
		}
	}
	if e := healthRemember(tx, node, false); e != nil {
		return e
	}
	b = healthBook{Version: b.Version + 1}
	return b.save(tx, s, node)
}
