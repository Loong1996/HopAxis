package control

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "POST /updates/history", func(r *http.Request) (any, error) {
			var q struct {
				Page int `json:"page"`
			}
			if err := decode(r, &q); err != nil {
				return nil, err
			}
			if q.Page < 1 || q.Page > 500 || s.indexMode() == "manual" {
				return nil, problem(422, "请核对页码和本机版本索引配置")
			}
			if !s.updates.checking.TryLock() {
				return nil, problem(409, "正在读取索引")
			}
			defer s.updates.checking.Unlock()
			result, err := s.releaseIndex().History(r.Context(), s.options.UpdateDir, q.Page)
			if err != nil {
				return nil, problem(502, err.Error())
			}
			return result, nil
		})
		s.adminRoute(mux, "GET /updates/compare", s.compareReleases)
	}})
}

type releaseMatch struct {
	Node     string `json:"node"`
	Current  string `json:"current"`
	Block    string `json:"block,omitempty"`
	Eligible bool   `json:"eligible"`
}

func (s *Server) compareReleases(r *http.Request) (any, error) {
	panel, target := r.URL.Query().Get("panel"), r.URL.Query().Get("node")
	if !updatecenter.ValidVersion(panel) || !updatecenter.ValidVersion(target) {
		return nil, problem(422, "请指定两项正式版本")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	states, err := stateNodes(s.db, cur.Catalog.Nodes)
	if err != nil {
		return nil, err
	}
	var block string
	var denial *fail
	if !updatecenter.HistoryTarget(panel) {
		block = "此版本需离线恢复"
	}
	if e := s.guardControllerTarget(s.db, panel); e != nil {
		if !errors.As(e, &denial) {
			return nil, e
		}
		block = e.Error()
	}
	rows := []releaseMatch{}
	var checks maintenanceChecks
	for _, n := range states {
		row := releaseMatch{Node: n.ID, Current: n.Version}
		if e := guardNodeTarget(s.db, n.ID, target, &checks); e != nil {
			if !errors.As(e, &denial) {
				return nil, e
			}
			row.Block = e.Error()
		} else if !updatecenter.HistoryTarget(target) {
			row.Block = "需离线恢复"
		} else if !n.Online || n.Diverged || n.Update != nil && n.Update.Busy || !slices.Contains(n.Drivers, "updates-v1") || !slices.Contains(n.Drivers, "maint-v1") {
			row.Block = "离线、维护中、版本分歧或未授权"
		} else if updatecenter.Newer(n.Version, target) && !slices.Contains(n.Drivers, spec.LifecycleFeature) {
			row.Block = "节点仅支持回滚上一版"
		} else {
			row.Eligible = updatecenter.Newer(n.Version, target)
		}
		rows = append(rows, row)
	}
	order := "可先核对各节点能力和备份"
	if updatecenter.Newer(target, panel) {
		order = "节点目标高于控制器目标，建议对齐版本再切换"
	}
	if updatecenter.Newer(s.options.Version, panel) {
		order += "。先分批回退节点并检查回执，最后切换控制器"
	}
	return map[string]any{"panel": panel, "node": target, "block": block, "order": order, "nodes": rows, "current": s.options.Version, "revision": strconv.FormatInt(cur.Revision, 10)}, nil
}
