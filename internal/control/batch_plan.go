package control

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only an addition carries a full service. For existing lines the controller
// projects the requested fields onto its own copy, including 64-bit quotas.
// IDs, copy names and restart tokens are always generated server-side.
type batchInput struct {
	ID     string        `json:"id,omitempty"`
	Add    *spec.Service `json:"add,omitempty"`
	Edit   *batchEdit    `json:"edit,omitempty"`
	Groups *[]string     `json:"groups,omitempty"`
}

type batchEdit struct {
	TemplateID    string `json:"template_id"`
	DestinationID string `json:"destination_id,omitempty"`
	Target        string `json:"target"`
	Port          *int   `json:"port,omitempty"`
}

func batchReserved(db persist.DB) (map[string]bool, error) {
	ids, err := subscriptionLocks(db, nil, nil)
	if err != nil {
		return nil, err
	}
	grants, err := meteredLoad(db)
	if err != nil {
		return nil, err
	}
	for _, g := range grants {
		if g.State != "failed" && g.End == "" {
			ids[g.Service] = true
		}
	}
	return ids, nil
}

func batchManaged(reserved map[string]bool, v spec.Service) bool {
	_, locked := reserved[v.ID] // A stopped subscription still owns its ID.
	owner, id := strings.ToLower(v.Owner), strings.ToLower(v.ID)
	return locked || strings.HasPrefix(id, "cs-") || strings.HasPrefix(id, "ss-") ||
		strings.HasPrefix(id, "metered-") || strings.HasPrefix(owner, "metered-") ||
		strings.HasPrefix(owner, "portal-") || strings.HasPrefix(owner, "selfservice-")
}

func newBatchRecord(cur snapshot, op string, in batchInput, reserved map[string]bool, newID string) (batchRecord, error) {
	var rec batchRecord
	if (in.Add != nil) != (op == "add") || (in.ID == "") != (op == "add") ||
		(in.Edit != nil) != (op == "edit" || op == "copy" || op == "trial") || (in.Groups != nil) != (op == "group") ||
		in.Edit != nil && op != "trial" && (in.Edit.Port != nil) != (op == "copy") {
		return rec, problem(422, "操作与线路参数不匹配")
	}
	src, ok := meteredService(cur.Catalog, in.ID)
	if !ok && op != "add" {
		return rec, problem(409, "所选线路已不存在，请刷新")
	}
	v := src
	switch op {
	case "add":
		v = *in.Add
		if v.ID != "" || v.RestartToken != "" {
			return rec, problem(422, "导入不能指定线路 ID 或重启标识")
		}
		v.ID = newID
	case "edit", "copy", "trial":
		if op == "trial" {
			tpl := selfTemplateByID(cur.Catalog, src.TemplateID)
			if src.Disabled || in.Edit.TemplateID != src.TemplateID || tpl.Protocol != "tcp" || !selfFamilyAvailable(tpl) || src.Targets != nil || src.NextStage != "" {
				return rec, problem(422, "试跑仅支持同一模板、已启用的 TCP 单目标直连线路，不能替换模板")
			}
			if in.Edit.Port != nil {
				if *in.Edit.Port < 1 || *in.Edit.Port > 65535 {
					return rec, problem(422, "请指定有效入口端口")
				}
				v.Port = *in.Edit.Port
			}
		}
		if src.Targets != nil && (in.Edit.Target != src.Target || in.Edit.DestinationID != src.DestinationID) {
			return rec, problem(422, "多落地线路需单独核对整个目标组")
		}
		v.TemplateID, v.Target, v.DestinationID = in.Edit.TemplateID, in.Edit.Target, in.Edit.DestinationID
		if op == "copy" {
			rec.Source = src.ID
			name := []rune(v.Name)
			if len(name) == 0 {
				name = []rune(v.Target)
			}
			v.ID, v.Port, v.Name, v.RestartToken = newID, *in.Edit.Port, string(name[:min(125, len(name))])+" 副本", ""
		}
	case "group":
		v.Groups = *in.Groups
		if len(v.Groups) == 0 {
			v.Groups = nil
		}
	case "enable", "pause":
		v.Disabled = op == "pause"
	case "restart":
		if !v.Disabled {
			v.RestartToken = identity.Random()
		}
	case "delete":
	default:
		return rec, problem(422, "不支持的批量操作")
	}
	if batchManaged(reserved, src) || batchManaged(reserved, v) {
		return rec, problem(409, "订阅、自助、按量线路及其保留标识不能加入普通批量任务")
	}
	rec.Service = v
	if op != "delete" && reflect.DeepEqual(v, src) {
		rec.State, rec.Reason = "skipped", "线路已是所选配置，无需变更"
		if op == "restart" {
			rec.Reason = "线路已停用，没有可重启的入口"
		}
	}
	rec.Binding = batchBinding(cur, op, rec)
	return rec, nil
}

// Include the source of a copy as well as both resource projections. Never
// derive a fresh consent from an edited service, even on a manual retry.
func batchBinding(cur snapshot, op string, rec batchRecord) string {
	id := rec.Service.ID
	if op == "copy" {
		id = rec.Source
	}
	src, _ := meteredService(cur.Catalog, id)
	return memberHash([]any{src, meteredBinding(cur.Catalog, src), meteredBinding(cur.Catalog, rec.Service),
		batchRoutes(cur.Plan, id)})
}

func batchRoutes(plan spec.Plan, id string) []spec.Route {
	var routes []spec.Route
	for _, r := range plan.Routes {
		if r.ServiceID == id {
			routes = append(routes, r)
		}
	}
	return routes
}

// Pin all reviewed paths, including NAT, backup routes, and private relays.
// The remaining routes and every shared listener must be unchanged.
func batchEndpoints(plan spec.Plan, id string) string {
	routes := batchRoutes(plan, id)
	refs := map[string]bool{}
	for _, r := range routes {
		memberListeners(r, refs)
	}
	for _, l := range plan.Listeners {
		if refs[l.ID] && l.Tunnel != nil {
			refs[l.Tunnel.RelayID] = true
		}
	}
	var used []spec.Listener
	for _, l := range plan.Listeners {
		if refs[l.ID] {
			used = append(used, l)
		}
	}
	return memberHash([]any{routes, used})
}

func (rec batchRecord) validate(cur snapshot, op string, reserved map[string]bool) error {
	v := rec.Service
	if batchManaged(reserved, v) || rec.Source != "" && batchManaged(reserved, spec.Service{ID: rec.Source}) {
		return problem(409, "线路已受管，请到对应业务页面处理")
	}
	if batchBinding(cur, op, rec) != rec.Binding {
		return problem(409, "线路、来源或关联资源已变更，请重新选择并预览")
	}
	return nil
}

// Never reserve a later explicit port ahead of a request for an automatic
// slot. Keep auto allocation in canonical order within the same template.
func batchNeighbors(a, b batchRecord, op string) bool {
	if a.catalogOnly(op) || b.catalogOnly(op) {
		return a.catalogOnly(op) && b.catalogOnly(op)
	}
	if a.Service.TemplateID != b.Service.TemplateID {
		return false
	}
	if op == "pause" || op == "delete" || op == "restart" {
		return true
	}
	if a.Service.Port == 0 || b.Service.Port == 0 {
		return a.Service.Port == b.Service.Port && a.Service.ID < b.Service.ID
	}
	return true
}

// Directory-only changes cannot touch a listener. They can share one catalog
// version after each original binding and the aggregate plan have been checked.
func (rec batchRecord) catalogOnly(op string) bool {
	return op == "group" || rec.Service.Disabled && (op == "add" || op == "copy" || op == "edit" || op == "delete")
}

func batchCandidate(cur snapshot, op string, records []batchRecord, reserved map[string]bool) (spec.Catalog, map[string]bool, error) {
	c := cur.Catalog
	ids := make(map[string]bool, len(records))
	positions := make(map[string]int, len(c.Services))
	for i, v := range c.Services {
		positions[v.ID] = i
	}
	c.Services = make([]spec.Service, len(cur.Catalog.Services), len(cur.Catalog.Services)+len(records))
	copy(c.Services, cur.Catalog.Services)
	for _, rec := range records {
		if err := rec.validate(cur, op, reserved); err != nil {
			return c, nil, err
		}
		v := rec.Service
		i, exists := positions[v.ID]
		ids[v.ID] = true
		switch {
		case op == "add" || op == "copy":
			if exists {
				return c, nil, problem(409, "新线路 ID 已存在，拒绝覆盖")
			}
			c.Services = append(c.Services, v)
		case !exists:
			return c, nil, problem(409, "线路已不存在")
		case op != "delete":
			c.Services[i] = v
		}
	}
	if op == "delete" {
		c.Services = slices.DeleteFunc(c.Services, func(s spec.Service) bool { return ids[s.ID] })
	}
	return c, ids, nil
}

// The aggregate preview may only ignore selected entry listeners. Any
// transit change falls back to single-item isolation with staffOtherPlan.
func batchOutside(plan spec.Plan, ids map[string]bool) spec.Plan {
	var out spec.Plan
	for _, r := range plan.Routes {
		if !ids[r.ServiceID] {
			out.Routes = append(out.Routes, r)
		}
	}
	for _, l := range plan.Listeners {
		if l.Role != "entry" || !ids[l.ServiceID] {
			out.Listeners = append(out.Listeners, l)
		}
	}
	return out
}

// Preview against a virtual sequence of successful items. Running this again
// in the deployment transaction checks the very same catalog guards as /plans.
// An item can never introduce template, node or other ancillary edits.
func batchPlan(db persist.DB, cur snapshot, op, actor string, records []batchRecord, reserved map[string]bool) (snapshot, error) {
	var next snapshot
	c, ids, err := batchCandidate(cur, op, records, reserved)
	if err != nil {
		return next, err
	}
	resolved, err := planner.ResolveCatalog(c)
	if err != nil {
		return next, problem(422, err.Error())
	}
	if !reflect.DeepEqual(resolved, c) {
		return next, problem(409, "落地或路径引用与预览不一致，请重新核对")
	}
	if err = authorizeRemoval(db, actor, cur.Catalog, c); err != nil {
		return next, err
	}
	plan, err := planner.Build(c, cur.Plan)
	if err != nil {
		return next, problem(422, err.Error())
	}
	if len(records) == 1 && !records[0].catalogOnly(op) {
		id := records[0].Service.ID
		if !reflect.DeepEqual(staffOtherPlan(cur.Plan, id), staffOtherPlan(plan, id)) {
			return next, problem(409, "会改变其他线路的端口、路径或共享中转，请用整批回退模式重新预览")
		}
	} else {
		if records[0].catalogOnly(op) {
			ids = nil // Include every route and listener in the equality check.
		}
		if !reflect.DeepEqual(batchOutside(cur.Plan, ids), batchOutside(plan, ids)) {
			return next, problem(409, "涉及关联线路或中转，请逐项预览")
		}
	}
	for _, rec := range records {
		if rec.Endpoints != "" && batchEndpoints(plan, rec.Service.ID) != rec.Endpoints {
			return next, problem(422, "实际分配的端口或路径与预览不一致，请重新预览失败项")
		}
	}
	if len(plan.Changes) == 0 {
		plan.Changes = []string{fmt.Sprintf("更新 %d 条线路，不改变当前监听", len(records))}
	}
	return snapshot{Catalog: c, Plan: plan}, nil
}
