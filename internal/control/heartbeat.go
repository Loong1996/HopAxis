package control

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A heartbeat only needs the selected interfaces and dynamic relay IDs.
// Cache these projections by committed revision, never hydrated credentials.
// Server.mu serializes this method with commits. Assignment receipt processing
// still reads the active deployment in the same database transaction.
type heartbeatIndex struct {
	flows      map[string]*flowListener
	nativeDown map[string]map[string]time.Time
	entries    map[string]bool
	groups     map[string][]entryTarget
	revision   int64
	interfaces map[string][]string
	candidates map[string][]spec.Route
	billing    map[string]bool
}

// A cold start only needs these fields. Skip listener payloads and
// change history, and never pull billing holds into this read-only index.
type heartbeatProjection struct {
	Catalog struct {
		Templates []struct {
			ID         string
			EntryGroup string `json:"entry_group"`
			Paths      []struct{ Entry, Mapping string }
		}
		Services []struct {
			TemplateID string `json:"template_id"`
			ID, Owner  string
		}
		Nodes []struct {
			ID         string
			Interfaces []string
		}
	}
	Plan struct {
		Listeners []flowListener
		Routes    []struct {
			RelayPaths  []spec.RelayBranch `json:"relay_paths,omitempty"`
			ListenerIDs []string           `json:"listener_ids"`
			ServiceID   string             `json:"service_id"`
			Entry       string
			Exits       []spec.ExitBranch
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
	h := &heartbeatIndex{revision: rev, interfaces: map[string][]string{}, candidates: map[string][]spec.Route{}, billing: map[string]bool{}}
	h.entries = map[string]bool{}
	owned := map[string]bool{}
	// A large deployment pins immutable snapshots until the next exchange
	// after commit. The authoritative revision above must match both the
	// job and its proposed snapshot before any of those fields are visible.
	if d := s.inflight; d != nil && d.Job.Revision == rev && d.Next.Revision == rev {
		h.indexFlowPlan(d.Next.Plan)
		h.groups = entryTopology(d.Next)
		for _, n := range d.Next.Catalog.Nodes {
			h.interfaces[n.ID] = n.Interfaces
		}
		for _, service := range d.Next.Catalog.Services {
			owned[service.ID] = service.Owner != ""
		}
		for i := range d.Next.Plan.Routes {
			r := &d.Next.Plan.Routes[i]
			h.addRoute(r.Entry, r.Exits)
			h.entries[r.Entry] = true
			if owned[r.ServiceID] {
				h.billing[r.Entry] = true
			}
		}
	} else {
		view, err := read[heartbeatProjection](tx, "SELECT body FROM versions WHERE revision=?", rev)
		if err != nil {
			return nil, err
		}
		for _, n := range view.Catalog.Nodes {
			h.interfaces[n.ID] = n.Interfaces
		}
		idx := map[string]map[string]entryTarget{}
		for _, t := range view.Catalog.Templates {
			if t.EntryGroup == "" && len(t.Paths) < 2 {
				continue
			}
			idx[t.ID] = map[string]entryTarget{}
			for _, p := range t.Paths {
				idx[t.ID][p.Entry] = entryTarget{Group: t.EntryGroup, Capacity: p.Mapping == ""}
			}
		}
		refs := map[string]string{}
		for _, service := range view.Catalog.Services {
			if idx[service.TemplateID] != nil {
				refs[service.ID] = service.TemplateID
			}
			owned[service.ID] = service.Owner != ""
		}
		h.flows = make(map[string]*flowListener, len(view.Plan.Listeners))
		for i := range view.Plan.Listeners {
			v := &view.Plan.Listeners[i]
			h.flows[v.ID] = v
		}
		h.groups = map[string][]entryTarget{}
		for _, r := range view.Plan.Routes {
			h.indexFlowRoute(r.ListenerIDs, r.Exits, r.RelayPaths)
			if row, ok := idx[refs[r.ServiceID]][r.Entry]; ok && len(r.ListenerIDs) > 0 {
				row.Listener = r.ListenerIDs[0]
				h.groups[r.Entry] = append(h.groups[r.Entry], row)
			}
			h.addRoute(r.Entry, r.Exits)
			h.entries[r.Entry] = true
			if owned[r.ServiceID] {
				h.billing[r.Entry] = true
			}
		}
	}
	s.heartbeat = h
	return h, nil
}

type assignmentHead struct {
	AccessNames string `json:"access_names,omitempty"`
	Generation  int64
	Operation   string
	Dynamic     bool
}

func summarizeAssignment(a spec.Assignment) assignmentHead {
	return assignmentHead{AccessNames: strings.Join(access.Domains(a.AccessGroups), ","), Generation: a.Generation, Operation: a.Operation, Dynamic: slices.ContainsFunc(a.Listeners, func(l spec.Listener) bool {
		return l.Native != nil && len(l.Native.Branches) > 1 || len(l.Alternatives) > 0 || len(l.FXPAlternates) > 0 || l.Stream != nil && len(l.Stream.Branches) > 1
	})}
}

// The compact receipt header is committed with the full payload. Older
// databases have no header, so the first check lazily indexes those rows.
func heartbeatAssignment(tx *sql.Tx, id string, applied int64) (spec.Assignment, bool, error) {
	var header assignmentHead
	key := "assignment-head/" + id
	err := persist.Load(tx, key, &header)
	if err == nil && applied >= header.Generation {
		return spec.Assignment{AccessNames: header.AccessNames, Generation: header.Generation, Operation: header.Operation}, header.Dynamic, nil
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

// Each authenticated sender can withdraw only its own current transit
// listeners. The committed graph provides the recipient-specific allowlist.
// The cache is rebuilt on every catalog change and expires missed reports.
func (h *heartbeatIndex) nativeHealth(st spec.NodeStatus, now time.Time) []string {
	delete(h.nativeDown, st.ID)
	for _, v := range st.Exits {
		if v.State != spec.NativeTCPDown {
			continue
		}
		l := h.flowOwner(st.ID, v.ListenerID, "tcp")
		if l == nil || l.Role != "transit" {
			continue
		}
		if h.nativeDown == nil {
			h.nativeDown = map[string]map[string]time.Time{}
		}
		if h.nativeDown[st.ID] == nil {
			h.nativeDown[st.ID] = map[string]time.Time{}
		}
		h.nativeDown[st.ID][v.ListenerID] = now.Add(30 * time.Second)
	}
	if len(h.nativeDown) == 0 {
		return nil
	}
	var ids []string
	for _, r := range h.candidates[st.ID] {
		for _, br := range r.Exits {
			if now.Before(h.nativeDown[br.NodeID][br.ListenerID]) {
				ids = append(ids, br.ListenerID)
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}
