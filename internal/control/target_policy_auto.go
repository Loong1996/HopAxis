package control

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Display the durable job, including its reverse cursor. A failed job has
// already compensated. A rolling_back job can still have live assignments.
type targetOutcome struct {
	Version   int64             `json:"version"`
	Job       string            `json:"job,omitempty"`
	State     string            `json:"state"`
	Advice    string            `json:"advice"`
	Completed int               `json:"completed"`
	Total     int               `json:"total"`
	Node      string            `json:"node,omitempty"`
	Error     string            `json:"error,omitempty"`
	Actions   map[string]string `json:"actions,omitempty"`
	Skipped   map[string]string `json:"skipped,omitempty"`
}

func targetLast(tx *sql.Tx) (*targetOutcome, error) {
	r, err := loadTargetRun(tx)
	if err != nil || r.Version == 0 {
		return nil, err
	}
	out := &targetOutcome{Version: r.Version, Job: r.Job, Skipped: r.Skipped, Actions: map[string]string{}}
	for id, step := range r.Steps {
		out.Actions[id] = step.Action
	}
	if r.Job == "" {
		out.State, out.Advice = "skipped", "本次未下发，原状态不变。排除下列问题后重新预览重试。"
		return out, nil
	}
	j, err := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", r.Job)
	if errors.Is(err, sql.ErrNoRows) {
		out.State, out.Advice = "unknown", "找不到作业记录，请核对目录历史和节点实际状态。"
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.State, out.Error, out.Completed, out.Total = j.Status, j.Error, j.Completed, len(j.Nodes)
	switch j.Status {
	case "pending", "rolling_back":
		if j.Completed < 0 || j.Completed >= len(j.Nodes) {
			return nil, errors.New("禁止目标联动作业进度异常")
		}
		out.Node = j.Nodes[j.Completed]
		st, err := status(tx, out.Node)
		if err != nil {
			return nil, err
		}
		out.Advice = "等待节点确认。下发中可在「变更作业」取消并回退。"
		if j.Status == "rolling_back" {
			out.Advice = "正在逆序回退，部分节点可能仍在转发。请等待回退完成。"
		}
		if !st.Online || st.Diverged {
			out.Advice += " 当前节点离线或版本不一致，请恢复接入并核对节点版本。"
		}
	case "failed":
		out.Advice = "下发失败或已取消，节点已回退。名单仍生效，原线路可能继续转发，请排障后重新预览重试。"
	case "succeeded":
		out.Advice = "所有下发节点已确认，目录已提交。"
		if len(r.Skipped) > 0 {
			out.State, out.Advice = "partial", "已下发的线路均已提交。跳过的线路维持原状，请排障后重新预览重试。"
		}
	}
	return out, nil
}

func targetRoutes(p spec.Plan) map[string][]spec.Route {
	entries := map[string][]spec.Route{}
	for _, route := range p.Routes {
		entries[route.ServiceID] = append(entries[route.ServiceID], route)
	}
	return entries
}

// Partition offline paths before building the combined job. Cache checks by
// template and node, including alternate hops and exits. required() still
// validates every changed listener and its driver in the final plan.
func targetAvailability(tx *sql.Tx, c spec.Catalog) func(string) (string, error) {
	templates := map[string]spec.Template{}
	for _, t := range c.Templates {
		templates[t.ID] = t
	}
	checked, problems := map[string]string{}, map[string]string{}
	return func(tid string) (string, error) {
		if reason, ok := checked[tid]; ok {
			return reason, nil
		}
		refs := memberRefs{map[string]bool{}, map[string]bool{}}
		t := templates[tid]
		for _, p := range t.Paths {
			refs.path(p)
		}
		if t.Policy != nil {
			for _, id := range t.Policy.Exits {
				refs.nodes[id] = true
			}
		}
		for _, id := range slices.Sorted(maps.Keys(refs.nodes)) {
			if _, ok := problems[id]; !ok {
				st, err := status(tx, id)
				if err != nil {
					return "", err
				}
				problems[id] = ""
				if st.Diverged {
					problems[id] = "节点 " + id + " 版本不一致，请核对后重试"
				} else if !st.Online {
					problems[id] = "节点 " + id + " 离线，请恢复接入后重试"
				}
			}
			if problems[id] != "" {
				checked[tid] = problems[id]
				return checked[tid], nil
			}
		}
		checked[tid] = ""
		return "", nil
	}
}

// A list edit authorizes only transitions at the boundary of the deny list.
// A retry is a separate, explicit preview of outstanding actions. It never
// inherits a previous ticket, even when the catalog revision did not change.
func (r *targetReview) autoPlan(tx *sql.Tx, cur snapshot, stops targetStops, retry bool) (snapshot, error) {
	run := targetRun{Version: r.Version, Steps: map[string]targetStep{}, Skipped: map[string]string{}}
	services := map[string]spec.Service{}
	for _, v := range cur.Catalog.Services {
		services[v.ID] = v
	}
	routes := targetRoutes(cur.Plan)
	available := targetAvailability(tx, cur.Catalog)
	var b targetBusiness
	for i := range r.Services {
		row := &r.Services[i]
		v := services[row.ID]
		action := "stop"
		if v.Disabled {
			if !row.Automatic || len(row.Hits) != 0 || !retry && len(row.Cleared) == 0 {
				continue
			}
			action = "restore"
			if targetExpired(v) {
				run.Skipped[v.ID] = "线路或订阅已到期，请核对有效期"
				continue
			}
		} else if len(row.Hits) == 0 || !retry && slices.ContainsFunc(row.Hits, func(h targetHit) bool {
			if h.Kind == "method" {
				return !slices.Contains(r.Suspended, h.Target)
			}
			_, added := slices.BinarySearch(r.Added, h.Target)
			return !added
		}) {
			continue
		}
		permit := targetPermit{Kind: "ordinary"}
		if row.Protected != "" {
			if !r.Managed {
				run.Skipped[v.ID] = "未授权托管联动。" + row.Protected
				continue
			}
			var err error
			if b.subs == nil {
				b, err = loadTargetBusiness(tx)
				if err != nil {
					return snapshot{}, err
				}
			}
			var reason string
			permit, reason, err = b.permit(tx, cur.Catalog, v, v.Disabled)
			if err != nil {
				return snapshot{}, err
			}
			if reason != "" {
				run.Skipped[v.ID] = reason
				continue
			}
		}
		if v.Disabled {
			prior := stops.Auto[v.ID]
			if permit.Kind != prior.Kind || permit.Grant != prior.Grant || prior.Routes == "" || prior.Port < 1 {
				run.Skipped[v.ID] = "授权版本已变化，请在原业务中复核"
				continue
			}
			permit = prior
		} else {
			if len(routes[v.ID]) == 0 {
				run.Skipped[v.ID] = "缺少原入口，请核对目录和节点"
				continue
			}
			permit.Routes = memberHash(routes[v.ID])
			permit.Port = routes[v.ID][0].Port
		}
		reason, err := available(v.TemplateID)
		if err != nil {
			return snapshot{}, err
		}
		if reason != "" {
			run.Skipped[v.ID] = reason
			continue
		}
		run.Steps[v.ID] = targetStep{Action: action, Permit: permit}
	}
	if retry && len(run.Steps) == 0 && len(run.Skipped) == 0 {
		return snapshot{}, problem(409, "没有待重试的联动线路")
	}

	// Never let a restore conflict prevent an otherwise safe stop. Rebuild
	// once without restores, bounding work even on very large catalogs.
	var next snapshot
	for len(run.Steps) != 0 {
		candidate, err := r.build(tx, cur, run.Steps, true)
		if err == nil {
			restored := targetRoutes(candidate.Plan)
			for _, row := range r.Services {
				step := run.Steps[row.ID]
				if step.Action != "restore" {
					continue
				}
				if memberHash(restored[row.ID]) != step.Permit.Routes {
					err = problem(409, fmt.Sprintf("线路 %s 原端口或路径不可用，请核对占用和映射", row.ID))
					break
				}
				if err = b.checkPlan(tx, services[row.ID], step.Permit, candidate.Plan); err != nil {
					break
				}
			}
		}
		if err == nil {
			next = candidate
			break
		}
		var conflict *fail
		if !errors.As(err, &conflict) {
			return snapshot{}, err
		}
		r.Changes, r.Nodes = nil, nil
		hasRestore := false
		for _, step := range run.Steps {
			hasRestore = hasRestore || step.Action == "restore"
		}
		for id, step := range run.Steps {
			if !hasRestore || step.Action == "restore" {
				run.Skipped[id] = "本批未通过规划。" + conflict.Error()
				delete(run.Steps, id)
			}
		}
	}
	for i := range r.Services {
		row := &r.Services[i]
		row.Planned, row.Skip = run.Steps[row.ID].Action, run.Skipped[row.ID]
	}
	r.run = run
	return next, nil
}
