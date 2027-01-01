package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (svc *recordService) kick() {
	select {
	case svc.wake <- struct{}{}:
	default:
	}
}

func (s *Server) auditLifecycle(r *http.Request, cmd recordCommand, p *recordPolicy) (any, error) {
	svc := &s.records
	if p.Generation != cmd.Policy.Generation || p.Version != cmd.Policy.Version {
		return nil, problem(409, "插件设置已更新，请刷新")
	}
	if cmd.Action == "purge" && cmd.Ref != "DELETE" {
		return nil, problem(422, "请填写 DELETE 确认清理")
	}
	if p.Enabled {
		return nil, problem(409, "请先在审计中心停止采集，等待节点补报")
	}
	if (cmd.Action == "install") == p.Installed {
		return nil, problem(409, "插件安装状态已更改")
	}
	next := *p
	next.Generation++
	next.Installed = cmd.Action != "uninstall"
	if err := s.approveLifecycle(r, cmd.lifecycleApproval, func(tx *sql.Tx) error {
		if cmd.Action != "purge" {
			if err := persist.Save(tx, recordKey, next); err != nil {
				return err
			}
		}
		return audit(tx, "admin", "plugin_"+cmd.Action, "connection-audit "+cmd.Reason)
	}, func() {
		if cmd.Action != "purge" {
			svc.policy.Store(&next)
		}
	}); err != nil {
		return nil, err
	}
	svc.uploads.Lock()
	defer svc.uploads.Unlock()
	if cmd.Action == "purge" {
		a, err := s.archiveDB()
		if err != nil {
			return nil, err
		}
		if err = a.Purge(); err != nil {
			return nil, problem(409, "清理失败，请先检查保全记录和审计存储")
		}
		next.PurgedThrough = time.Now().UnixMilli()
		next.Previous = nil
		if err = s.db.Update(func(tx *sql.Tx) error { return persist.Save(tx, recordKey, next) }); err != nil {
			return nil, err
		}
		svc.policy.Store(&next)
		svc.mu.Lock()
		svc.status = map[string]recordSource{}
		svc.mu.Unlock()
		return next, nil
	}
	svc.kick()
	if !next.Installed {
		svc.store.Lock()
		a := svc.archive
		svc.archive = nil
		svc.store.Unlock()
		svc.mu.Lock()
		svc.status = map[string]recordSource{}
		svc.cacheMu.Lock()
		svc.cache = nil
		svc.cacheMu.Unlock()
		svc.mu.Unlock()
		if a != nil {
			if err := a.Close(); err != nil {
				return nil, err
			}
		}
	}
	return next, nil
}

type auditInquiry struct {
	request spec.AuditRead
	result  chan localAuditReply
}
type localAuditReply struct {
	ID     string         `json:"id"`
	Rows   []evidence.Row `json:"rows"`
	Failed bool           `json:"failed"`
}

func (s *Server) sendAuditPolicy(reply *spec.Reply, id string, drivers []string) {
	p := s.records.policy.Load()
	if p == nil || !p.Installed || !slices.Contains(drivers, spec.AuditFeature) {
		return
	}
	v2 := slices.Contains(drivers, spec.AuditWireFeature)
	local := slices.Contains(p.Local, id)
	if !v2 && (local || p.LimitKbps > 0 || len(p.Services) > 0) {
		return
	}
	reply.Features = append(reply.Features, spec.AuditFeature)
	enabled := p.Enabled && p.allows(id)
	if enabled {
		reply.Features = append(reply.Features, spec.AuditCollect)
	}
	if v2 {
		reply.Features = append(reply.Features, spec.AuditWireFeature)
		s.records.mu.Lock()
		task := s.records.queries[id]
		s.records.mu.Unlock()
		if enabled || task != nil {
			reply.Audit = &spec.AuditLease{Services: p.Services, Local: local, Months: p.Months, LimitKbps: p.LimitKbps}
			if task != nil && local {
				reply.Audit.Query = &task.request
			}
		}
	}
}

// A local search is answered only by the enrolled node named by the admin.
// No record bodies or query terms are written to the controller's task DB.
func (s *Server) auditReply(w http.ResponseWriter, r *http.Request) {
	peer := nodePeer(r)
	if peer == nil || authorized(s.db, peer) != nil {
		write(w, nil, problem(403, "节点认证失败"))
		return
	}
	svc := &s.records
	svc.mu.Lock()
	task := svc.queries[peer.Subject.CommonName]
	svc.mu.Unlock()
	if task == nil {
		write(w, nil, problem(409, "本次查询已结束"))
		return
	}
	var v localAuditReply
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	if decode(r, &v) != nil || v.ID != task.request.ID || len(v.Rows) > 5001 || time.Now().UnixMilli() > task.request.Deadline {
		write(w, nil, problem(422, "本地记录响应与请求不符"))
		return
	}
	select {
	case task.result <- v:
	default:
	}
	write(w, map[string]bool{"received": true}, nil)
}
func (s *Server) localRecords(r *http.Request, cmd recordCommand, object string, p *recordPolicy) (any, error) {
	node := cmd.Local
	if !slices.Contains(p.Local, node) {
		return nil, problem(422, "请选择本地留存节点")
	}
	var raw []byte
	switch cmd.Action {
	case "search", "export":
		cmd.Filter.Node = node
		if e := cmd.Filter.Validate(); e != nil {
			return nil, problem(422, e.Error())
		}
		if cmd.Filter.Account != "" || cmd.Filter.Service != "" || cmd.Filter.IX != "" {
			return nil, problem(422, "本地记录请按时间、地址、端口或会话查询，归属会在返回后补充")
		}
		raw, _ = json.Marshal(cmd.Filter)
	case "hold", "release":
		if len(cmd.IDs) < 1 || len(cmd.IDs) > 100 {
			return nil, problem(422, "请选择 1–100 条记录")
		}
	case "purge":
		if p.Enabled || cmd.Ref != "DELETE" {
			return nil, problem(422, "停止采集后填写 DELETE 确认清理")
		}
	default:
		return nil, problem(400, "未知审计操作")
	}
	item := &auditInquiry{request: spec.AuditRead{ID: identity.Random(), Action: cmd.Action, Ref: cmd.Ref, Filter: raw, IDs: cmd.IDs, Deadline: time.Now().Add(16 * time.Second).UnixMilli()}, result: make(chan localAuditReply, 1)}
	note := fmt.Sprintf("%s %s", node, object)
	if cmd.Action == "search" {
		if e := audit(s.db, "admin", "records_local_search", note); e != nil {
			return nil, e
		}
	} else {
		if cmd.Ref == "" {
			return nil, problem(422, "请填写调查或保全编号")
		}
		if e := s.approveLifecycle(r, cmd.lifecycleApproval, func(tx *sql.Tx) error { return audit(tx, "admin", "records_local_"+cmd.Action, note) }); e != nil {
			return nil, e
		}
	}
	svc := &s.records
	svc.mu.Lock()
	svc.queries[node] = item
	svc.mu.Unlock()
	defer func() { svc.mu.Lock(); delete(svc.queries, node); svc.mu.Unlock() }()
	s.wakeNode(node)
	timer := time.NewTimer(time.Until(time.UnixMilli(item.request.Deadline)))
	defer timer.Stop()
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-timer.C:
		return nil, problem(504, "节点未及时响应，请确认在线状态、版本和本机采集权限")
	case v := <-item.result:
		if v.Failed {
			return nil, problem(409, "本地操作失败，请核对磁盘、保全状态或缩小时间范围")
		}
		if cmd.Action != "search" && cmd.Action != "export" {
			return map[string]int{"affected": len(cmd.IDs)}, nil
		}
		for i := range v.Rows {
			row := &v.Rows[i]
			if row.Node != node || row.Seq <= 0 || row.Kind != "gap" && row.Kind != "connection" {
				return nil, errors.New("节点返回了无效的本地记录")
			}
			row.Paths = nil
			if row.Kind == "connection" {
				if row.Event == nil || !validConnection(*row.Event) || row.Event.Revision != row.Revision {
					return nil, problem(422, "本地连接记录校验失败")
				}
				idx, err := s.recordLookup(row.Revision)
				if err != nil {
					return nil, err
				}
				if idx != nil {
					idx.attribute(row)
				}
			}
		}
		if cmd.Action == "export" {
			return s.exportRecordRows(v.Rows, cmd, note)
		}
		return map[string]any{"rows": v.Rows[:min(100, len(v.Rows))], "more": len(v.Rows) > 100}, nil
	}
}

// Notices deliberately contain only a node ID and the operational problem.
func (s *Server) auditConditions(next map[string]string, now time.Time) {
	svc := &s.records
	p := svc.policy.Load()
	if p == nil || !p.Installed {
		return
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.fault {
		next["audit/storage"] = "连接审计存储不可用，请检查磁盘和存储服务"
	}
	if svc.capacity {
		next["audit/space"] = "连接审计档案达到容量预警值"
	}
	if !p.Enabled {
		return
	}
	for id, x := range svc.status {
		if !p.allows(id) {
			continue
		}
		k := "audit/" + id + "/"
		if x.Lost > 0 {
			next[k+"loss"] = id + " 连接审计发现缺口，请核对记录"
		}
		if x.Fault {
			next[k+"disk"] = id + " 连接审计写盘失败"
		}
		if x.Queued >= 800 || x.Delay >= 30000 {
			next[k+"delay"] = id + " 连接审计补报积压"
		}
		if now.UnixMilli()-x.At > 90000 {
			next[k+"gone"] = id + " 连接审计长时间未收到回执"
		}
	}
}
