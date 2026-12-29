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

func (s *Server) heartbeatCatalog(tx *sql.Tx) (*heartbeatIndex, error) {
	var rev int64
	if err := tx.QueryRow("SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&rev); err != nil {
		return nil, err
	}
	if h := s.heartbeat; h != nil && h.revision == rev {
		return h, nil
	}
	snapshot, err := current(tx)
	if err != nil {
		return nil, err
	}
	h := &heartbeatIndex{revision: rev, interfaces: map[string][]string{}, candidates: map[string][]spec.Route{}}
	for _, n := range snapshot.Catalog.Nodes {
		h.interfaces[n.ID] = n.Interfaces
	}
	for _, r := range snapshot.Plan.Routes {
		if len(r.Exits) > 1 {
			h.candidates[r.Entry] = append(h.candidates[r.Entry], spec.Route{Entry: r.Entry, Exits: r.Exits})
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
