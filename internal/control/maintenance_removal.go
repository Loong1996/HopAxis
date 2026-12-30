package control

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const removalKey = "maintenance/cleanup-v1/"

type cleanupReview struct {
	ID      string `json:"id"`
	Key     string `json:"key"`
	Catalog int64  `json:"catalog"`
}
type removalView struct {
	Node         onboardingState `json:"node"`
	Review       string          `json:"review"`
	Dependencies []string        `json:"dependencies"`
	Action       string          `json:"action"`
	Receipt      string          `json:"receipt"`
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /maintenance/removal/{id}", func(r *http.Request) (any, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			var v removalView
			e := s.db.Update(func(tx *sql.Tx) error {
				var err error
				v, _, _, err = s.reviewRemoval(tx, r.PathValue("id"))
				return err
			})
			return v, e
		})
		s.adminRoute(m, "POST /maintenance/removal/{id}", s.removeReviewed)
	}})
}

func cleanRecipient(tx *sql.Tx, id string, t spec.Maintenance, r spec.Report) (bool, error) {
	var v cleanupReview
	if e := tgLoad(tx, removalKey+id, &v); e != nil {
		return false, e
	}
	key, e := managementNodeKey(tx, id)
	if e != nil {
		return false, e
	}
	cur, e := current(tx)
	if e != nil {
		return false, e
	}
	return key != "" && v.ID == t.ID && t.Recipient == key && v.Key == key && v.Catalog == cur.Revision && slices.Contains(r.Status.Drivers, spec.LifecycleFeature) && len(listeners(cur.Plan, id)) == 0, nil
}

func removalDependencies(c snapshot, id string) []string {
	deps := []string{}
	for _, g := range c.Catalog.EntryGroups {
		if slices.Contains(g.Nodes, id) {
			deps = append(deps, "入口组 "+g.ID)
		}
	}
	for _, g := range c.Catalog.ExitGroups {
		if slices.Contains(g.Nodes, id) {
			deps = append(deps, "出口组 "+g.ID)
		}
	}
	for _, n := range c.Catalog.Nodes {
		if _, ok := n.ReachableFrom[id]; ok && n.ID != id {
			deps = append(deps, "互访地址 "+n.ID)
		}
	}
	for _, m := range c.Catalog.Mappings {
		if slices.Contains(m.Sources, id) {
			deps = append(deps, "映射 "+m.ID)
		}
	}
	for _, t := range c.Catalog.Templates {
		paths := t.Paths
		if t.GroupPath != nil {
			paths = append(slices.Clone(paths), *t.GroupPath)
		}
		if slices.ContainsFunc(paths, func(p spec.Path) bool {
			return p.Entry == id || slices.Contains(p.Hops, id) || slices.ContainsFunc(p.HopCandidates, func(row []string) bool { return slices.Contains(row, id) })
		}) {
			deps = append(deps, "模板 "+t.ID)
		}
	}
	for _, l := range listeners(c.Plan, id) {
		deps = append(deps, "监听 "+l.ServiceID+" / "+l.ID)
	}
	return deps
}
func (s *Server) reviewRemoval(tx *sql.Tx, id string) (v removalView, cur, next snapshot, err error) {
	v.Node, err = s.onboardingSnapshot(tx, id)
	if err != nil {
		return
	}
	cur, err = current(tx)
	if err != nil {
		return
	}
	v.Dependencies = removalDependencies(cur, id)
	block := func(msg string) { v.Dependencies = append(v.Dependencies, msg) }
	p, e := managementPolicies(tx)
	if e != nil {
		err = e
		return
	}
	for _, route := range p.Routes {
		if route.Node == id || route.Front == id {
			block("管理中继 " + route.ID)
		}
	}
	for _, route := range p.Cleanup {
		if route.Route.Node == id || route.Route.Front == id {
			block("管理中继待清理 " + route.Route.ID)
		}
	}
	in, e := ingressRead(tx, id)
	if e != nil {
		err = e
		return
	}
	if in.Active != nil || in.Pending != nil {
		block("区域入站授权")
	}
	power, e := powerLoad(tx)
	if e != nil {
		err = e
		return
	}
	if rule := power[id]; rule != nil && rule.Enabled {
		block("整机关机授权")
	}
	job, e := active(tx)
	if e != nil {
		err = e
		return
	}
	if job.Job.ID != "" {
		block("未完成目录作业 " + job.Job.ID)
	}
	busy, e := pendingMaintenance(tx)
	if e != nil {
		err = e
		return
	}
	if busy[id] {
		block("维护、安装或清理正在进行")
	}
	wave, e := currentWave(tx)
	if e != nil {
		err = e
		return
	}
	if wave.active() && slices.Contains(wave.Request.Nodes, id) {
		block("滚动维护 " + wave.ID)
	}
	candidate := cur.Catalog
	candidate.Nodes = slices.DeleteFunc(slices.Clone(candidate.Nodes), func(n spec.Node) bool { return n.ID == id })
	next, e = checkedCatalog(tx, "admin", cur, candidate)
	if e != nil {
		var denial *fail
		if !errors.As(e, &denial) {
			err = e
			return
		}
		block(denial.Error())
	}
	var prior cleanupReview
	if err = tgLoad(tx, removalKey+id, &prior); err != nil {
		return
	}
	if v.Node.NodeKey == "" {
		block("仅支持已有节点证书的受信主机，请通过接入向导处理未登记身份")
	}
	v.Action = "offline"
	if v.Node.Online {
		v.Action = "cleanup"
		if !slices.Contains(v.Node.Drivers, spec.LifecycleFeature) || v.Node.Issue {
			block("请先升级节点并排除配置或计量问题")
		}
		if prior.ID != "" && prior.Key == v.Node.NodeKey && prior.Catalog == cur.Revision {
			var expires int64
			err = tx.QueryRow("SELECT status,expires FROM maintenance WHERE id=? AND node=?", prior.ID, id).Scan(&v.Receipt, &expires)
			if errors.Is(err, sql.ErrNoRows) {
				err = nil
			}
			if err != nil {
				return
			}
			if expires <= time.Now().Unix() {
				v.Receipt = "expired"
			}
			if v.Receipt == "succeeded" {
				v.Action = "remove"
			}
		}
	}
	if len(v.Dependencies) > 0 {
		v.Action = ""
	}
	v.Review = packageHash([]any{v.Node.Review, v.Action, v.Dependencies, prior.ID, v.Receipt})
	return
}

func (s *Server) removeReviewed(r *http.Request) (any, error) {
	var q struct {
		lifecycleApproval
		Action    string `json:"action"`
		Review    string `json:"review"`
		ConfirmID string `json:"confirm_id"`
		Isolated  bool   `json:"isolated"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	id := r.PathValue("id")
	return nil, s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
		v, cur, next, e := s.reviewRemoval(tx, id)
		if e != nil {
			return e
		}
		if v.Action == "" || q.Action != v.Action || q.Review != v.Review || q.ConfirmID != id {
			return problem(409, "请重新核对移除依赖、身份与回执")
		}
		if q.Action == "cleanup" {
			tasks := map[string]string{id: ""}
			if e = planMaintenance(tx, maintRequest{Action: "cleanup", Nodes: []string{id}}, "admin", tasks); e != nil {
				return e
			}
			return persist.Save(tx, removalKey+id, cleanupReview{ID: tasks[id], Key: v.Node.NodeKey, Catalog: cur.Revision})
		}
		if q.Action == "offline" && !q.Isolated {
			return problem(422, "请先在宿主机隔离旧实例，离线撤销不能清理转发")
		}
		ids, e := required(tx, cur.Plan, next.Plan)
		if e != nil {
			return e
		}
		if len(ids) != 0 {
			return problem(409, "请先迁移有关线路并核对回执")
		}
		if e = s.revokeManagementRelays(tx, id); e != nil {
			return e
		}
		if e = audit(tx, "admin", "node_remove_"+q.Action, id); e != nil {
			return e
		}
		_, e = startDeployment(tx, "admin", identity.Random(), cur, next, nil)
		return e
	})
}
