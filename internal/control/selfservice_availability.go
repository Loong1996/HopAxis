package control

import (
	"database/sql"
	"net/url"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// This endpoint answers only for a granted template, protocol and account.
// No inferred host identity, other owner's ports or access to a Node is
// necessary. The final decision is made again in the deployment transaction.
func selfAvailable(cur snapshot, account string, rec selfRecord, admin bool, q url.Values) (any, error) {
	src := rec.sourceHandle(account, q.Get("source"))
	if !src.usable(cur.Catalog) {
		return nil, problem(403, "授权已失效")
	}
	template := selfLookupOption(src.Grant.Templates, account, "t", q.Get("template"), admin)
	t := selfTemplateByID(cur.Catalog, template)
	protocol := q.Get("protocol")
	if template == "" || !slices.Contains(src.Grant.protocols(t), protocol) {
		return nil, problem(403, "模板或协议不在当前授权内")
	}
	skip := q.Get("id")
	if skip != "" && !slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool {
		return rec.owns(account, v) && v.ID == skip && (selfSourceID(v) == src.ID && (admin || v.Self == nil || !v.Self.Managed) || !admin && q.Get("move") == "1" && selfCanMove(v))
	}) {
		return nil, problem(404, "未找到规则")
	}
	ports, e := planner.SelfCandidatePorts(cur.Catalog, cur.Plan, t, protocol, src.Grant.First, src.Grant.Last, skip, src.ID)
	if e != nil {
		return nil, problem(409, "请核对入口池或 NAT 映射")
	}
	ports = src.filterPorts(ports)
	return map[string]any{"available": len(ports), "revision": cur.Revision, "version": rec.Version}, nil
}

func (src selfSource) filterPorts(ports []int) []int {
	if src.ReservedFirst == 0 {
		return ports
	}
	return slices.DeleteFunc(ports, func(n int) bool { return n < src.ReservedFirst || n > src.ReservedLast })
}

func checkSelfNodes(tx *sql.Tx, c spec.Catalog, g selfGrant) error {
	if g.mode() == "fixed" {
		return nil
	}
	terminals := map[string]bool{}
	for _, o := range g.Templates {
		t := selfTemplateByID(c, o.ID)
		if t.Policy != nil {
			for _, id := range t.Policy.Exits {
				terminals[id] = true
			}
		} else {
			for _, path := range t.Paths {
				end := path.Entry
				if n := len(path.Hops); n > 0 {
					end = path.Hops[n-1]
				}
				terminals[end] = true
			}
		}
	}
	for id := range terminals {
		state, e := status(tx, id)
		if e != nil {
			return e
		}
		if g.TargetGroup != "" && state.Enrolled && len(state.Drivers) > 0 && !slices.Contains(state.Drivers, spec.AccessFeature) {
			return problem(409, "落地出口还不能执行访问规则组，请先升级节点")
		}
		if state.Enrolled && len(state.Drivers) > 0 && !slices.Contains(state.Drivers, spec.SelfTargetFeature) {
			return problem(409, "落地出口还不能执行自定义目标保护，请先升级节点")
		}
	}
	return nil
}
