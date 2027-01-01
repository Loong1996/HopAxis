package control

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// No internal destination, provider mapping, driver or relay identifiers in
// portal snapshots. A handle has meaning only for its issuing account.
func selfGrantView(account string, g selfGrant, admin bool) selfGrant {
	if admin {
		return g
	}
	g.TargetGroup = "" // Group IDs and policy definitions stay in administration.
	if g.Limits != nil && g.Limits.Bonus != nil {
		limits := *g.Limits
		limits.Bonus = nil
		g.Limits = &limits
	}
	g.Templates = slices.Clone(g.Templates)
	g.Destinations = slices.Clone(g.Destinations)
	g.Restrictions = slices.Clone(g.Restrictions)
	for i, o := range g.Templates {
		g.Templates[i].ID = selfHandle(account, "t", o.ID)
	}
	for i, o := range g.Destinations {
		g.Destinations[i].ID = selfHandle(account, "d", o.ID)
	}
	for i, r := range g.Restrictions {
		g.Restrictions[i].Template = selfHandle(account, "t", r.Template)
	}
	return g
}
func selfSourceView(c spec.Catalog, account string, source selfSource, admin bool, used int) map[string]any {
	g := source.Grant
	valid := source.usable(c)
	reason := ""
	switch {
	case source.Suspended:
		reason = "suspended"
	case g.expired():
		reason = "expired"
	case !g.Enabled:
		reason = "disabled"
	case !valid:
		reason = "resources"
	}
	opts := []map[string]any{}
	if valid || admin {
		for _, o := range g.Templates {
			t := selfTemplateByID(c, o.ID)
			id := o.ID
			if !admin {
				id = selfHandle(account, "t", o.ID)
			}
			send := "off"
			if t.Transport != nil && t.Transport.ProxySend != "" {
				send = t.Transport.ProxySend
			}
			opts = append(opts, map[string]any{
				"id": id, "label": o.Label, "protocols": g.protocols(t), "proxy_default": send,
				"family_supported": selfFamilyAvailable(t), "listen_family": t.ListenFamily, "target_family": t.TargetFamily,
			})
		}
	} else {
		g = selfGrant{}
	}
	remaining := max(0, g.Limit-used)
	if valid && g.Limit == 0 {
		// Legacy clients gate creation on remaining > 0. The catalog cap
		// still bounds any single grant even without a grant-specific cap.
		remaining = max(0, spec.MaxServices-used)
	}
	var next int64
	if g.IX != nil && source.FrontAt > 0 {
		next = source.FrontAt + int64(g.IX.ChangeSeconds)
	}
	return map[string]any{"fronts": source.Fronts, "next_front_change": next, "id": source.handle(account), "kind": source.Kind, "label": source.Label, "valid": valid,
		"expired": source.Grant.expired(), "grant": selfGrantView(account, g, admin), "used": used, "remaining": remaining, "unlimited": valid && g.Limit == 0,
		"reserved_first": source.ReservedFirst, "reserved_last": source.ReservedLast, "templates": opts,
		"version": source.Version, "reason": reason}
}

type selfUsage struct {
	RX         uint64 `json:"rx"`
	TX         uint64 `json:"tx"`
	Incomplete bool   `json:"incomplete"`
}

func selfState(db persist.DB, cur snapshot, account string, rec selfRecord, admin bool) (any, error) {
	offers, bills, err := selfMeterViews(db, cur.Catalog, account, admin)
	if err != nil {
		return nil, err
	}
	ruleQuota, grantQuota, err := selfQuotas(db, cur, rec, account)
	if err != nil {
		return nil, err
	}
	accountPaused, err := selfAccountQuotaPaused(db, account)
	if err != nil {
		return nil, err
	}
	meters, err := readSelfUsage(db, rec, time.Now())
	usage := meters.Visible
	if err != nil {
		return nil, err
	}
	stops, err := loadTargetStops(db)
	if err != nil {
		return nil, err
	}
	nodes, err := stateNodes(db, cur.Catalog.Nodes)
	if err != nil {
		return nil, err
	}
	online := map[string]bool{}
	throttled := map[string]int{}
	for _, n := range nodes {
		online[n.ID] = n.Online && !n.Diverged
		if online[n.ID] && n.Limits != nil {
			for _, sample := range n.Limits.Entries {
				if sample.ProductLimited {
					throttled[sample.ServiceID]++
				}
			}
		}
	}
	byService := map[string][]string{}
	offline := map[string]bool{}
	visible, held, err := publishedRoutesWithHolds(db, cur)
	if err != nil {
		return nil, err
	}
	for _, route := range visible {
		if online[route.Entry] {
			byService[route.ServiceID] = append(byService[route.ServiceID], route.Endpoint)
		} else {
			offline[route.ServiceID] = true
		}
	}
	status := ""
	if rec.Job != "" {
		j, err := read[spec.Job](db, "SELECT body FROM jobs WHERE id=?", rec.Job)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		status = j.Status
	}
	rec.cleanGroups(cur.Catalog, account)
	var latest any
	if rec.LastBatchJob != "" && len(rec.LastBatch) > 0 {
		j, e := read[spec.Job](db, "SELECT body FROM jobs WHERE id=?", rec.LastBatchJob)
		if e == nil {
			latest = selfBatchReply(rec.LastBatch, j.Status)
		} else if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
	}
	g := rec.Grant
	valid := rec.source(manualSelfSource).usable(cur.Catalog)
	if !admin && !valid {
		g = selfGrant{}
	}
	var sources []map[string]any
	counts := map[string]int{}
	for _, v := range cur.Catalog.Services {
		if rec.owns(account, v) {
			counts[selfSourceID(v)]++
		}
	}
	ids := []string{}
	for id := range rec.Sources {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	ids = append([]string{manualSelfSource}, ids...)
	available := map[string]bool{}
	free := map[string]bool{}
	for _, id := range ids {
		src := rec.source(id)
		view := selfSourceView(cur.Catalog, account, src, admin, counts[id])
		view["raw_usage"] = meters.BySource[id]
		if q, ok := grantQuota[id]; ok {
			view["quota"] = q
		}
		if billing, ok := bills[src.handle(account)]; ok {
			view["billing"] = billing
		}
		available[id] = view["valid"].(bool)
		if available[id] && view["remaining"].(int) > 0 {
			free[id] = true
		}
		sources = append(sources, view)
	}
	policies, e := accountLimitRules(db)
	if e != nil {
		return nil, e
	}
	policy := policies[account]
	groups := directoryGroups(rec)
	rules := []map[string]any{}
	for _, v := range cur.Catalog.Services {
		if !rec.owns(account, v) {
			continue
		}
		source := rec.source(selfSourceID(v))
		t := selfTemplateByID(cur.Catalog, v.TemplateID)
		destination, template := v.DestinationID, v.TemplateID
		if !admin {
			template = selfHandle(account, "t", template)
			if destination != "" {
				destination = selfHandle(account, "d", destination)
			}
		}
		reasons := selfReasonList(v)
		if stops.Stopped[v.ID] != "" {
			if v.Self == nil {
				reasons = nil
			}
			if !slices.Contains(reasons, "target_policy") {
				reasons = append(reasons, "target_policy")
			}
		}
		reasons = append(reasons, held[v.ID]...)
		exhausted := accountPaused || ruleQuota[v.ID].Exhausted || grantQuota[source.ID].Exhausted
		if ruleQuota[v.ID].Exhausted {
			reasons = append(reasons, "rule_quota")
		}
		if grantQuota[source.ID].Exhausted {
			reasons = append(reasons, "grant_quota")
		}
		if accountPaused {
			reasons = append(reasons, "account_quota")
		}
		expired := source.Grant.expired() || selfIndependentExpired(v)
		if expired && !slices.Contains(reasons, "expired") {
			reasons = append(reasons, "expired")
		}
		if !available[source.ID] && !source.Grant.expired() {
			reasons = append(reasons, "grant")
		}
		effective := "off"
		if t.Transport != nil && t.Transport.ProxySend != "" {
			effective = t.Transport.ProxySend
		}
		proto := t.Protocol
		readOnly := v.Self != nil && v.Self.Managed
		row := map[string]any{"id": v.ID, "source": source.handle(account), "name": v.Name, "port": v.Port, "disabled": v.Disabled,
			"template": template, "destination": destination, "destination_mode": "fixed", "readonly": readOnly,
			"usage": usage[v.ID], "reasons": reasons, "limits": v.Limits, "up": v.UpMbps, "down": v.DownMbps, "proxy": "inherit"}
		families := selfEffectiveFamilies(v, t)
		row["listen_family"], row["target_family"] = v.ListenFamily, v.TargetFamily
		row["listen_family_effective"], row["target_family_effective"] = families.Listen, families.Target
		transferable := len(free) > 0 && selfCanMove(v) && stops.Stopped[v.ID] == ""
		row["can_move"] = transferable && (len(free) > 1 || !free[source.ID])
		row["can_copy"] = transferable && available[source.ID] && (!v.Disabled || slices.Equal(selfReasonList(v), []string{"user"}))
		if r := v.Self; r != nil {
			if admin && r.Managed {
				row["managed"] = selfManagedLimits(v)
			}
			if r.Protocol != "" {
				proto = r.Protocol
			}
			if r.Proxy != "" {
				effective = r.Proxy
				row["proxy"] = r.Proxy
			}
			if v.SharedQuota != nil {
				quota := *v.SharedQuota
				if !admin {
					quota.Epoch, quota.PoolID, quota.Bonus = "", "", nil
				}
				row["shared_quota"] = quota
			}
			if !r.Created.IsZero() {
				row["created"] = r.Created
			}
			if r.Mode == "custom" {
				if v.Targets != nil {
					items := []selfTarget{}
					for _, raw := range v.Targets.Addresses {
						items = append(items, selfDisplayTarget(raw))
					}
					row["destination_mode"] = "multi"
					row["targets"] = selfTargets{Version: 1, Strategy: v.Targets.Strategy, Items: items}
				} else {
					target := selfDisplayTarget(v.Target)
					row["destination_mode"] = "custom"
					row["target_host"] = target.Host
					row["target_port"] = target.Port
				}
			}
		}
		if v.Limits != nil && v.Limits.TriggerMbps > 0 {
			row["limited_entries"] = throttled[v.ID]
		}
		row["can_reset"] = policy.Enabled && policy.AllowReset && !policy.expired(time.Now()) && !readOnly && v.SharedQuota == nil && (v.Limits == nil || v.Limits.QuotaBytes == 0)
		if at, ok := rec.DisplayDates[v.ID]; ok {
			row["created"] = at
			row["date_adjusted"] = true
		}
		row["protocol"] = proto
		row["raw_usage"] = meters.Raw[v.ID]
		if b, ok := rec.Baselines[v.ID]; ok {
			row["display_reset_at"] = b.At
		}
		if quota, ok := ruleQuota[v.ID]; ok {
			row["rule_usage"] = quota
		}
		row["proxy_effective"] = effective
		phase := "confirmed"
		switch {
		case v.Disabled:
			phase = "stopped"
		case expired:
			phase = "expired"
		case exhausted:
			phase = "restricted"
		case offline[v.ID] || len(byService[v.ID]) == 0:
			phase = "unknown"
		}
		if !v.Disabled && !expired && !exhausted {
			row["endpoints"] = byService[v.ID]
		}
		row["phase"] = phase
		row["live_allowed"] = available[source.ID] && !expired && !v.Disabled && !exhausted
		row["groups"] = groups[v.ID]
		rules = append(rules, row)
	}
	return map[string]any{"no_create": policy.Enabled && (policy.NoCreate || policy.expired(time.Now())), "account": account, "version": rec.Version, "revision": cur.Revision, "grant": selfGrantView(account, g, admin),
		"valid": valid, "sources": sources, "metered": offers, "groups": rec.Groups, "layout": rec.Layout, "batch": latest, "rules": rules, "status": status}, nil
}

// Public SDK clients can round-trip a protected service's ordinary fields.
// Internal source permissions and Node dial constraints are never input
// parameters of an API key and never leave the console projection.
func publicSelfState(out *spec.State) {
	if slices.ContainsFunc(out.Catalog.Services, func(v spec.Service) bool { return v.Self != nil || v.GrantQuota != nil }) {
		out.Catalog.Services = slices.Clone(out.Catalog.Services)
		for i, v := range out.Catalog.Services {
			if v.Self != nil || v.GrantQuota != nil {
				out.Catalog.Services[i].Self = nil
				out.Catalog.Services[i].GrantQuota = nil
			}
		}
	}
	publicSelfPlan(&out.Plan)
}

// Service ownership is still compared against the committed catalog by
// guardSelfService. An omitted private field never erases an authorization.
func restoreSelfMetadata(db persist.DB, base int64, c *spec.Catalog) error {
	if !slices.ContainsFunc(c.Services, func(v spec.Service) bool {
		return v.Self != nil || v.GrantQuota != nil || strings.HasPrefix(v.ID, "ss-")
	}) {
		return nil
	}
	cur, err := current(db)
	if err != nil {
		return err
	}
	if cur.Revision != base {
		return problem(409, "配置已有更新，请刷新")
	}
	protected := map[string]spec.Service{}
	for _, v := range cur.Catalog.Services {
		if v.Self != nil || v.GrantQuota != nil {
			protected[v.ID] = v
		}
	}
	for i, v := range c.Services {
		if v.Self != nil || v.GrantQuota != nil {
			return problem(403, "自助授权不是公开接口参数")
		}
		if original, ok := protected[v.ID]; ok {
			c.Services[i].Self = original.Self
			c.Services[i].GrantQuota = original.GrantQuota
		}
	}
	return nil
}

func publicSelfPlan(p *spec.Plan) {
	if !slices.ContainsFunc(p.Listeners, func(l spec.Listener) bool { return l.SelfTargets != nil || len(l.Shared) != 0 }) {
		return
	}
	p.Listeners = slices.Clone(p.Listeners)
	for i := range p.Listeners {
		if p.Listeners[i].SelfTargets != nil && p.Listeners[i].Role == "entry" && strings.HasPrefix(p.Listeners[i].ServiceID, "ss-") {
			p.Listeners[i].Allow = []string{}
		}
		p.Listeners[i].SelfTargets = nil
		p.Listeners[i].Shared = nil
	}
}
