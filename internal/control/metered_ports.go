package control

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Each route's first listener is the entry. Match the exact identity assigned
// to this grant, including on a database upgraded while service was paused.
func meteredEntryPorts(p spec.Plan, g *meteredGrant) map[string]spec.EntryPort {
	ports := make(map[string]spec.EntryPort, len(g.Entries))
	for _, r := range p.Routes {
		if r.ServiceID != g.Service {
			continue
		}
		if len(r.ListenerIDs) == 0 || r.ListenerIDs[0] != g.Entries[r.Entry] || r.Port < 1 || r.Endpoint == "" {
			return nil
		}
		ports[r.Entry] = spec.EntryPort{Port: r.Port, Endpoint: r.Endpoint}
	}
	if len(ports) != len(g.Entries) {
		return nil
	}
	return ports
}

// Billing is authoritative even when grant termination changes only the KV
// ledger, with no new catalog revision. All planning paths use current(db),
// including rollback previews, self-service, purchases and staff operations.
// No lookup here calls current recursively.
func attachMeteredHolds(db persist.DB, cur *snapshot) error {
	var owners map[string]string
	for _, s := range cur.Catalog.Services {
		if strings.HasPrefix(s.Owner, "metered-") {
			if owners == nil {
				owners = make(map[string]string)
			}
			owners[s.ID] = s.Owner
		}
	}
	if len(owners) == 0 {
		return nil
	}
	grants, err := meteredLoad(db)
	if err != nil {
		return err
	}
	for _, g := range grants {
		if g.End != "" || g.State == "failed" || owners[g.Service] != "metered-"+g.ID {
			continue
		}
		if cur.Plan.EntryHolds == nil {
			cur.Plan.EntryHolds = make(map[string]spec.EntryHold)
		}
		ports := g.Ports
		if len(ports) == 0 {
			ports = meteredEntryPorts(cur.Plan, g)
		}
		cur.Plan.EntryHolds[g.Service] = spec.EntryHold{Owner: owners[g.Service], Ports: ports}
	}
	return nil
}

// Before workers or HTTP requests run, backfill old grants once from the most
// recent committed version containing their original entry listeners. No
// inference from the current free pool: a missing history stays fail-closed.
func recoverMeteredPorts(db *persist.Store) error {
	grants, err := meteredLoad(db)
	if err != nil {
		return err
	}
	var pending []*meteredGrant
	for _, g := range grants {
		if g.End == "" && g.State != "failed" && len(g.Ports) == 0 {
			pending = append(pending, g)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	cur, err := current(db)
	if err != nil {
		return err
	}
	changed := false
	for revision := cur.Revision; revision > 0 && len(pending) > 0; revision-- {
		if revision != cur.Revision {
			cur, err = read[snapshot](db, "SELECT body FROM versions WHERE revision=?", revision)
			if errors.Is(err, sql.ErrNoRows) {
				continue // rolled back job
			}
			if err != nil {
				return err
			}
		}
		left := pending[:0]
		for _, g := range pending {
			v, exists := meteredService(cur.Catalog, g.Service)
			if !exists || v.Owner != "metered-"+g.ID {
				continue // before this grant
			}
			if v.Disabled {
				left = append(left, g)
			} else if ports := meteredEntryPorts(cur.Plan, g); len(ports) > 0 {
				g.Ports = ports
				changed = true
			}
		}
		pending = left
	}
	if changed {
		return persist.Save(db, meteredKey, grants)
	}
	return nil
}
