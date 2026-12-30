package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const addressActor = "address-recovery/"

func (p *addressPolicy) updatedCatalog(old spec.Catalog) (spec.Catalog, error) {
	n, ok := getNode(old, p.Rule.Node)
	if !ok || p.Host != memberHash(n) || !spec.HealthIP(p.Observed) || !spec.HealthIP(p.Previous) || n.Address != p.Previous || n.Address == p.Observed || n.Bind == p.Previous {
		return old, problem(409, "主机指纹或原地址已变化，不能覆盖已编辑的值")
	}
	for _, v := range old.Nodes {
		if v.ID != n.ID && (v.Address == p.Observed || v.PrimaryIPv4 == p.Observed || v.PrimaryIPv6 == p.Observed) {
			return old, problem(409, "新公网地址被其他主机引用")
		}
	}
	n.Address = p.Observed
	if n.PrimaryIPv4 == p.Previous {
		n.PrimaryIPv4 = p.Observed
	}
	if n.PrimaryIPv6 == p.Previous {
		n.PrimaryIPv6 = p.Observed
	}
	if n.EgressIP == p.Previous && p.Rule.UpdateEgress {
		n.EgressIP = p.Observed
	}
	next := old
	next.Nodes = slices.Clone(old.Nodes)
	for i, v := range next.Nodes {
		if v.ID == n.ID {
			next.Nodes[i] = n
			break
		}
	}
	return next, nil
}

func (p *addressPolicy) port(v spec.EntryPort) spec.EntryPort {
	if h, port, e := net.SplitHostPort(v.Endpoint); e == nil && h == p.Previous {
		v.Endpoint = net.JoinHostPort(p.Observed, port)
	}
	return v
}
func (p *addressPolicy) updateHolds(plan *spec.Plan) {
	id := p.Rule.Node
	for _, h := range plan.EntryHolds {
		if v, ok := h.Ports[id]; ok {
			h.Ports[id] = p.port(v)
		}
	}
	for _, h := range plan.SelfHolds {
		for i, v := range h.Ports[id] {
			h.Ports[id][i] = p.port(v)
		}
	}
}
func applyObservedAddress(s *Server, id string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var attempted string
	e := s.db.Update(func(tx *sql.Tx) error {
		book, e := recoveryPolicies(tx)
		if e != nil {
			return e
		}
		p := book[id]
		if p == nil || p.Phase != "observed" || p.Rule.Mode == "off" {
			return nil
		}
		attempted = p.Request
		if !s.appEnabled("observe") {
			return problem(409, "监测已关闭")
		}
		_, st, e := p.approved(tx, now)
		if e != nil {
			return e
		}
		if p.Observed == "" || replacementObservation(st, p, now, p.Observed) != p.Observed {
			return problem(409, "未找到新鲜且匹配的网卡记录")
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "存在待确认的线路变更")
		}
		for key, h := range cur.Plan.SelfHolds {
			if strings.HasPrefix(key, "direct-") && len(h.Ports[id]) > 0 {
				return problem(409, "存在待支付的受影响端口预留")
			}
		}
		next, e := p.updatedCatalog(cur.Catalog)
		if e != nil {
			return e
		}
		// Verify the exact existing resource grants first. The new catalog is
		// created above from the same snapshot and can change only the approved
		// address fields. Targets, routes, alias overrides and ownership are
		// byte-for-byte unchanged; all active data-plane guards see real hosts.
		if e = authorizeRemoval(tx, "admin", cur.Catalog, cur.Catalog); e != nil {
			return e
		}
		if e = guardWGMembers(tx, next); e != nil {
			return e
		}
		if e = guardTargetPolicy(tx, cur.Catalog, next); e != nil {
			return e
		}
		if e = requireNoSSH(tx, id); e != nil {
			return e
		}
		p.updateHolds(&cur.Plan)
		plan, e := planner.Build(next, cur.Plan)
		if e != nil {
			return e
		}
		ids, e := required(tx, cur.Plan, plan)
		if e != nil {
			return e
		}
		plan.Changes = append(plan.Changes, "核实后同步公网地址及既有节点授权")
		p.Job = identity.Random()
		p.Version++
		p.mark("syncing", "等待目录作业和节点回执", now.Unix())
		if e = persist.Save(tx, addressGuardKey, book); e != nil {
			return e
		}
		_, e = startDeployment(tx, addressActor+id, p.Job, cur, snapshot{Catalog: next, Plan: plan}, ids)
		return e
	})
	if e == nil || attempted == "" {
		return e
	}
	return s.db.Update(func(tx *sql.Tx) error {
		book, err := recoveryPolicies(tx)
		if err != nil {
			return err
		}
		if p := book[id]; p != nil && p.Request == attempted && p.Phase == "observed" {
			p.mark("sync_failed", "新地址已确认，但目录或业务校验失败。未覆盖原值，请核对授权、收款和端口", now.Unix())
			p.Version++
			if e := persist.Save(tx, addressGuardKey, book); e != nil {
				return e
			}
			return audit(tx, "admin", "address_sync_failed", id)
		}
		return nil
	})
}

func addressSyncConflict(tx *sql.Tx, d deployment, now time.Time) (string, error) {
	if d.Job.Status != "pending" || !strings.HasPrefix(d.Job.Actor, addressActor) {
		return "", nil
	}
	id := strings.TrimPrefix(d.Job.Actor, addressActor)
	book, e := recoveryPolicies(tx)
	if e != nil {
		return "", e
	}
	p := book[id]
	deny := "公网地址同步已暂停或主机身份发生变化"
	if p == nil || p.Job != d.Job.ID || p.Phase != "syncing" || p.Rule.Mode == "off" {
		return deny, nil
	}
	_, st, e := p.approved(tx, now)
	if e != nil || replacementObservation(st, p, now, p.Observed) != p.Observed {
		return deny, nil
	}
	return "", nil
}

func updateExistingPlan(old, next spec.Catalog, plan *commercePlan) bool {
	prior, e := commerceBinding(old, *plan)
	if e != nil || prior == "" || plan.Binding != prior {
		return false
	}
	binding, e := commerceBinding(next, *plan)
	if e != nil || binding == "" || binding == prior {
		return false
	}
	plan.Binding = binding
	return true
}
func updateExistingGrant(old, next spec.Catalog, grant selfGrant, binding *string) bool {
	if *binding == "" || selfBinding(old, grant) != *binding {
		return false
	}
	revised := selfBinding(next, grant)
	if revised == "" || revised == *binding {
		return false
	}
	*binding = revised
	return true
}

// Executed only in the final successful job transaction. Never rewrite the
// signed price, payment, order snapshot, edited targets or an expired binding.
func commitAddressSync(tx *sql.Tx, d deployment) error {
	if !strings.HasPrefix(d.Job.Actor, addressActor) {
		return nil
	}
	book, e := recoveryPolicies(tx)
	if e != nil {
		return e
	}
	id := strings.TrimPrefix(d.Job.Actor, addressActor)
	p := book[id]
	if p == nil || p.Job != d.Job.ID || p.Phase != "syncing" {
		return errors.New("地址同步凭证失效")
	}
	old, next := d.Previous.Catalog, d.Next.Catalog
	expect, e := p.updatedCatalog(old)
	if e != nil || !reflect.DeepEqual(expect, next) {
		return errors.New("地址同步范围已变化")
	}
	plans, e := list[commercePlan](tx, "SELECT body FROM commerce_plans ORDER BY id")
	if e != nil {
		return e
	}
	for _, v := range plans {
		if updateExistingPlan(old, next, &v) {
			raw, e := json.Marshal(v)
			if e != nil {
				return e
			}
			if _, e = tx.Exec("UPDATE commerce_plans SET body=? WHERE id=?", raw, v.ID); e != nil {
				return e
			}
		}
	}
	rows, e := tx.Query("SELECT k FROM kv WHERE k LIKE 'selfservice/%' OR k LIKE 'commerce-effective/%' ORDER BY k")
	if e != nil {
		return e
	}
	var keys []string
	for rows.Next() {
		var k string
		if e := rows.Scan(&k); e != nil {
			rows.Close()
			return e
		}
		keys = append(keys, k)
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		return e
	}
	rows.Close()
	for _, k := range keys {
		if account, ok := strings.CutPrefix(k, "selfservice/"); ok {
			rec, e := selfLoad(tx, account)
			if e != nil {
				return e
			}
			changed := updateExistingGrant(old, next, rec.Grant, &rec.Binding)
			for name, g := range rec.Sources {
				if updateExistingGrant(old, next, g.Grant, &g.Binding) {
					g.Version++
					rec.Sources[name] = g
					changed = true
				}
			}
			if changed {
				rec.Version++
				if e = persist.Save(tx, k, rec); e != nil {
					return e
				}
			}
		} else {
			var v commercePlan
			if e = persist.Load(tx, k, &v); e != nil {
				return e
			}
			if updateExistingPlan(old, next, &v) {
				if e = persist.Save(tx, k, v); e != nil {
					return e
				}
			}
		}
	}
	offers, e := selfBillingBook(tx)
	if e != nil {
		return e
	}
	changed := false
	for id, g := range offers.Offers {
		if updateExistingGrant(old, next, g.Product.Grant, &g.Binding) {
			offers.Offers[id] = g
			changed = true
		}
	}
	if changed {
		if e = persist.Save(tx, selfMeterKey, offers); e != nil {
			return e
		}
	}
	inventory, e := loadSelfInventory(tx)
	if e != nil {
		return e
	}
	changed = false
	for _, set := range []map[string]selfLease{inventory.Active, inventory.Pending} {
		for _, v := range set {
			if v.Ports != nil {
				for i, prior := range v.Ports.Ports[id] {
					v.Ports.Ports[id][i] = p.port(prior)
					changed = true
				}
			}
		}
	}
	if changed {
		if e = persist.Save(tx, selfInventoryKey, inventory); e != nil {
			return e
		}
	}
	grants, e := meteredLoad(tx)
	if e != nil {
		return e
	}
	changed = false
	for _, g := range grants {
		svc, ok := meteredService(old, g.Service)
		if !ok || g.End != "" || g.Binding != meteredBinding(old, svc) {
			continue
		}
		nextHash := meteredBinding(next, svc)
		if nextHash == g.Binding {
			continue
		}
		g.Binding = nextHash
		if address, ok := g.Ports[id]; ok {
			g.Ports[id] = p.port(address)
		}
		changed = true
	}
	if changed {
		if e = persist.Save(tx, meteredKey, grants); e != nil {
			return e
		}
	}
	return audit(tx, "admin", "address_bindings_updated", id)
}
