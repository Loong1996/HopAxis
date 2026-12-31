package control

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func meteredService(c spec.Catalog, id string) (spec.Service, bool) {
	for _, s := range c.Services {
		if s.ID == id {
			return s, true
		}
	}
	return spec.Service{}, false
}

func meteredEligible(c spec.Catalog, s spec.Service) bool {
	if s.Owner != "" || strings.HasPrefix(s.ID, "cs-") || strings.HasPrefix(s.ID, "ss-") || s.Limits != nil && s.Limits.ExpiresAt != "" {
		return false
	}
	for _, t := range c.Templates {
		if t.ID == s.TemplateID {
			return t.Meter
		}
	}
	return false
}

// Ignore only the controller's stop bit. Bind indirect routing resources too,
// so a catalog edit cannot silently move a billed endpoint to a different user.
func meteredBinding(c spec.Catalog, s spec.Service) string {
	s.Disabled = false
	parts := map[string]any{"service": s}
	used := map[string]bool{}
	for _, t := range c.Templates {
		if t.ID != s.TemplateID {
			continue
		}
		parts["template"] = t
		for _, p := range t.Paths {
			used[p.Entry] = true
			for _, group := range p.HopCandidates {
				for _, hop := range group {
					used[hop] = true
				}
			}
			for _, hop := range p.Hops {
				used[hop] = true
			}
			for _, m := range c.Mappings {
				if m.ID == p.Mapping {
					parts["map/"+m.ID] = m
				}
			}
		}
		if t.Policy != nil {
			for _, node := range t.Policy.Exits {
				used[node] = true
			}
		}
	}
	for _, n := range c.Nodes {
		if used[n.ID] {
			n.Name, n.Location, n.Interfaces = "", nil, nil
			parts["node/"+n.ID] = n
		}
	}
	for _, d := range c.Destinations {
		if d.ID == s.DestinationID {
			parts["dest"] = d
		}
	}
	raw, _ := json.Marshal(parts)
	return identity.Hash(string(raw))
}

// Called by authorizeRemoval on preview AND apply, including rollbacks.
func guardMetered(db persist.DB, old, next spec.Catalog) error {
	list, err := meteredLoad(db)
	if err != nil {
		return err
	}
	for _, g := range list {
		if g.State == "failed" {
			continue
		}
		a, ok := meteredService(old, g.Service)
		b, exists := meteredService(next, g.Service)
		if g.End != "" {
			if ok && a.Owner == "metered-"+g.ID && exists && (b.Owner != a.Owner || b.TemplateID != a.TemplateID) {
				return problem(409, "请先删除已终止的按量线路，不能直接变更归属或模板")
			}
			if exists && b.Owner == "metered-"+g.ID && (!b.Disabled || !ok || a.Owner != b.Owner) {
				return problem(409, "已终止的计费线路不能通过回退重新启用")
			}
			continue
		}
		if !ok || !exists || !reflect.DeepEqual(a, b) || meteredBinding(old, a) != meteredBinding(next, b) {
			return problem(409, "线路 "+g.Service+" 正在按流量计费，请先终止授权并等待停服确认")
		}
	}
	return nil
}

// Only preflight failures are safe to defer. Once a job is inserted any
// failure must roll back the entire transaction, including its ledger writes.
type meteredUnavailable struct{ error }

func (e *meteredUnavailable) Unwrap() error { return e.error }

func (g *meteredGrant) deploy(tx *sql.Tx, cur snapshot, svc spec.Service, opening bool) error {
	next := cur.Catalog
	next.Services = slices.Clone(next.Services)
	for i, v := range next.Services {
		if v.ID == svc.ID {
			next.Services[i] = svc
		}
	}
	if err := guardTargetPolicy(tx, cur.Catalog, next); err != nil {
		return &meteredUnavailable{err}
	}
	plan, err := planner.Build(next, cur.Plan)
	if err != nil {
		return &meteredUnavailable{problem(409, "计费线路无法分配资源，请检查模板和端口池")}
	}
	nodes, err := required(tx, cur.Plan, plan)
	if err != nil {
		if _, ok := err.(*fail); ok {
			return &meteredUnavailable{err}
		}
		return err
	}
	if !svc.Disabled {
		if e := checkAccountCatalog(tx, g.Account, cur.Catalog, next, "metered-"+g.ID); e != nil {
			return &meteredUnavailable{e}
		}
		if e := checkAccountEntries(tx, g.Account, svc.ID, plan); e != nil {
			return &meteredUnavailable{e}
		}
		if err = commerceCheckPath(tx, plan, svc.ID, nodes); err != nil {
			if _, ok := err.(*fail); ok {
				return &meteredUnavailable{err}
			}
			return err
		}
		entries := map[string]string{}
		for _, l := range plan.Listeners {
			if l.ServiceID == svc.ID && l.Role == "entry" && l.Meter {
				entries[l.NodeID] = l.ID
			}
		}
		if len(entries) == 0 || !opening && !reflect.DeepEqual(entries, g.Entries) {
			return &meteredUnavailable{problem(409, "计费入口与授权不符")}
		}
		if opening {
			g.Entries = entries
		}
		ports := meteredEntryPorts(plan, g)
		if len(ports) == 0 || !opening && !reflect.DeepEqual(ports, g.Ports) {
			return &meteredUnavailable{problem(409, "计费入口端口或对外映射与原授权不符")}
		}
		if opening {
			g.Ports = ports
		}
	}
	j := spec.Job{ID: identity.Random(), Status: "pending", Nodes: nodes, Changes: plan.Changes, Actor: "metered:" + g.ID, CreatedAt: time.Now().UTC()}
	row, err := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", j.ID, "{}")
	if err != nil {
		return err
	}
	j.Revision, err = row.LastInsertId()
	if err != nil {
		return err
	}
	d := deployment{Job: j, Previous: cur, Next: snapshot{Revision: j.Revision, Catalog: next, Plan: plan}}
	if opening {
		d.Deadline = j.CreatedAt.Add(5 * time.Minute)
	}
	if err = audit(tx, j.Actor, "apply", j.ID); err != nil {
		return err
	}
	if err = d.advance(tx); err != nil {
		return err
	}
	g.Job = j.ID
	g.State = "starting"
	if opening {
		g.State = "opening"
	} else if svc.Disabled {
		g.State = "stopping"
	}
	return nil
}

type meteredCommand struct {
	ReserveCents int64             `json:"offline_reserve_cents,omitempty"`
	Action       string            `json:"action"`
	ID           string            `json:"id"`
	Account      string            `json:"account"`
	Key          string            `json:"key"`
	Revision     int64             `json:"revision"`
	Service      string            `json:"service"`
	Rate         meteredRate       `json:"rate"`
	Template     string            `json:"template,omitempty"`
	StockVersion string            `json:"stock_version,omitempty"`
	Stock        *int              `json:"stock,omitempty"`
	RuleLimit    *int              `json:"rule_limit,omitempty"`
	Amount       int               `json:"amount,omitempty"`
	Product      *spec.ProductRate `json:"product_rate,omitempty"`
	Double       *bool             `json:"double_total,omitempty"`
}

func meteredChange(tx *sql.Tx, cmd meteredCommand) (string, error) {
	grants, err := meteredLoad(tx)
	if err != nil {
		return "", err
	}
	if cmd.ReserveCents < 0 || cmd.ReserveCents > commerceMaxCents || cmd.Action != "grant" && cmd.ReserveCents != 0 {
		return "", problem(422, "按量离线预留上限无效")
	}
	if cmd.Action != "inventory" && (cmd.Product != nil || cmd.Double != nil) {
		return "", problem(422, "计量和限速策略只能在资源设置中修改")
	}
	if cmd.Action == "inventory" || cmd.Action == "restock" {
		return changeMeteredInventory(tx, cmd, grants)
	}
	if cmd.Action == "stop" {
		for _, g := range grants {
			if g.ID != cmd.ID {
				continue
			}
			if g.Stop {
				return g.ID, nil
			}
			g.Stop = true
			if err = audit(tx, "admin", "metered_stop", g.ID); err != nil {
				return "", err
			}
			return g.ID, persist.Save(tx, meteredKey, grants)
		}
		return "", problem(404, "未找到授权")
	}
	if cmd.Action != "grant" || !commerceKey.MatchString(cmd.Key) || !cmd.Rate.valid() {
		return "", problem(422, "请求标识、单价或倍率无效")
	}
	for _, g := range grants {
		if g.Request == cmd.Key {
			if cmd.Account != g.Account || cmd.Service != g.Service || cmd.Rate != g.Rate || cmd.StockVersion != g.StockVersion || cmd.ReserveCents != g.ReserveCents {
				return "", problem(409, "请求标识已用于其他授权")
			}
			return g.ID, nil
		}
		if g.Service == cmd.Service && g.End == "" && g.State != "failed" {
			return "", problem(409, "线路已有计费授权")
		}
	}
	store, err := loadStorefront(tx)
	if err != nil {
		return "", err
	}
	if store.MeteredClosed {
		return "", problem(409, "按量计费已关闭")
	}
	cur, err := current(tx)
	if err != nil {
		return "", err
	}
	d, err := active(tx)
	if err != nil {
		return "", err
	}
	if cur.Revision != cmd.Revision || d.Job.ID != "" {
		return "", problem(409, "配置已变化或正在下发，请刷新后重试")
	}
	svc, ok := meteredService(cur.Catalog, cmd.Service)
	if !ok || !meteredEligible(cur.Catalog, svc) {
		return "", problem(422, "请选择无归属、无有效期且启用入口计量的普通线路")
	}
	stock, err := meteredInventory(tx, cur.Catalog, grants)
	if err != nil {
		return "", err
	}
	if err = stock.resources[svc.TemplateID].checkGrant(cmd); err != nil {
		return "", err
	}
	wallet, err := meteredBalance(tx, cmd.Account)
	if err != nil {
		return "", err
	}
	if !wallet.enabled || wallet.available("") <= 0 {
		return "", problem(409, "需要已启用且余额为正的用户")
	}
	g := &meteredGrant{ID: identity.Random(), Account: cmd.Account, Name: svc.Name, Service: svc.ID, Rate: cmd.Rate, Start: time.Now().UTC().Format(time.DateOnly), Request: cmd.Key}
	g.Template, g.StockVersion = svc.TemplateID, cmd.StockVersion
	resource := stock.resources[svc.TemplateID]
	g.Product, g.Double = resource.Product, resource.Double
	g.ReserveCents = cmd.ReserveCents
	if _, err = g.credit(g.billingDirection()).start(tx, wallet, &cur.Plan, false); err != nil {
		return "", err
	}
	if resource.Product != nil {
		var limits spec.ServiceLimits
		if svc.Limits != nil {
			limits = *svc.Limits
			if limits.ProductRate != (spec.ProductRate{}) {
				return "", problem(409, "线路已有独立动态策略，请先核对")
			}
		}
		limits.ProductRate = *resource.Product
		if limits.RateMode == "shared" {
			limits.RateShares = max(1, len(selfTemplateByID(cur.Catalog, svc.TemplateID).Paths))
		}
		svc.Limits = &limits
	}
	// A fresh owner creates fresh entry identities, even on the same UTC day.
	svc.Owner = "metered-" + g.ID
	svc.Disabled = false
	g.Binding = meteredBinding(cur.Catalog, svc)
	if err = g.deploy(tx, cur, svc, true); err != nil {
		return "", err
	}
	if err = audit(tx, "admin", "metered_grant", g.ID); err != nil {
		return "", err
	}
	return g.ID, persist.Save(tx, meteredKey, append(grants, g))
}
