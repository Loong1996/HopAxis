package control

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The console can reuse its previous catalog while receiving fresh decisions.
// Never send these private group/node identifiers to a customer.
func readEntryVisibility(db persist.DB) (*spec.EntryVisibility, error) {
	cfg, e := entryControl(db)
	if e != nil {
		return nil, e
	}
	dispatch, e := entryBlocked(db, time.Now())
	if e != nil {
		return nil, e
	}
	var v spec.EntryVisibility
	for group, state := range cfg {
		if state.Stop {
			v.Groups = append(v.Groups, group)
		}
	}
	for id, rule := range dispatch {
		if !rule.Excluded {
			continue
		}
		v.Exits = append(v.Exits, id)
		if rule.IncludeEntries {
			v.Entries = append(v.Entries, id)
		}
	}
	// A resumed entry is not publishable until the Node has actually
	// acknowledged removal. One indexed scan also covers a disabled quota,
	// where loadDispatch returns no active report but a hold still exists.
	if e = entryPending(db, &v); e != nil {
		return nil, e
	}
	if len(v.Groups)+len(v.Exits)+len(v.Applied) == 0 {
		return nil, nil
	}
	slices.Sort(v.Groups)
	slices.Sort(v.Exits)
	slices.Sort(v.Entries)
	slices.Sort(v.Applied)
	v.Applied = slices.Compact(v.Applied)
	return &v, nil
}
func entryPending(db persist.DB, v *spec.EntryVisibility) error {
	rows, e := db.Query("SELECT v FROM kv WHERE k >= ? AND k < ?", entryState, "entry-receipt0")
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return e
		}
		var ack entryReceipt
		if e = json.Unmarshal(b, &ack); e != nil {
			return e
		}
		v.Applied = append(v.Applied, ack.Stop...)
		v.Applied = append(v.Applied, ack.Quota...)
	}
	return rows.Err()
}
func hasEntryItem(set []string, id string) bool {
	_, ok := slices.BinarySearch(set, id)
	return ok
}
func publishedRoutes(db persist.DB, cur snapshot) ([]spec.Route, error) {
	routes, _, e := publishedRoutesWithHolds(db, cur)
	return routes, e
}
func publishedRoutesWithHolds(db persist.DB, cur snapshot) ([]spec.Route, map[string][]string, error) {
	decision, e := readEntryVisibility(db)
	if e != nil {
		return nil, nil, e
	}
	if decision == nil {
		return cur.Plan.Routes, nil, nil
	}
	byID := map[string]string{}
	affected := map[string][]string{}
	add := func(id, reason string) {
		if !slices.Contains(affected[id], reason) {
			affected[id] = append(affected[id], reason)
		}
	}
	for _, t := range cur.Catalog.Templates {
		byID[t.ID] = t.EntryGroup
	}
	for _, s := range cur.Catalog.Services {
		if hasEntryItem(decision.Groups, byID[s.TemplateID]) {
			add(s.ID, "group")
		}
	}
	blocked := map[string]bool{}
	for node, targets := range entryTopology(cur) {
		if hasEntryItem(decision.Entries, node) {
			for _, target := range targets {
				if target.Capacity {
					blocked[target.Listener] = true
				}
			}
		}
	}
	routes := make([]spec.Route, 0, len(cur.Plan.Routes))
	for _, r := range cur.Plan.Routes {
		stop := slices.Contains(affected[r.ServiceID], "group")
		if len(r.ListenerIDs) > 0 {
			id := r.ListenerIDs[0]
			if blocked[id] {
				add(r.ServiceID, "entry_quota")
				stop = true
			}
			if !stop && hasEntryItem(decision.Applied, id) {
				add(r.ServiceID, "entry_pending")
				stop = true
			}
		}
		if len(r.Exits) > 1 && !slices.ContainsFunc(r.Exits, func(b spec.ExitBranch) bool {
			return !hasEntryItem(decision.Exits, b.NodeID) && (b.ExpiresAt == 0 || b.ExpiresAt > time.Now().Unix())
		}) {
			stop = true
			add(r.ServiceID, "exit_quota")
		}
		if !stop {
			routes = append(routes, r)
		}
	}
	return routes, affected, nil
}
