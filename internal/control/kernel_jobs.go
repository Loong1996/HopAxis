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

type kernelRequest struct {
	Action        string              `json:"action"`
	Targets       []spec.KernelTarget `json:"targets"`
	Review        string              `json:"review,omitempty"`
	ConfirmImpact bool                `json:"confirm_impact,omitempty"`
}
type kernelImpact struct {
	Node   string `json:"node"`
	Driver string `json:"driver"`
	Count  int    `json:"count"`
}
type kernelPreview struct {
	Review  string              `json:"review"`
	Action  string              `json:"action"`
	Targets []spec.KernelTarget `json:"targets"`
	Skipped []spec.KernelTarget `json:"skipped"`
	Impact  []kernelImpact      `json:"impact"`
	Expires time.Time           `json:"expires"`
}
type kernelGrant struct {
	Scope   string
	Expires time.Time
	Applied bool
	Request string
}
type kernelPlan struct {
	preview kernelPreview
	work    map[string]kernelWork
	scope   string
}

func (s *Server) buildKernels(tx *sql.Tx, req kernelRequest, now time.Time) (kernelPlan, error) {
	p := kernelPlan{preview: kernelPreview{Action: req.Action, Targets: []spec.KernelTarget{}, Skipped: []spec.KernelTarget{}, Impact: []kernelImpact{}}, work: map[string]kernelWork{}}
	if len(req.Targets) < 1 || len(req.Targets) > 200 || spec.KernelPermission(req.Action) == "" {
		return p, problem(422, "请指定有效操作和 1–200 项节点内核")
	}
	d, e := active(tx)
	if e != nil {
		return p, e
	}
	if d.Job.ID != "" {
		return p, problem(409, "请先等待当前配置变更结束")
	}
	pending, e := pendingMaintenance(tx)
	if e != nil {
		return p, e
	}
	current, e := current(tx)
	if e != nil {
		return p, e
	}
	views := map[string]kernelNodeView{}
	seen := map[string]bool{}
	features, e := readFeatures(tx)
	if e != nil {
		return p, e
	}
	memo := kernelSources{}
	for _, t := range req.Targets {
		if op := spec.KernelPermission(req.Action); op != "refresh" {
			if err := features.allow(t.Node, "kernel-"+op); err != nil {
				return p, err
			}
		}
		id, key := t.Node, t.Node+"/"+t.Driver
		if seen[key] || id == "" || len(id) > 64 || !slices.Contains(spec.KernelNames(), t.Driver) {
			return p, problem(422, "内核目标无效或重复")
		}
		if pending[id] {
			return p, problem(409, "节点 "+id+" 已有待处理维护任务")
		}
		seen[key] = true
		node, ok := views[id]
		if !ok {
			entry, ok := getNode(current.Catalog, id)
			if !ok {
				return p, problem(404, "未找到节点 "+id)
			}
			st, err := status(tx, id)
			if err != nil {
				return p, err
			}
			node, err = s.kernelNodeView(tx, st, entry.Name, memo)
			if err != nil {
				return p, err
			}
			if !node.Supported {
				return p, problem(409, "节点 "+id+" 未连接、正在切换或未上报本版内核能力")
			}
			views[id] = node
		}
		item, ok := node.Find(t.Driver)
		if !ok {
			return p, problem(409, "节点没有报告内核状态")
		}
		if req.Action == "install" && item.State == "ready" {
			p.preview.Skipped = append(p.preview.Skipped, t)
			continue
		}
		w, exists := p.work[id]
		if !exists {
			task := spec.KernelCommand{Node: id, Action: req.Action, Arch: node.Arch, Expected: node.Fingerprint(), Release: node.Version, Manifest: node.Manifest}
			if task.NeedsPackage() && node.Source != "offline" && node.Source != "controller" {
				return p, problem(409, "节点 "+id+" 未指定可信清单或本机分发目录缺少同版内核包")
			}
			w = kernelWork{Job: kernelJob{KernelCommand: task}, Identity: node.binding}
		}
		if t.Version == "" {
			switch req.Action {
			case "install", "upgrade", "repair":
				t.Version = item.Latest
			case "rollback":
				t.Version = item.Previous
			}
		}
		if req.Action != "refresh" && item.Active > 0 {
			p.preview.Impact = append(p.preview.Impact, kernelImpact{Node: id, Driver: t.Driver, Count: item.Active})
			w.Job.Restart = true
		}
		w.Job.Targets = append(w.Job.Targets, t)
		p.work[id] = w
		p.preview.Targets = append(p.preview.Targets, t)
	}
	if len(p.work) > 100 {
		return p, problem(422, "每批最多维护 100 个节点")
	}
	// Bind the approval to the original identities, inventory (including
	// assignment generations and local grants), targets and catalog revision.
	p.scope = packageHash([]any{req.Action, current.Revision, p.work, p.preview.Skipped})
	for id, w := range p.work {
		w.Job.ID, w.Job.Expires = identity.Random(), now.Add(15*time.Minute)
		if err := w.Job.Validate(views[id].KernelInventory, id, views[id].Version, now); err != nil {
			return p, problem(409, id+" · "+err.Error())
		}
		p.work[id] = w
	}
	return p, nil
}

func (s *Server) submitKernels(r *http.Request, preview bool) (any, error) {
	var req kernelRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	err := s.db.Update(func(tx *sql.Tx) error {
		now := time.Now().UTC()
		session := sshSession(r)
		if !now.Before(s.sessions[session]) {
			return problem(401, "登录已过期，请重新登录后预览")
		}
		grants := map[string]kernelGrant{}
		if e := loadKernelData(tx, kernelReviewKey, &grants); e != nil {
			return e
		}
		for id, g := range grants {
			if !now.Before(g.Expires) {
				delete(grants, id)
			}
		}
		key := packageHash([]any{session, req.Action, req.Targets})
		grant, known := grants[req.Review]
		if !preview && (!known || grant.Request != key) {
			return problem(409, "内核预览已过期或选择范围改变，请重新确认")
		}
		q, e := activeKernels(tx)
		if e != nil {
			return e
		}
		if !preview && grant.Applied {
			var history []kernelJob
			if e = loadKernelData(tx, kernelHistoryKey, &history); e != nil {
				return e
			}
			tasks := []kernelJob{}
			for _, w := range q {
				if w.Job.Group == req.Review {
					tasks = append(tasks, w.Job)
				}
			}
			for _, v := range history {
				if v.Group == req.Review {
					tasks = append(tasks, v)
				}
			}
			result = map[string]any{"tasks": tasks}
			return nil
		}
		p, e := s.buildKernels(tx, req, now)
		if e != nil {
			return e
		}
		if preview {
			if len(grants) >= 128 {
				return problem(429, "请等待过期内核预览释放后再试")
			}
			p.preview.Review, p.preview.Expires = identity.Random(), now.Add(5*time.Minute)
			grants[p.preview.Review] = kernelGrant{Scope: p.scope, Expires: p.preview.Expires, Request: key}
			result = p.preview
		} else {
			if p.scope != grant.Scope {
				return problem(409, "内核状态、目录或授权已改变，请重新预览")
			}
			if len(p.preview.Impact) > 0 && !req.ConfirmImpact {
				return problem(422, "请确认切换内核可能中断列出的监听连接")
			}
			tasks := []kernelJob{}
			for id, w := range p.work {
				w.Job.Group, w.Job.Status, w.Job.Created, w.Job.Updated = req.Review, "pending", now, now
				q[id] = w
				tasks = append(tasks, w.Job)
				persist.Notify(tx, "task", id)
				if err := audit(tx, "admin", "kernel_"+req.Action, id+"/"+w.Job.ID); err != nil {
					return err
				}
			}
			if e = persist.Save(tx, kernelQueueKey, q); e != nil {
				return e
			}
			grant.Applied = true
			grants[req.Review] = grant
			result = map[string]any{"tasks": tasks, "skipped": p.preview.Skipped}
		}
		return persist.Save(tx, kernelReviewKey, grants)
	})
	return result, err
}

func (s *Server) cancelKernel(r *http.Request) (any, error) {
	var empty *struct{}
	if err := decode(r, &empty); err != nil || empty == nil {
		return nil, problem(400, "该请求只接受空对象")
	}
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Update(func(tx *sql.Tx) error {
		q, err := activeKernels(tx)
		if err != nil {
			return err
		}
		for node, w := range q {
			if w.Job.ID != id {
				continue
			}
			if w.Job.Status == "cancelling" {
				return nil
			}
			if e := audit(tx, "admin", "kernel_cancel", node+"/"+id); e != nil {
				return e
			}
			if w.Job.Status == "pending" {
				return finishKernel(tx, q, node, "cancelled", "")
			}
			persist.Notify(tx, "task", node)
			w.Job.Status, w.Job.Updated = "cancelling", time.Now().UTC()
			q[node] = w
			return persist.Save(tx, kernelQueueKey, q)
		}
		return problem(409, "任务已结束或不存在，请刷新结果")
	})
	return nil, err
}
