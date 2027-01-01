package control

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Self-service products issue an entitlement first. A purchase does not
// reserve a fictitious destination, service or listening socket.
type selfProduct struct {
	Grant   selfGrant `json:"grant"`
	Reserve int       `json:"reserve,omitempty"`
}

const selfInventoryKey = "self-inventory/v1"

type selfLease struct {
	Account, Service, Plan string
	Until                  int64
	Ports                  *spec.SelfPortHold
}
type selfInventory struct {
	Active  map[string]selfLease
	Pending map[string]selfLease
}

func loadSelfInventory(db persist.DB) (selfInventory, error) {
	b := selfInventory{}
	err := persist.Load(db, selfInventoryKey, &b)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if b.Active == nil {
		b.Active = map[string]selfLease{}
	}
	if b.Pending == nil {
		b.Pending = map[string]selfLease{}
	}
	return b, err
}

func (book selfInventory) apply(cur *snapshot) error {
	priorHolds := cur.Plan.SelfHolds
	cur.Plan.SelfHolds = nil
	for id, h := range priorHolds {
		if strings.HasPrefix(id, "direct-") {
			if cur.Plan.SelfHolds == nil {
				cur.Plan.SelfHolds = map[string]spec.SelfPortHold{}
			}
			cur.Plan.SelfHolds[id] = h
		}
	}
	live := map[string]bool{}
	for _, v := range cur.Catalog.Services {
		if !v.Disabled && v.Self != nil {
			live[v.Self.Source] = true
		}
	}
	for _, items := range []map[string]selfLease{book.Active, book.Pending} {
		for id, lease := range items {
			if lease.Ports == nil {
				continue
			}
			if lease.Service == "" || lease.Ports.Owner != "selfservice-"+lease.Account {
				return errors.New("自助保留端口归属不一致")
			}
			if id == lease.Service && lease.Until > 0 && lease.Until <= time.Now().Unix() && !live[lease.Service] {
				continue
			}
			if cur.Plan.SelfHolds == nil {
				cur.Plan.SelfHolds = map[string]spec.SelfPortHold{}
			}
			cur.Plan.SelfHolds[lease.Service] = *lease.Ports
		}
	}
	return nil
}

func attachSelfHolds(db persist.DB, cur *snapshot) error {
	book, e := loadSelfInventory(db)
	if e != nil {
		return e
	}
	if len(book.Active) == 0 && len(book.Pending) == 0 && len(cur.Plan.SelfHolds) == 0 {
		return nil
	}
	return book.apply(cur)
}

func selfProductBinding(c spec.Catalog, p commercePlan) (string, error) {
	if p.Self == nil || p.Template != "" || p.Destination != "" {
		return "", problem(422, "自助权益与固定订阅不能混用")
	}
	g := p.Self.Grant
	if g.DestinationMode == "" || g.ExpiresAt != "" || g.Limits != nil || g.Up != 0 || g.Down != 0 {
		return "", problem(422, "自助产品须明确选择目标模式，期限、速率和流量由套餐提供")
	}
	if e := g.validate(c); e != nil {
		return "", e
	}
	if p.Self.Reserve < 0 || p.Self.Reserve > g.Last-g.First+1 {
		return "", problem(422, "连续保留端口数超出范围，填写 0 表示不预留")
	}
	for _, opt := range g.Templates {
		t := selfTemplateByID(c, opt.ID)
		if t.Driver == "iptables" || t.Driver == "nftables" {
			return "", problem(422, "此资源不支持节点本地到期，不能出售自助权益")
		}
		if (p.Limits.QuotaBytes > 0 || p.Limits.TriggerMbps > 0) && !t.Meter {
			return "", problem(422, "共享额度需要启用全部模板的入口计量")
		}
	}
	// Include the full grant including visible aliases, allocation policy
	// and restrictions. Existing purchases use their own frozen copy.
	return memberHash([]any{selfBinding(c, g), p.Self}), nil
}

func selfProductView(_ *sql.Tx, p commercePlan, _ string) (any, error) {
	if p.Self == nil {
		return nil, nil
	}
	g := p.Self.Grant
	templates := []string{}
	restrictions := []selfRestriction{}
	for _, o := range g.Templates {
		templates = append(templates, o.Label)
		if extra := g.restriction(o.ID); extra.Template != "" {
			extra.Template = o.Label
			restrictions = append(restrictions, extra)
		}
	}
	return map[string]any{"ix": g.IX, "destination_mode": g.mode(), "templates": templates, "protocols": g.Protocols,
		"restrictions": restrictions,
		"first":        g.First, "last": g.Last, "manual": g.manual(), "auto": g.Auto, "random": g.Random, "limit": g.Limit,
		"reserve": p.Self.Reserve, "address_mode": g.AddressMode, "addresses": g.Addresses, "target_ports": g.TargetPorts,
		"domains": g.Domains, "max_targets": max(1, g.MaxTargets), "allow_proxy": g.AllowProxy, "allow_test": g.AllowTest,
		"allow_looking_glass": g.AllowLookingGlass, "up": p.Up, "down": p.Down, "limits": p.Limits}, nil
}

func selfProductLease(c snapshot, book selfInventory, p commercePlan, o commerceOrder) (selfLease, error) {
	if p.Self == nil || !strings.HasPrefix(o.Service, "sg-") || o.Account == "" || o.Plan != p.ID || o.ID == "" {
		return selfLease{}, problem(409, "订单与自助产品不匹配")
	}
	lease := selfLease{Account: o.Account, Service: o.Service, Plan: o.Plan, Until: o.Expires}
	for id, item := range book.Pending {
		if item.Service == o.Service && id != o.ID {
			return lease, problem(409, "此权益另有待确认订单")
		}
	}
	prior, exists := book.Active[o.Service]
	if exists && (prior.Account != o.Account || prior.Plan != o.Plan) {
		return lease, problem(409, "自助权益归属不一致")
	}
	if o.Kind == "stop" {
		if !exists {
			return lease, problem(409, "未找到可停用的自助权益")
		}
		lease.Ports = prior.Ports
		return lease, nil
	}
	if binding, e := selfProductBinding(c.Catalog, p); e != nil || p.Binding != "" && binding != p.Binding {
		return lease, problem(409, "自助产品资源发生变化，请管理员重新确认")
	}
	if p.Self.Reserve == 0 {
		return lease, nil
	}
	g := p.Self.Grant
	ids := []string{}
	for _, v := range g.Templates {
		ids = append(ids, v.ID)
	}
	preferred := 0
	if prior.Ports != nil && prior.Until > time.Now().Unix() {
		preferred = prior.Ports.First
	}
	if hold, ok := book.Pending[o.ID]; ok && hold.Ports != nil {
		preferred = hold.Ports.First
	}
	if err := book.apply(&c); err != nil {
		return lease, err
	}
	hold, e := planner.SelfPortReservation(c.Catalog, c.Plan, ids, "selfservice-"+o.Account, o.Service, g.First, g.Last, p.Self.Reserve, preferred)
	if e != nil {
		return lease, problem(409, e.Error())
	}
	lease.Ports = &hold
	return lease, nil
}

func selfProductReserve(tx *sql.Tx, p commercePlan, o commerceOrder, _ int64) error {
	if p.Self == nil {
		return nil
	}
	book, err := loadSelfInventory(tx)
	if err != nil {
		return err
	}
	cur, err := current(tx)
	if err != nil {
		return err
	}
	if e := checkSubscriptionAccess(tx, cur.Catalog, p, o); e != nil {
		return e
	}
	hold, e := selfProductLease(cur, book, p, o)
	if e != nil {
		return e
	}
	if prior, ok := book.Pending[o.ID]; ok {
		if prior.Account != hold.Account || prior.Service != hold.Service || prior.Plan != hold.Plan || !reflect.DeepEqual(prior.Ports, hold.Ports) {
			return problem(409, "预留端口或账户已改变，必须重新下单")
		}
	}
	book.Pending[o.ID] = hold
	if e = book.apply(&cur); e != nil {
		return e
	}
	if hold.Ports != nil {
		if e = accountCatalogWithHolds(tx, o.Account, cur.Catalog, cur.Catalog, cur.Plan.SelfHolds, o.ID); e != nil {
			return e
		}
		if _, e = planner.Build(cur.Catalog, cur.Plan); e != nil {
			return problem(409, "连续端口无法预留，请核对入口、NAT 和其他产品库存")
		}
	}
	return persist.Save(tx, selfInventoryKey, book)
}

func selfProductSource(p commercePlan, o commerceOrder, q renewalQuote, rec selfRecord, cur snapshot, lease selfLease) (selfSource, error) {
	prev := rec.Sources[o.Service]
	src := prev
	if prev.ID != "" && (prev.Plan != p.ID || prev.Kind != "subscription") {
		return src, problem(409, "权益来源不一致")
	}
	if prev.ID != "" && o.Kind != "stop" && ((prev.Grant.IX != nil) != (p.Self.Grant.IX != nil) || p.Self.Grant.IX != nil && len(prev.Fronts) > p.Self.Grant.IX.MaxIPs) {
		return src, problem(409, "现有前置绑定与新授权不兼容")
	}
	src.ID, src.Plan, src.Label, src.Kind = o.Service, o.Plan, p.Name, "subscription"
	src.Version++
	if o.Kind == "stop" {
		if prev.ID == "" {
			return src, problem(409, "没有可停用的权益")
		}
		src.Suspended = true
		src.Grant.Enabled = false
		src.ReservedFirst, src.ReservedLast = 0, 0
		return src, nil
	}
	if o.Expires <= time.Now().Unix() {
		return src, problem(409, "自助权益必须有有效截止时间")
	}
	g := p.Self.Grant
	g.Enabled = true
	g.ExpiresAt = renewalExpiry(o.Expires)
	g.Up, g.Down = p.Up, p.Down
	limits := p.Limits
	if prev.ID != "" && !prev.Suspended && prev.Grant.Limits != nil && limits.QuotaBytes > 0 {
		var e error
		limits.Bonus, e = datedGrants(prev.Grant.Limits.Bonus, limits, q.bonus, time.Now().UTC())
		if e != nil {
			return src, e
		}
	}
	g.Limits = &limits
	src.Grant, src.Binding = g, selfBinding(cur.Catalog, g)
	if src.Binding == "" {
		return src, problem(409, "自助资源不可用")
	}
	src.Suspended = false
	src.ReservedFirst, src.ReservedLast = 0, 0
	if lease.Ports != nil {
		src.ReservedFirst, src.ReservedLast = lease.Ports.First, lease.Ports.Last
	}
	switch o.Kind {
	case "purchase", "online", "renew", "gift", "redeem":
		if q.carryBytes != nil {
			if limits.QuotaBytes > maxPackQuota || *q.carryBytes > maxPackQuota-limits.QuotaBytes {
				return src, problem(422, "延续的独立赠量超出上限")
			}
			src.ExtraBytes = *q.carryBytes
		}
	case "pack", "admin_pack", "checkin", "bonus_expire":
		if q.bonus != nil {
			if limits.Bonus == nil {
				return src, problem(409, "独立流量批次未写入共享额度")
			}
			break
		}
		if prev.ID == "" || q.PackBytes == nil || *q.PackBytes == 0 || q.Quantity == nil || *q.Quantity < 1 ||
			*q.PackBytes > maxPackQuota/uint64(*q.Quantity) || limits.QuotaBytes == 0 {
			return src, problem(409, "加量或回收额度无效")
		}
		delta := *q.PackBytes * uint64(*q.Quantity)
		if o.Kind == "bonus_expire" {
			if delta > src.ExtraBytes {
				return src, problem(409, "到期赠量超过订阅中的已追加量")
			}
			src.ExtraBytes -= delta
		} else {
			if delta > maxPackQuota-limits.QuotaBytes || src.ExtraBytes > maxPackQuota-limits.QuotaBytes-delta {
				return src, problem(422, "本次加量超出允许范围")
			}
			src.ExtraBytes += delta
		}
	}
	return src, nil
}

func selfOrderKey(id string) string { return "self-product-pending/" + identity.Hash(id) }

func selfProductOrder(tx *sql.Tx, p commercePlan, o commerceOrder, q renewalQuote, cur snapshot) (spec.Catalog, error) {
	if p.Self == nil {
		return spec.Catalog{}, problem(422, "不是自助权益套餐")
	}
	if o.Kind != "stop" {
		if e := checkSubscriptionAccess(tx, cur.Catalog, p, o); e != nil {
			return spec.Catalog{}, e
		}
		if e := checkSelfNodes(tx, cur.Catalog, p.Self.Grant); e != nil {
			return spec.Catalog{}, e
		}
	}
	rec, e := selfLoad(tx, o.Account)
	if e != nil {
		return spec.Catalog{}, e
	}
	book, e := loadSelfInventory(tx)
	if e != nil {
		return spec.Catalog{}, e
	}
	lease, e := selfProductLease(cur, book, p, o)
	if e != nil {
		return spec.Catalog{}, e
	}
	src, e := selfProductSource(p, o, q, rec, cur, lease)
	if e != nil {
		return spec.Catalog{}, e
	}
	next, e := selfRebind(tx, cur.Catalog, rec, o.Account, src)
	if e != nil {
		return spec.Catalog{}, e
	}
	book.Pending[o.ID] = lease
	if e = persist.Save(tx, selfInventoryKey, book); e != nil {
		return spec.Catalog{}, e
	}
	if e = persist.Save(tx, selfOrderKey(o.ID), src); e != nil {
		return spec.Catalog{}, e
	}
	return next, nil
}

func selfProductPreflight(tx *sql.Tx, p commercePlan, o commerceOrder, cur snapshot, c spec.Catalog) (spec.Plan, []string, error) {
	bad := func(err error) (spec.Plan, []string, error) { return spec.Plan{}, nil, err }
	if p.Self == nil || o.Account == "" {
		return bad(problem(409, "自助事务归属错误"))
	}
	if e := attachSelfHolds(tx, &cur); e != nil {
		return bad(e)
	}
	actor := "selfservice:admin:" + o.Account
	if e := authorizeRemoval(tx, actor, cur.Catalog, c); e != nil {
		return bad(e)
	}
	if e := checkAccountCatalog(tx, o.Account, cur.Catalog, c); e != nil {
		return bad(e)
	}
	plan, e := planner.Build(c, cur.Plan)
	if e != nil {
		return bad(problem(409, "自助权益无法规划，请核对端口预留和原规则"))
	}
	for _, v := range c.Services {
		if v.Self == nil || v.Self.Source != o.Service || v.Disabled {
			continue
		}
		if e := checkAccountEntries(tx, o.Account, v.ID, plan); e != nil {
			return bad(e)
		}
	}
	nodes, e := required(tx, cur.Plan, plan)
	if e != nil {
		return bad(problem(409, "已有自助规则尚未具备更新条件，请联系管理员"))
	}
	return plan, nodes, nil
}

func selfProductSettle(tx *sql.Tx, p commercePlan, o commerceOrder) error {
	if p.Self == nil || o.State == "pending" {
		return nil
	}
	book, e := loadSelfInventory(tx)
	if e != nil {
		return e
	}
	lease, ok := book.Pending[o.ID]
	if !ok {
		return nil
	}
	if lease.Account != o.Account || lease.Plan != p.ID || lease.Service != o.Service {
		return problem(409, "订单与自助预留不匹配")
	}
	switch o.State {
	case "completed":
		var src selfSource
		if err := persist.Load(tx, selfOrderKey(o.ID), &src); err != nil {
			return err
		}
		if src.ID != lease.Service || src.Plan != lease.Plan {
			return errors.New("自助来源和预留不匹配")
		}
		rec, err := selfLoad(tx, o.Account)
		if err != nil {
			return err
		}
		if rec.Sources == nil {
			rec.Sources = map[string]selfSource{}
		}
		rec.Sources[src.ID] = src
		if err = updateSelfDeadline(tx, o.Account, rec, rec.Grant); err != nil {
			return err
		}
		rec.Version++
		if err = persist.Save(tx, "selfservice/"+o.Account, rec); err != nil {
			return err
		}
		if o.Kind == "stop" {
			delete(book.Active, src.ID)
		} else {
			book.Active[src.ID] = lease
		}
	case "failed", "cancelled":
	default:
		return problem(409, "尚未确定自助权益结算结果")
	}
	delete(book.Pending, o.ID)
	if e = persist.Save(tx, selfInventoryKey, book); e != nil {
		return e
	}
	// This marker is intentionally empty. Idempotency lives with the
	// commerce order and there is no remaining permission to consume.
	return persist.Save(tx, selfOrderKey(o.ID), struct{}{})
}

func selfProductSync(tx *sql.Tx, old, next commercePlan, account, sid string, cur snapshot) (spec.Catalog, error) {
	if old.Self == nil || next.Self == nil || old.ID != next.ID {
		return spec.Catalog{}, problem(422, "不能自动切换固定订阅和自助权益类型")
	}
	book, err := loadSelfInventory(tx)
	if err != nil {
		return spec.Catalog{}, err
	}
	prev, ok := book.Active[sid]
	if !ok || prev.Account != account {
		return spec.Catalog{}, problem(409, "自助权益未生效或已取消")
	}
	o := commerceOrder{ID: "sync-" + identity.Hash(account+"/"+sid+"/"+next.Binding+fmt.Sprint(cur.Revision)), Kind: "sync", Plan: next.ID, Account: account, Service: sid, Expires: prev.Until}
	lease, e := selfProductLease(cur, book, next, o)
	if e != nil {
		return spec.Catalog{}, e
	}
	rec, e := selfLoad(tx, account)
	if e != nil {
		return spec.Catalog{}, e
	}
	src, e := selfProductSource(next, o, renewalQuote{}, rec, cur, lease)
	if e != nil {
		return spec.Catalog{}, e
	}
	return selfRebind(tx, cur.Catalog, rec, account, src)
}

// Rebind only this source. A grant update may remove a permission, but it
// can never clear a customer pause, another product's hold or a policy stop.
func selfRebind(tx *sql.Tx, c spec.Catalog, rec selfRecord, account string, src selfSource) (spec.Catalog, error) {
	c.Services = slices.Clone(c.Services)
	checkTargets := targetGroupCheck(tx, c)
	global, e := loadTargetPolicy(tx)
	if e != nil {
		return c, e
	}
	for i, old := range c.Services {
		if !rec.owns(account, old) || selfSourceID(old) != src.ID {
			continue
		}
		v := &c.Services[i]
		v.Self = selfCloneRule(old)
		if src.Grant.IX != nil {
			v.Self.IX = true
			v.Self.Fronts = slices.Clone(src.Fronts)
		}
		if !src.Grant.AllowProxy {
			v.Self.Proxy = ""
		}
		if src.Suspended {
			selfPause(v, "subscription", true)
			continue
		}
		if !selfRuleAllowed(c, src.Grant, old) || src.ReservedFirst > 0 && (v.Port < src.ReservedFirst || v.Port > src.ReservedLast) {
			selfPause(v, "grant", true)
			continue
		}
		if v.Self.Mode == "custom" {
			policy, e := src.Grant.policy(v.TemplateID)
			if e != nil {
				return c, e
			}
			policy.Protected = slices.Clone(old.Self.Policy.Protected)
			policy.Denied = slices.Clone(global.Targets)
			v.Self.Policy = policy
			if policy.AccessGroup != "" {
				if err := checkTargets(*v); err != nil {
					var denial *fail
					if !errors.As(err, &denial) {
						return c, err
					}
					selfPause(v, "grant", true)
					continue
				}
			}
		}
		independentExpired := selfIndependentExpired(*v)
		for _, why := range []string{"subscription", "expired", "grant", "revoked"} {
			if why == "expired" && independentExpired {
				continue
			}
			if slices.Contains(v.Self.Stops, why) {
				selfPause(v, why, false)
			}
		}
		if independentExpired {
			selfPause(v, "expired", true)
		}
		if e := selfSetLimits(v, src, nil); e != nil {
			return c, e
		}
	}
	if e = refreshSelfRelayTargets(tx, &c, func(v spec.Service) bool {
		return rec.owns(account, v) && selfSourceID(v) == src.ID
	}); e != nil {
		return c, e
	}
	return c, selfSplitRate(&c, account, src)
}

// Integer Mbps ceilings round down. Never silently interpret a zero share
// as unlimited. Every active entry of a paid grant shares the same budget.
func selfSplitRate(c *spec.Catalog, account string, src selfSource) error {
	limits := src.Grant.Limits
	dynamic := limits != nil && limits.TriggerMbps > 0
	if src.Kind != "subscription" && src.Kind != "metered" || src.Grant.Up == 0 && src.Grant.Down == 0 && !dynamic {
		return nil
	}
	total := 0
	for _, v := range c.Services {
		if v.Owner == "selfservice-"+account && selfSourceID(v) == src.ID && !v.Disabled {
			total += len(selfTemplateByID(*c, v.TemplateID).Paths)
		}
	}
	if total == 0 {
		return nil
	}
	if limits != nil && limits.RateMode == "entry" {
		total = 1
	}
	if src.Grant.Up > 0 && src.Grant.Up < total || src.Grant.Down > 0 && src.Grant.Down < total {
		return problem(409, "套餐总速率无法为全部启用入口分配至少 1 Mbit/s，请减少活动规则")
	}
	for i, v := range c.Services {
		if v.Owner == "selfservice-"+account && selfSourceID(v) == src.ID && !v.Disabled {
			up, down := src.Grant.Up/total, src.Grant.Down/total
			if m := selfManagedLimits(v); m != nil {
				up = selfMinLimit(up, m.Up)
				down = selfMinLimit(down, m.Down)
			}
			if dynamic && v.Limits != nil {
				value := *v.Limits
				value.ProductRate = limits.ProductRate
				if limits.RateMode != "entry" {
					value.RateShares = total
				}
				c.Services[i].Limits = &value
			}
			c.Services[i].UpMbps = up
			c.Services[i].DownMbps = down
		}
	}
	return nil
}

func checkSubscriptionAccess(tx *sql.Tx, c spec.Catalog, p commercePlan, o commerceOrder) error {
	g := p.Self.Grant
	g.Limits = &p.Limits
	if slices.Contains([]string{"bonus_expire", "stop"}, o.Kind) {
		return nil
	}
	rec, e := selfLoad(tx, o.Account)
	if e != nil {
		return e
	}
	return checkAccountProduct(tx, o.Account, c, g, rec.Sources[o.Service].ID == "")
}
