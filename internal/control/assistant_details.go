package control

import (
	"context"
	"database/sql"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
)

// Never marshal a catalog object, account row or node status directly.
// Filter the caller's visible set before search, aggregation or pagination.
type mcpRow map[string]any

func mcpPage(q assistant.Detail, items []mcpRow) mcpRow {
	start := min(q.Offset, len(items))
	return mcpRow{"total": len(items), "offset": q.Offset, "items": items[start:min(start+q.Limit, len(items))]}
}
func mcpMatch(q assistant.Detail, id, name string, enabled bool) bool {
	return (q.ID == "" || id == q.ID) && (q.Active == nil || enabled == *q.Active) && (q.Search == "" || strings.Contains(strings.ToLower(id+" "+name), strings.ToLower(q.Search)))
}
func (s *Server) mcpDetails(ctx context.Context, owner string, q assistant.Detail) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	owners, e := s.mcpOwners(tx)
	if e != nil || !slices.Contains(owners[owner].Tools, q.Name) {
		return nil, problem(403, "无权读取此工具")
	}
	now := time.Now().UTC()
	if q.Name == "hopaxis_accounts" || q.Name == "hopaxis_account_stats" || q.Name == "hopaxis_subscriptions" {
		return mcpCustomers(tx, q, now)
	}
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	var customer string
	var visible map[string]bool
	if owner != "admin" {
		users, e := readStaff(tx)
		if e != nil {
			return nil, e
		}
		account := users[owner]
		if account.Profile.Role == "operator" {
			// Only the fields already visible in the operator's dashboard.
			if q.Template != "" || q.Node != "" {
				return nil, problem(403, "未授权关联筛选")
			}
			rows, e := account.services(tx, cur.Catalog, false)
			if e != nil {
				return nil, e
			}
			items := []mcpRow{}
			for _, r := range rows {
				if mcpMatch(q, r.ID, r.Name, !r.Disabled) {
					items = append(items, mcpRow{"id": r.ID, "enabled": !r.Disabled})
				}
			}
			return mcpPage(q, items), nil
		}
		customer = account.Profile.Customer
		if customer != "" {
			if q.Account != "" && q.Account != customer || q.Node != "" || q.Template != "" {
				return nil, problem(403, "仅可查本人规则")
			}
			q.Account = customer
			rec, e := selfLoad(tx, customer)
			if e != nil {
				return nil, e
			}
			visible = map[string]bool{}
			for _, v := range cur.Catalog.Services {
				if selfLiveAllowed(cur.Catalog, rec, customer, v) {
					visible[v.ID] = true
				}
			}
		}
	}
	if q.Name == "hopaxis_usage_rank" {
		return mcpRanking(tx, cur, q, now, visible)
	}
	items := []mcpRow{}
	switch q.Name {
	case "hopaxis_tunnels":
		counts := map[string]int{}
		for _, v := range cur.Catalog.Services {
			counts[v.TemplateID]++
		}
		for _, t := range cur.Catalog.Templates {
			if mcpMatch(q, t.ID, t.Name, true) {
				items = append(items, mcpRow{"id": t.ID, "driver": t.Driver, "protocol": t.Protocol, "paths": len(t.Paths), "meter": t.Meter, "rules": counts[t.ID]})
			}
		}
	case "hopaxis_hosts":
		for _, n := range cur.Catalog.Nodes {
			if q.ID != "" && q.ID != n.ID {
				continue
			}
			st, e := status(tx, n.ID)
			if e != nil {
				return nil, e
			}
			if mcpMatch(q, n.ID, n.Name, st.Online) {
				items = append(items, mcpRow{"id": n.ID, "enrolled": st.Enrolled, "online": st.Online, "error": assistantHasErrors(st), "diverged": st.Diverged})
			}
		}
	case "hopaxis_rules", "hopaxis_checkup":
		listeners, risk := map[string]int{}, map[string]int{}
		nodes := map[string]bool{}
		// Transit sockets can be shared and have no ServiceID. Deduplicate
		// references within each rule, including its alternative routes.
		linked := map[string]map[string]bool{}
		link := func(listener, service string) {
			if service == "" {
				return
			}
			if linked[listener] == nil {
				linked[listener] = map[string]bool{}
			}
			linked[listener][service] = true
		}
		for _, route := range cur.Plan.Routes {
			for _, id := range route.ListenerIDs {
				link(id, route.ServiceID)
			}
		}
		for _, l := range cur.Plan.Listeners {
			if q.Node != "" && q.Node != l.NodeID {
				continue
			}
			link(l.ID, l.ServiceID)
			for id := range linked[l.ID] {
				listeners[id]++
			}
			if q.Name == "hopaxis_checkup" {
				bad, ok := nodes[l.NodeID]
				if !ok {
					st, e := status(tx, l.NodeID)
					if e != nil {
						return nil, e
					}
					bad = !st.Online || assistantHasErrors(st)
					nodes[l.NodeID] = bad
				}
				if bad {
					for id := range linked[l.ID] {
						risk[id]++
					}
				}
			}
		}
		for _, v := range cur.Catalog.Services {
			if visible != nil && !visible[v.ID] || q.Template != "" && q.Template != v.TemplateID || q.Node != "" && listeners[v.ID] == 0 || !mcpMatch(q, v.ID, v.Name, !v.Disabled) {
				continue
			}
			row := mcpRow{"id": v.ID, "enabled": !v.Disabled}
			if customer == "" {
				row["template"] = v.TemplateID
				row["listeners"] = listeners[v.ID]
			}
			if q.Name == "hopaxis_checkup" {
				row["at_risk_listeners"] = risk[v.ID]
				row["unplanned"] = !v.Disabled && listeners[v.ID] == 0
			}
			items = append(items, row)
		}
	default:
		return nil, problem(422, "未知工具")
	}
	page := mcpPage(q, items)
	page["revision"] = cur.Revision
	return page, nil
}

const mcpAccountQuery = "SELECT id,email,enabled,cents FROM commerce_accounts WHERE ?='' OR id=? ORDER BY id"
const mcpSubscriptionQuery = "SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC,account,plan"

func mcpCustomers(tx *sql.Tx, q assistant.Detail, now time.Time) (any, error) {
	items := []mcpRow{}
	active := 0
	if q.Name != "hopaxis_accounts" {
		rows, e := tx.Query(mcpSubscriptionQuery, q.Account, q.Account)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		for rows.Next() {
			var id, plan, service string
			var until int64
			if e = rows.Scan(&id, &plan, &service, &until); e != nil {
				return nil, e
			}
			live := until > now.Unix()
			if live {
				active++
			}
			if q.Name == "hopaxis_subscriptions" && mcpMatch(q, plan, "", live) {
				items = append(items, mcpRow{"account": id, "plan": plan, "rule": service, "expires": until, "active": live})
			}
		}
		if e = rows.Err(); e != nil {
			return nil, e
		}
		if q.Name == "hopaxis_subscriptions" {
			return mcpPage(q, items), nil
		}
	}
	filter := q.Account
	if q.ID != "" {
		filter = q.ID
	}
	rows, e := tx.Query(mcpAccountQuery, filter, filter)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var balance big.Int
	total, enabled := 0, 0
	for rows.Next() {
		var x chatAccount
		if e = rows.Scan(&x.ID, &x.Email, &x.Enabled, &x.Cents); e != nil {
			return nil, e
		}
		if q.Name == "hopaxis_account_stats" {
			total++
			if x.Enabled {
				enabled++
			}
			balance.Add(&balance, big.NewInt(x.Cents))
		} else if (q.Active == nil || *q.Active == x.Enabled) && (strings.EqualFold(x.Email, q.Search) || strings.Contains(strings.ToLower(x.ID), strings.ToLower(q.Search))) {
			items = append(items, mcpRow{"id": x.ID, "enabled": x.Enabled, "cents": strconv.FormatInt(x.Cents, 10)})
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if q.Name == "hopaxis_accounts" {
		return mcpPage(q, items), nil
	}
	return mcpRow{"accounts": total, "enabled": enabled, "disabled": total - enabled, "balance_cents": balance.String(), "active_subscriptions": active}, nil
}

type mcpRankedUsage struct {
	id            string
	rx, tx, total big.Int
	incomplete    bool
}

func mcpRanking(tx *sql.Tx, cur snapshot, q assistant.Detail, now time.Time, visible map[string]bool) (any, error) {
	grants, e := meteredLoad(tx)
	if e != nil {
		return nil, e
	}
	metered := map[string]*meteredGrant{}
	for _, g := range grants {
		if g.End == "" && g.State != "failed" {
			metered["metered-"+g.ID] = g
		}
	}
	accounts := map[string]string{}
	meters := map[string]*meteredGrant{}
	for _, v := range cur.Catalog.Services {
		if visible != nil && !visible[v.ID] {
			continue
		}
		if g := metered[v.Owner]; g != nil && g.Service == v.ID {
			accounts[v.ID] = g.Account
			meters[v.ID] = g
		} else if a, ok := strings.CutPrefix(v.Owner, "portal-"); ok && strings.HasPrefix(v.ID, "cs-") {
			accounts[v.ID] = a
		} else if a, ok := strings.CutPrefix(v.Owner, "selfservice-"); ok && strings.HasPrefix(v.ID, "ss-") {
			accounts[v.ID] = a
		} else {
			accounts[v.ID] = ""
		}
	}
	window := assistant.UsageWindow(now, q.Period)
	rows, e := tx.Query(meteredUsage, window.Start, window.End)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	stats := map[string]*mcpRankedUsage{}
	for rows.Next() {
		var day, node, service, listener string
		var rx, txBytes uint64
		var gap bool
		if e = rows.Scan(&day, &node, &service, &listener, &rx, &txBytes, &gap); e != nil {
			return nil, e
		}
		account, ok := accounts[service]
		if !ok || q.ID != "" && q.ID != service || q.Node != "" && q.Node != node || q.Account != "" && q.Account != account {
			continue
		}
		if g := meters[service]; g != nil && (day < g.Start || g.Entries[node] == "" || g.Entries[node] != listener) {
			continue
		}
		id := service
		if q.Group == "account" {
			id = account
			if id == "" {
				continue
			}
		}
		u := stats[id]
		if u == nil {
			u = &mcpRankedUsage{id: id}
			stats[id] = u
		}
		u.rx.Add(&u.rx, new(big.Int).SetUint64(rx))
		u.tx.Add(&u.tx, new(big.Int).SetUint64(txBytes))
		u.total.Add(&u.rx, &u.tx)
		u.incomplete = u.incomplete || gap
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	ordered := []*mcpRankedUsage{}
	for _, v := range stats {
		ordered = append(ordered, v)
	}
	slices.SortFunc(ordered, func(a, b *mcpRankedUsage) int {
		if n := b.total.Cmp(&a.total); n != 0 {
			return n
		}
		return strings.Compare(a.id, b.id)
	})
	items := []mcpRow{}
	for _, u := range ordered {
		items = append(items, mcpRow{"id": u.id, "rx": u.rx.String(), "tx": u.tx.String(), "bytes": u.total.String(), "incomplete": u.incomplete})
	}
	page := mcpPage(q, items)
	page["from_utc"] = window.Start
	page["through_utc"] = window.End
	page["group"] = q.Group
	return page, nil
}
