package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (scope selfScope) checkGroup(v spec.Service) error {
	if v.Self == nil || v.Self.Policy == nil || v.Self.Policy.AccessGroup == "" {
		return nil
	}
	if scope.targetGroup == nil {
		return problem(422, spec.ErrSelfTarget.Error())
	}
	return scope.targetGroup(v)
}

// One check per request or bulk operation. No DNS in a write transaction.
// Hostnames still require explicit hostname permission and a fresh lookup
// with complete answer validation on each actual managed egress.
func targetGroupCheck(db persist.DB, c spec.Catalog) func(spec.Service) error {
	tables := map[string]*access.Runtime{}
	return func(v spec.Service) error {
		id := v.Self.Policy.AccessGroup
		match := tables[id]
		if match == nil {
			i := slices.IndexFunc(c.AccessGroups, func(g spec.AccessGroup) bool { return g.ID == id })
			if i < 0 {
				return problem(422, spec.ErrSelfTarget.Error())
			}
			groups := c.AccessGroups[i : i+1]
			names := access.Domains(groups)
			cache := access.Cache{}
			for _, name := range names {
				var record access.Record
				if db != nil {
					if err := persist.Load(db, accessPrefix+name, &record); err != nil && !errors.Is(err, sql.ErrNoRows) {
						return err
					}
				}
				cache[name] = record
			}
			var err error
			match, err = access.New(groups, cache.For(names, 0))
			if err != nil {
				return problem(422, spec.ErrSelfTarget.Error())
			}
			tables[id] = match
		}
		check := func(target string) bool {
			addr, err := netip.ParseAddrPort(target)
			// Already validated by SelfDialPolicy.Destination. A hostname is
			// resolved only at the final hop; here we reject disallowed literals.
			return err == nil && !match.Match(id, addr.Addr()).Allow
		}
		if check(v.Target) || v.Targets != nil && slices.ContainsFunc(v.Targets.Addresses, check) {
			return problem(422, spec.ErrSelfTarget.Error())
		}
		return nil
	}
}

// Unused-but-sellable grants do not necessarily have a listener in the plan.
// Only scan the commerce books on actual group removal (including rollback).
func guardAccessRemoval(db persist.DB, old, next spec.Catalog) error {
	if len(old.AccessGroups) == 0 {
		return nil
	}
	removed := map[string]bool{}
	for _, g := range old.AccessGroups {
		removed[g.ID] = true
	}
	for _, g := range next.AccessGroups {
		delete(removed, g.ID)
	}
	if len(removed) == 0 {
		return nil
	}
	for _, v := range next.Services {
		if v.Self != nil && v.Self.Policy != nil && removed[v.Self.Policy.AccessGroup] {
			return problem(409, "自助落地仍引用规则组，请先迁移或回收对应规则")
		}
	}
	rows, e := db.Query("SELECT id,enabled,body FROM commerce_plans ORDER BY id")
	if e != nil {
		return e
	}
	for rows.Next() {
		var id string
		var enabled bool
		var raw []byte
		if err := rows.Scan(&id, &enabled, &raw); err != nil {
			rows.Close()
			return err
		}
		if enabled {
			var p commercePlan
			if err := json.Unmarshal(raw, &p); err != nil {
				rows.Close()
				return err
			}
			if p.Self != nil && removed[p.Self.Grant.TargetGroup] {
				rows.Close()
				return problem(409, "在售自助套餐仍使用该组，请先更换落地授权或下架")
			}
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	billing, err := selfBillingBook(db)
	if err != nil {
		return err
	}
	for _, offer := range billing.Offers {
		if offer.Product.Enabled && removed[offer.Product.Grant.TargetGroup] {
			return problem(409, "在售按量产品仍使用该组，请先更换落地授权或下架")
		}
	}
	rows, e = db.Query("SELECT k FROM kv WHERE k LIKE 'selfservice/%' OR k LIKE 'commerce-effective/%' ORDER BY k")
	if e != nil {
		return e
	}
	var ids []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return err
		}
		if id, ok := strings.CutPrefix(k, "selfservice/"); ok {
			ids = append(ids, id)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		rec, e := selfLoad(db, id)
		if e != nil {
			return e
		}
		inUse := func(g selfGrant) bool { return g.Enabled && !g.expired() && removed[g.TargetGroup] }
		if inUse(rec.Grant) || rec.Pending != nil && inUse(rec.Pending.Grant) {
			return problem(409, "手动授权仍使用该组，请先更换落地授权或撤销")
		}
		for _, src := range rec.Sources {
			if !src.Suspended && inUse(src.Grant) {
				return problem(409, "客户权益仍使用该组，请先迁移授权或停用")
			}
		}
	}
	return nil
}
