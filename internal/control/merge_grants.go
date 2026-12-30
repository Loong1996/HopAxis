package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (p *mergePlan) sourceID(account, id string) string {
	if target := p.names["self-grant"][account+"/"+id]; target != "" {
		return target
	}
	if strings.HasPrefix(id, "sg-") {
		return p.name("service", id)
	}
	if id == "" || id == manualSelfSource {
		if u := p.accounts[account]; u != nil && u.New {
			return manualSelfSource
		}
		id = manualSelfSource
	}
	return "im-" + p.stable("source", account+"/"+id)[:24]
}
func (p *mergePlan) applyGrant(g selfGrant) selfGrant {
	g.TargetGroup = p.name("access", g.TargetGroup)
	g.Templates = slices.Clone(g.Templates)
	for i, t := range g.Templates {
		g.Templates[i].ID = p.name("template", t.ID)
	}
	g.Destinations = slices.Clone(g.Destinations)
	for i, v := range g.Destinations {
		g.Destinations[i].ID = p.name("destination", v.ID)
	}
	g.Restrictions = slices.Clone(g.Restrictions)
	for i, r := range g.Restrictions {
		g.Restrictions[i].Template = p.name("template", r.Template)
	}
	if g.Limits != nil {
		l := *g.Limits
		l.Bonus = nil
		g.Limits = &l
	}
	return g
}
func (p *mergePlan) product(plan commercePlan) commercePlan {
	plan.ID = p.name("plan", plan.ID)
	plan.Enabled = false
	plan.Template = p.name("template", plan.Template)
	plan.Destination = p.name("destination", plan.Destination)
	plan.Limits.Bonus = nil
	plan.Binding = ""
	if plan.Self != nil {
		v := *plan.Self
		v.Grant = p.applyGrant(v.Grant)
		plan.Self = &v
	}
	binding, e := commerceBinding(p.next.Catalog, plan)
	if e == nil {
		plan.Binding = binding
	}
	return plan
}
func (p *mergePlan) products() error {
	if p.src.db == nil {
		return nil
	}
	var source []commercePlan
	if e := p.readSource("SELECT id,enabled,body FROM commerce_plans ORDER BY id", func(rows *sql.Rows) error {
		var id string
		var enabled bool
		var data []byte
		if e := rows.Scan(&id, &enabled, &data); e != nil {
			return e
		}
		var plan commercePlan
		if e := json.Unmarshal(data, &plan); e != nil || !commerceKey.MatchString(id) || plan.ID != id || plan.Price < 0 || plan.Price > commerceMaxCents || plan.Days <= 0 || plan.Days > 3650 || plan.validatePeriods() != nil || plan.Limits.Validate() != nil || !commerceText(plan.Name, 56) {
			return problem(422, "来源套餐编号、期限或资源不合法")
		}
		if _, e := plan.Description.render(); e != nil {
			return e
		}
		source = append(source, plan)
		return nil
	}); e != nil {
		return e
	}
	book, e := loadRenewalBook(p.src.db)
	if e != nil {
		return e
	}
	for _, v := range source {
		plan := p.product(v)
		p.plans[v.ID] = plan
		add, e := p.once("plan", v.ID, plan.ID, v, false)
		if e != nil {
			return e
		}
		var count int
		if e = p.tx.QueryRow("SELECT count(*) FROM commerce_plans WHERE id=?", plan.ID).Scan(&count); e != nil {
			return e
		}
		if !add {
			if count != 1 {
				return problem(409, "已映射的目标套餐不存在")
			}
			continue
		}
		if count != 0 {
			return problem(409, "稳定套餐编号在目标中已存在")
		}
		if plan.prepare(p.next.Catalog) != nil {
			plan.Binding = ""
			p.plans[v.ID] = plan
			p.risk("部分套餐缺少可核实的路由。需先编辑并重新确认绑定，不能直接发放。")
		}
		raw, e := json.Marshal(plan)
		if e != nil {
			return e
		}
		p.stage(func() error {
			_, e := p.tx.Exec("INSERT INTO commerce_plans(id,enabled,body) VALUES(?,0,?)", plan.ID, raw)
			return e
		})
		if plan.cumulative() {
			var sold soldInventory
			if e = persist.Load(p.src.db, soldKey(v.ID), &sold); e != nil || sold.Sold < 0 {
				return problem(422, "累计售出快照缺失或异常")
			}
			p.save(soldKey(plan.ID), soldInventory{Sold: sold.Sold})
		}
		if rule, ok := book.Plans[v.ID]; ok {
			// No opt-in, daily slot or scheduled charge may cross controllers.
			rule.Auto = false
			rule.Version = ""
			p.hold("renewal", v.ID, rule)
			p.note("renewal", v.ID, plan.ID, "hold", "需重新授权自动续费与签到规则")
		}
	}
	return nil
}

func (p *mergePlan) subscriptionGrant(old, id string, u *mergeAccount, source selfSource, rec *selfRecord) error {
	target := p.sourceID(old, id)
	add, e := p.once("self-grant", old+"/"+id, target, source, true)
	if e != nil || !add {
		return e
	}
	fresh := source
	fresh.ID = target
	fresh.Grant = p.applyGrant(source.Grant)
	fresh.Grant.Enabled = false
	fresh.Suspended = true
	fresh.ExtraBytes = 0
	fresh.Epoch = ""
	fresh.Binding = selfBinding(p.next.Catalog, fresh.Grant)
	fresh.Plan = p.name("plan", source.Plan)
	if id == manualSelfSource && target == manualSelfSource {
		rec.Grant, rec.Binding = fresh.Grant, fresh.Binding
		return nil
	}
	if _, ok := rec.Sources[target]; ok {
		return problem(409, "独立授权来源已存在，未覆盖现有客户授权")
	}
	if id == manualSelfSource {
		fresh.Kind = "imported"
	}
	if source.ReservedFirst != 0 {
		p.hold("reserved", old+"/"+id, map[string]any{"account": u.To, "first": source.ReservedFirst, "last": source.ReservedLast, "id": target})
		p.note("reserved", old+"/"+id, target, "hold", "不抢占已有端口，重新分配后才能启用")
		fresh.ReservedFirst, fresh.ReservedLast = 0, 0
	}
	rec.Sources[target] = fresh
	return nil
}
func (p *mergePlan) selfEntitlements() error {
	for _, old := range slices.Sorted(maps.Keys(p.accounts)) {
		u := p.accounts[old]
		if p.skipped[old] {
			continue
		}
		source, e := selfLoad(p.src.db, old)
		if e != nil {
			return e
		}
		if source.Pending != nil {
			return problem(409, "来源客户有未完成的授权变更")
		}
		if len(source.Sources)+len(source.Owned)+len(source.Grant.Templates)+len(source.History) == 0 {
			continue
		}
		rec, e := selfLoad(p.tx, u.To)
		if e != nil {
			return e
		}
		if rec.Pending != nil {
			return problem(409, "目标客户有未完成的授权变更")
		}
		if rec.Owned == nil {
			rec.Owned = map[string]bool{}
		}
		if rec.History == nil {
			rec.History = map[string]string{}
		}
		if rec.Sources == nil {
			rec.Sources = map[string]selfSource{}
		}
		start := p.report.Counts["self-grant"].Held + p.report.Counts["self-ownership"].Created + p.report.Counts["customer-group"].Created
		if len(source.Grant.Templates) > 0 {
			if e = p.subscriptionGrant(old, manualSelfSource, u, source.source(manualSelfSource), &rec); e != nil {
				return e
			}
		}
		for _, id := range slices.Sorted(maps.Keys(source.Sources)) {
			src := source.Sources[id]
			if src.ID != id {
				return problem(422, "来源自助授权编号不匹配")
			}
			if e = p.subscriptionGrant(old, id, u, src, &rec); e != nil {
				return e
			}
		}
		seen := map[string]bool{}
		for _, v := range p.src.snap.Catalog.Services {
			if v.Owner == "selfservice-"+old && !source.owns(old, v) {
				return problem(409, "客户规则未通过所有权复核")
			}
			if !source.owns(old, v) {
				continue
			}
			seen[v.ID] = true
			mapped := p.name("service", v.ID)
			add, e := p.once("self-ownership", old+"/"+v.ID, mapped, selfSourceID(v), false)
			if e != nil {
				return e
			}
			if add {
				rec.Owned[mapped] = true
				rec.History[mapped] = p.sourceID(old, selfSourceID(v))
			}
		}
		for _, id := range slices.Sorted(maps.Keys(source.History)) {
			if seen[id] {
				continue
			}
			mapped := p.name("service", id)
			add, e := p.once("self-ownership", old+"/"+id, mapped, source.History[id], false)
			if e != nil {
				return e
			}
			if add {
				rec.History[mapped] = p.sourceID(old, source.History[id])
			}
		}
		for _, group := range source.Groups {
			id := p.name("group", old+"/"+group.ID)
			add, e := p.once("customer-group", old+"/"+group.ID, id, group, false)
			if e != nil {
				return e
			}
			if !add {
				continue
			}
			group.ID = id
			group.Rules = p.remap("service", group.Rules)
			group.Rules = slices.DeleteFunc(group.Rules, func(id string) bool { return !rec.Owned[id] })
			if len(group.Rules) > 0 {
				if slices.ContainsFunc(rec.Groups, func(v selfGroup) bool { return v.Name == group.Name }) {
					group.Name = "导入组-" + id[:14]
				}
				rec.Groups = append(rec.Groups, group)
			}
		}
		if start != p.report.Counts["self-grant"].Held+p.report.Counts["self-ownership"].Created+p.report.Counts["customer-group"].Created {
			rec.Version++
			p.save("selfservice/"+u.To, rec)
		}
	}
	return nil
}
func (p *mergePlan) entitlements() error {
	if p.src.db == nil {
		return nil
	}
	if e := p.readSource("SELECT account,plan FROM commerce_grants ORDER BY account,plan", func(rows *sql.Rows) error {
		var old, original string
		if e := rows.Scan(&old, &original); e != nil {
			return e
		}
		if p.skipped[old] {
			p.note("grant", "", "", "omit", "")
			return nil
		}
		account, e := p.owner(old)
		if e != nil {
			return e
		}
		plan := p.plans[original]
		if plan.ID == "" {
			return problem(409, "授权套餐不存在")
		}
		add, e := p.once("grant", old+"/"+original, account+"/"+plan.ID, original, true)
		if e != nil || !add {
			return e
		}
		var enabled bool
		e = p.tx.QueryRow("SELECT enabled FROM commerce_plans WHERE id=?", plan.ID).Scan(&enabled)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if enabled {
			p.hold("grant", old+"/"+original, map[string]string{"account": account, "plan": plan.ID})
			p.risk("目标已上架的套餐不会自动接收后续来源授权，请逐户重新授权。")
			return nil
		}
		p.stage(func() error { _, e := p.tx.Exec("INSERT INTO commerce_grants VALUES(?,?)", account, plan.ID); return e })
		return nil
	}); e != nil {
		return e
	}
	type subscription struct {
		User, Plan, Service string
		Expires             int64
	}
	var subs []subscription
	if e := p.readSource("SELECT account,plan,service,expires FROM commerce_subscriptions ORDER BY account,plan", func(rows *sql.Rows) error {
		var sub subscription
		if e := rows.Scan(&sub.User, &sub.Plan, &sub.Service, &sub.Expires); e != nil {
			return e
		}
		subs = append(subs, sub)
		return nil
	}); e != nil {
		return e
	}
	inventory, e := loadSelfInventory(p.tx)
	if e != nil {
		return e
	}
	touched := false
	for _, v := range subs {
		if p.skipped[v.User] {
			p.note("subscription", "", "", "omit", "")
			continue
		}
		account, e := p.owner(v.User)
		if e != nil {
			return e
		}
		target := p.plans[v.Plan]
		service := p.name("service", v.Service)
		if service == "" || target.ID == "" || v.Expires < 0 {
			return problem(422, "订阅缺少归属、套餐或服务编号")
		}
		if target.Self != nil {
			r, e := selfLoad(p.src.db, v.User)
			if e != nil {
				return e
			}
			source := r.Sources[v.Service]
			if v.Expires != 0 && (source.ID != v.Service || source.Plan != v.Plan || source.Kind != "subscription") {
				return problem(409, "自助订阅与授权来源不符")
			}
		} else if v.Expires != 0 && !slices.ContainsFunc(p.src.snap.Catalog.Services, func(x spec.Service) bool { return x.ID == v.Service && x.Owner == "portal-"+v.User }) {
			return problem(409, "固定订阅的原规则归属不匹配")
		}
		add, e := p.once("subscription", v.User+"/"+v.Plan, service, v, true)
		if e != nil {
			return e
		}
		if !add {
			continue
		}
		if sid, until, _, err := readSubscription(p.tx, account, target.ID); err != nil {
			return err
		} else if sid != "" || until != 0 {
			return problem(409, "已有目标订阅，不会覆盖本地权益")
		}
		p.stage(func() error {
			_, e := p.tx.Exec("INSERT INTO commerce_subscriptions(account,plan,service,expires) VALUES(?,?,?,?)", account, target.ID, service, v.Expires)
			return e
		})
		if target.Self != nil && v.Expires > 0 {
			if _, ok := inventory.Active[service]; ok {
				return problem(409, "自助授权已被占用")
			}
			inventory.Active[service] = selfLease{Account: account, Plan: target.ID, Service: service, Until: v.Expires}
			touched = true
		}
		var original string
		if e = tgLoad(p.src.db, "commerce-origin/"+v.Service, &original); e != nil {
			return e
		}
		if original != "" {
			p.save("commerce-origin/"+service, original)
		}
		var old commercePlan
		if e = persist.Load(p.src.db, "commerce-effective/"+v.Service, &old); e == nil {
			if old.ID != v.Plan {
				return problem(409, "来源订阅的套餐版本不一致")
			}
			target = p.product(old)
		} else if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if v.Expires != 0 {
			p.save("commerce-effective/"+service, target)
		}
		stamp := p.stable("subscription", v.User+"/"+v.Plan)
		if v.Expires > 0 {
			t, e := loadIndividual(p.src.db, v.Service)
			if e != nil {
				return e
			}
			if t.Price != nil && (*t.Price < 0 || *t.Price > commerceMaxCents) {
				return problem(422, "来源合同续费价格无效")
			}
			if t != (individualTerms{}) {
				p.save(individualKey(service), t)
			}
		} else {
			var prior string
			if e := tgLoad(p.src.db, "commerce-stamp/"+v.Service, &prior); e != nil {
				return e
			}
			if strings.HasPrefix(prior, "archive/") {
				stamp = "archive/" + stamp
			}
		}
		p.save("commerce-stamp/"+service, stamp)
	}
	if touched {
		p.save(selfInventoryKey, inventory)
	}
	return p.selfEntitlements()
}
