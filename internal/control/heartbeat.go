package control

import (
	"database/sql"
	"errors"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A heartbeat only needs the selected interfaces and dynamic relay IDs.
// Cache these projections by committed revision, never hydrated credentials.
// Server.mu serializes this method with commits. Assignment receipt processing
// still reads the active deployment in the same database transaction.
type heartbeatIndex struct {
	revision   int64
	interfaces map[string][]string
	candidates map[string][]spec.Route
}

// A cold start only needs these fields. Skip the listeners, services and
// change history, and never pull billing holds into this read-only index.
type heartbeatProjection struct {
	Catalog struct {
		Nodes []struct {
			ID         string
			Interfaces []string
		}
	}
	Plan struct {
		Routes []struct {
			Entry string
			Exits []spec.ExitBranch
		}
	}
}

func (h *heartbeatIndex) addRoute(entry string, exits []spec.ExitBranch) {
	if len(exits) > 1 {
		h.candidates[entry] = append(h.candidates[entry], spec.Route{Entry: entry, Exits: exits})
	}
}

func (s *Server) heartbeatCatalog(tx *sql.Tx) (*heartbeatIndex, error) {
	var rev int64
	if err := tx.QueryRow("SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&rev); err != nil {
		return nil, err
	}
	if h := s.heartbeat; h != nil && h.revision == rev {
		return h, nil
	}
	h := &heartbeatIndex{revision: rev, interfaces: map[string][]string{}, candidates: map[string][]spec.Route{}}
	// A large deployment pins immutable snapshots until the next exchange
	// after commit. The authoritative revision above must match both the
	// job and its proposed snapshot before any of those fields are visible.
	if d := s.inflight; d != nil && d.Job.Revision == rev && d.Next.Revision == rev {
		for _, n := range d.Next.Catalog.Nodes {
			h.interfaces[n.ID] = n.Interfaces
		}
		for i := range d.Next.Plan.Routes {
			r := &d.Next.Plan.Routes[i]
			h.addRoute(r.Entry, r.Exits)
		}
	} else {
		view, err := read[heartbeatProjection](tx, "SELECT body FROM versions WHERE revision=?", rev)
		if err != nil {
			return nil, err
		}
		for _, n := range view.Catalog.Nodes {
			h.interfaces[n.ID] = n.Interfaces
		}
		for _, r := range view.Plan.Routes {
			h.addRoute(r.Entry, r.Exits)
		}
	}
	s.heartbeat = h
	return h, nil
}

type assignmentHead struct {
	Generation int64
	Operation  string
	Dynamic    bool
}

func summarizeAssignment(a spec.Assignment) assignmentHead {
	return assignmentHead{a.Generation, a.Operation, slices.ContainsFunc(a.Listeners, func(l spec.Listener) bool { return len(l.Alternatives) > 0 })}
}

// The fixed-size receipt header is committed with the full payload. Older
// databases have no header, so the first check lazily indexes those rows.
func heartbeatAssignment(tx *sql.Tx, id string, applied int64) (spec.Assignment, bool, error) {
	var header assignmentHead
	key := "assignment-head/" + id
	err := persist.Load(tx, key, &header)
	if err == nil && applied >= header.Generation {
		return spec.Assignment{Generation: header.Generation, Operation: header.Operation}, header.Dynamic, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return spec.Assignment{}, false, err
	}
	payload, err := read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", id)
	if errors.Is(err, sql.ErrNoRows) {
		return spec.Assignment{}, false, nil
	}
	if err != nil {
		return spec.Assignment{}, false, err
	}
	if fresh := summarizeAssignment(payload); fresh != header {
		if err = persist.Save(tx, key, fresh); err != nil {
			return spec.Assignment{}, false, err
		}
		header = fresh
	}
	return payload, header.Dynamic, nil
}
