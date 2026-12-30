package control

import (
	"database/sql"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type accountDisplay struct {
	Account string       `json:"account"`
	Version int64        `json:"version"`
	At      int64        `json:"at"`
	Plan    logicalBytes `json:"plan"`
	Metered logicalBytes `json:"metered"`
	Start   string       `json:"start,omitempty"`
}

type displayCut struct {
	Version       int64
	Plan, Metered selfBaseline
}

// Read raw payload bytes at the immutable entry tuple. A port, mutable
// template, or the current occupant of a reused service alone cannot bind
// history to a user. Never write to quota, settlement or usage records.
func accountDisplayRead(tx *sql.Tx, id string, now time.Time, reset *int64) (accountDisplay, error) {
	view := accountDisplay{Account: id}
	key := "account-display/v1/" + id
	var cut displayCut
	if e := tgLoad(tx, key, &cut); e != nil {
		return view, e
	}
	if reset != nil && *reset != cut.Version {
		return view, problem(409, "账户统计已重置，请刷新")
	}
	var enabled bool
	var sponsor sql.NullString
	if e := tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", id).Scan(&enabled, &sponsor); e != nil {
		return view, problem(404, "未找到账户")
	}
	rules, e := accountLimitRules(tx)
	if e != nil {
		return view, e
	}
	if r := rules[id]; r.Enabled && r.DisplayCycle != "" {
		view.Start, _ = (dispatchRule{Cycle: r.DisplayCycle, ResetDay: r.ResetDay}).window(now)
	}
	rec, e := selfLoad(tx, id)
	if e != nil {
		return view, e
	}
	grants, e := meteredLoad(tx)
	if e != nil {
		return view, e
	}
	seats, e := selfBillingBook(tx)
	if e != nil {
		return view, e
	}
	cur, e := current(tx)
	if e != nil {
		return view, e
	}
	today := now.UTC().Format(time.DateOnly)
	links, _, e := logicalLinks(tx, cur, today)
	if e != nil {
		return view, e
	}
	owners := map[string]bool{}
	for _, g := range grants {
		if g.Account == id && g.State != "failed" {
			for node, l := range g.Entries {
				if link := links[l]; link.Service == g.Service && link.Node == node && link.Owner == "metered-"+g.ID {
					owners[l] = true
				}
			}
		}
	}
	for _, seat := range seats.Seats {
		if seat.Account != id {
			continue
		}
		for l, entry := range seat.Entries {
			if link := links[l]; link.Service == entry.Service && link.Node == entry.Node && link.Owner == "selfservice-"+id {
				owners[l] = true
			}
		}
	}
	subs, e := commerceRows(tx, "SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", id, id)
	if e != nil {
		return view, e
	}
	fixed := map[string]bool{}
	for _, s := range subs {
		if s["account"] == id {
			fixed[s["service"].(string)] = true
		}
	}
	for l, link := range links {
		if owners[l] {
			continue
		}
		src, known := rec.History[link.Service]
		if link.Owner == "portal-"+id && fixed[link.Service] || link.Owner == "selfservice-"+id && (known || rec.Owned[link.Service]) && !strings.HasPrefix(src, "sm-") {
			owners[l] = false
		}
	}
	first := max("0001-01-01", min(max(view.Start, cut.Plan.Day), cut.Metered.Day))
	if reset != nil {
		first = today
	}
	rows, e := tx.Query(meteredUsage, first, today)
	if e != nil {
		return view, e
	}
	defer rows.Close()
	for rows.Next() {
		var u spec.Usage
		if e = rows.Scan(&u.Day, &u.NodeID, &u.ServiceID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); e != nil {
			return view, e
		}
		paid, ok := owners[u.ListenerID]
		link := links[u.ListenerID]
		if !ok || link.Service != u.ServiceID || link.Node != u.NodeID {
			continue
		}
		if paid {
			view.Metered.add(u.RX, u.TX, u.Incomplete)
		} else if u.Day >= max(cut.Plan.Day, view.Start) {
			view.Plan.add(u.RX, u.TX, u.Incomplete)
		}
	}
	if e = rows.Err(); e != nil {
		return view, e
	}
	if reset != nil {
		cut.Version++
		cut.Plan = selfBaseline{Day: today, At: now.Unix(), RX: view.Plan.RX, TX: view.Plan.TX}
		cut.Metered = selfBaseline{Day: today, At: now.Unix(), RX: view.Metered.RX, TX: view.Metered.TX}
		if e = persist.Save(tx, key, cut); e != nil {
			return view, e
		}
		if e = audit(tx, "admin", "account_display_reset", id); e != nil {
			return view, e
		}
	}
	subtract := func(x logicalBytes, b selfBaseline) logicalBytes {
		var result logicalBytes
		result.add(x.RX-min(x.RX, b.RX), x.TX-min(x.TX, b.TX), x.Missing || x.RX < b.RX || x.TX < b.TX)
		return result
	}
	if cut.Plan.Day >= view.Start {
		view.Plan = subtract(view.Plan, cut.Plan)
	}
	view.Metered = subtract(view.Metered, cut.Metered)
	view.At, view.Version = cut.Plan.At, cut.Version
	return view, nil
}
func (s *Server) accountDisplayRoutes(mux *http.ServeMux) {
	handle := func(r *http.Request, admin bool) (any, error) {
		id := r.URL.Query().Get("account")
		var reset *int64
		if r.Method == http.MethodPost {
			var req struct {
				Account string `json:"account"`
				Version *int64 `json:"version"`
			}
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			if !admin || req.Version == nil {
				return nil, problem(400, "请核对展示版本")
			}
			id, reset = req.Account, req.Version
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var out accountDisplay
		err := s.db.Update(func(tx *sql.Tx) error {
			if !admin {
				uid, e := commercePrincipal(tx, r)
				if e != nil {
					return e
				}
				if uid != id {
					return problem(401, "账户已切换，请刷新")
				}
			}
			var e error
			out, e = accountDisplayRead(tx, id, time.Now().UTC(), reset)
			return e
		})
		return out, err
	}
	for _, route := range []string{"GET /account-limits/usage", "POST /account-limits/usage"} {
		s.adminRoute(mux, route, func(r *http.Request) (any, error) { return handle(r, true) })
	}
	mux.HandleFunc("GET /api/v2/portal/account-limits/usage", func(w http.ResponseWriter, r *http.Request) { v, e := handle(r, false); write(w, v, e) })
}
