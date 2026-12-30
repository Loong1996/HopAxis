package control

import (
	"database/sql"
	"errors"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// This view is deliberately smaller than the portal's rule detail. A member
// may reference a tunnel or group without ever learning its underlying hosts,
// destinations, protected addresses or even the membership count.
type ticketReference struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Alias   string `json:"alias"`
	service string
}

func ticketReferences(tx *sql.Tx, account string) ([]ticketReference, error) {
	result := []ticketReference{}
	enabled, e := tgEnabled(tx, account)
	if e != nil || !enabled {
		return result, e
	}
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	visible, e := publishedRoutes(tx, cur)
	if e != nil {
		return nil, e
	}
	ports := map[string][]int{}
	for _, r := range visible {
		_, raw, err := net.SplitHostPort(r.Endpoint)
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(raw)
		if err == nil && port > 0 && port < 65536 && !slices.Contains(ports[r.ServiceID], port) {
			ports[r.ServiceID] = append(ports[r.ServiceID], port)
		}
	}
	services := map[string]spec.Service{}
	for _, v := range cur.Catalog.Services {
		services[v.ID] = v
	}
	seen := map[string]bool{}
	add := func(kind, key, alias, sid string) {
		id := identity.Hash("customer-ticket/v1/" + account + "/" + kind + "/" + key)
		if seen[id] || strings.TrimSpace(alias) == "" {
			return
		}
		seen[id] = true
		result = append(result, ticketReference{ID: id, Kind: kind, Alias: alias, service: sid})
	}
	rules := map[string]bool{}
	route := func(v spec.Service, name, alias string) {
		if name == "" {
			return
		}
		rules[v.ID] = true
		add("rule", v.ID, name, v.ID)
		for _, n := range ports[v.ID] {
			port := strconv.Itoa(n)
			add("port", v.ID+"/"+port, name+" · "+port, v.ID)
		}
		tpl := selfTemplateByID(cur.Catalog, v.TemplateID)
		if alias == "" {
			alias = name
		}
		if tpl.ID != "" {
			add("route", v.ID+"/"+tpl.ID, alias, v.ID)
			if tpl.WireGuard != "" || tpl.Transport != nil || tpl.Policy != nil || tpl.ExternalProfile != "" || slices.ContainsFunc(tpl.Paths, func(p spec.Path) bool { return len(p.Hops) > 0 || len(p.HopCandidates) > 0 }) {
				add("tunnel", v.ID+"/"+tpl.ID, alias, v.ID)
			}
			if tpl.EntryGroup != "" || tpl.ExitGroup != "" || len(v.Groups) > 0 {
				add("group", v.ID+"/"+tpl.ID, alias, v.ID)
			}
		}
	}
	subs, e := commerceRows(tx, "SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", account, account)
	if e != nil {
		return nil, e
	}
	rec, e := selfLoad(tx, account)
	if e != nil {
		return nil, e
	}
	now := time.Now().Unix()
	for _, sub := range subs {
		if sub["expires"].(int64) <= now {
			continue
		}
		sid, id := sub["service"].(string), sub["plan"].(string)
		p, err := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if p.Self != nil {
			src := rec.source(sid)
			if src.ID != sid || src.Plan != id || !src.usable(cur.Catalog) {
				continue
			}
			add("subscription", sid, p.Name, "")
			continue
		}
		v := services[sid]
		if v.Owner != "portal-"+account || v.ID == "" {
			continue
		}
		add("subscription", sid, p.Name, sid)
		route(v, p.Name, p.Name)
	}
	for _, v := range cur.Catalog.Services {
		if !rec.owns(account, v) {
			continue
		}
		src := rec.source(selfSourceID(v))
		if !src.usable(cur.Catalog) || !selfRuleAllowed(cur.Catalog, src.Grant, v) {
			continue
		}
		alias := ""
		for _, opt := range src.Grant.Templates {
			if opt.ID == v.TemplateID {
				alias = opt.Label
				break
			}
		}
		if alias == "" {
			continue
		}
		route(v, v.Name, alias+" · "+v.Name)
		if src.Kind == "metered" {
			add("metered", src.ID, src.Label, v.ID)
		}
	}
	for _, g := range rec.Groups {
		if slices.ContainsFunc(g.Rules, func(id string) bool { return rules[id] }) {
			add("group", "account/"+g.ID, g.Name, "")
		}
	}
	metered, e := meteredLoad(tx)
	if e != nil {
		return nil, e
	}
	for _, m := range metered {
		if m.Account != account || m.Stop || m.End != "" || m.State == "failed" {
			continue
		}
		v := services[m.Service]
		if v.ID == "" || meteredBinding(cur.Catalog, v) != m.Binding {
			continue
		}
		add("metered", m.ID, m.Name, v.ID)
		route(v, m.Name, m.Name)
	}
	for _, id := range slices.Sorted(maps.Keys(rec.Sources)) {
		src := rec.Sources[id]
		if !src.usable(cur.Catalog) {
			continue
		}
		if src.Kind == "metered" {
			add("metered", id, src.Label, "")
		}
		if src.ReservedFirst > 0 && src.ReservedLast >= src.ReservedFirst {
			first, last := strconv.Itoa(src.ReservedFirst), strconv.Itoa(src.ReservedLast)
			add("port", "range/"+id+"/"+first+"/"+last, src.Label+" · "+first+"–"+last, "")
		}
	}
	return result, nil
}

func resourceTest(tx *sql.Tx, account, id, sid string) (string, error) {
	return ticketDiagnosisService(tx, account, id, sid)
}
func ticketResourceView(tx *sql.Tx, account string, c ticketCommand) (any, error) {
	if account == "admin" {
		return nil, problem(403, "仅客户可选择本人的资源")
	}
	refs, e := ticketReferences(tx, account)
	if e != nil {
		return nil, e
	}
	result := map[string]any{"account": account, "items": refs}
	if c.Service == "" && c.Diagnosis == "" {
		return result, nil
	}
	for _, v := range refs {
		if v.Kind != "rule" || !strings.HasPrefix(c.Service, "ss-") || v.service != c.Service {
			continue
		}
		result["selected"] = v.ID
		if c.Diagnosis != "" {
			summary, e := resourceTest(tx, account, c.Diagnosis, v.service)
			if e != nil {
				return nil, e
			}
			result["summary"] = summary
		}
		return result, nil
	}
	return nil, problem(404, "当前资源已移除或授权已变更")
}
func authorizedTicketRef(tx *sql.Tx, account, ref, diagnosis string, strict bool) (any, error) {
	if ref == "" && diagnosis == "" {
		return nil, nil
	}
	if commerceKey.MatchString(ref) {
		items, e := ticketReferences(tx, account)
		if e != nil {
			return nil, e
		}
		for _, item := range items {
			if item.ID != ref {
				continue
			}
			out := map[string]any{"kind": item.Kind, "alias": item.Alias}
			if diagnosis != "" {
				if item.Kind != "rule" {
					return nil, problem(422, "请选择发起自测的规则")
				}
				summary, e := resourceTest(tx, account, diagnosis, item.service)
				if e != nil {
					if strict {
						return nil, e
					}
					out["diagnosis_expired"] = true
				} else {
					out["summary"] = summary
				}
			}
			return out, nil
		}
	}
	if strict {
		return nil, problem(404, "当前资源已移除或授权已变更")
	}
	return map[string]any{"revoked": true}, nil
}
