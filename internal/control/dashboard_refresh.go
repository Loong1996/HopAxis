package control

import (
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The default /state contract and all non-admin projections remain complete.
// Only the interactive console opts in to reuse a previous response. Neither
// the cursor nor the refresh hint grants access. Every poll is authenticated.
const dashboardProtocol = "pulse-v1"

type dashboardCursor struct {
	Token string `json:"token"`
	Mode  string `json:"mode"` // full, unchanged or today (replace the whole UTC day)
	Day   string `json:"day"`
}
type dashboardResponse struct {
	ProtocolAlerts map[string]map[string]string `json:"flow_protocol_issues,omitempty"`
	spec.State
	Refresh dashboardCursor   `json:"refresh"`
	Alerts  map[string]string `json:"flow_issues,omitempty"`
}

// Protected by Server.mu, like version commits and usage batch acceptance.
// Never cache the plan, cookie, usage rows, jobs, node status or credentials.
type dashboardIndex struct {
	revision               int64
	day, generation, usage string
	nodes                  []spec.Node
	bindings               map[string]string
}

func (d *dashboardIndex) changed(rows []spec.Usage) {
	if d.generation == "" || len(rows) == 0 {
		return
	}
	for _, row := range rows {
		if row.Day != d.day {
			// A delayed outbox can correct any older bucket. A full refresh
			// also handles forward clock changes and early future samples.
			*d = dashboardIndex{}
			return
		}
	}
	d.usage = identity.Random()
}

func (d *dashboardIndex) init(cur snapshot, day string) {
	d.day, d.revision = day, cur.Revision
	d.generation, d.usage = identity.Random(), identity.Random()
	d.bindings = make(map[string]string, len(cur.Plan.Listeners))
	for _, l := range cur.Plan.Listeners {
		d.bindings[l.ID] = l.NodeID
	}
	d.nodes = make([]spec.Node, len(cur.Catalog.Nodes))
	for i, n := range cur.Catalog.Nodes {
		d.nodes[i] = spec.Node{ID: n.ID, PrimaryIPv4: n.PrimaryIPv4, PrimaryIPv6: n.PrimaryIPv6}
	}
}

func (s *Server) dashboardState(controller, session, known string) (dashboardResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out dashboardResponse
	var rev int64
	if err := s.db.QueryRow("SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&rev); err != nil {
		return out, err
	}
	now := time.Now().UTC()
	day := now.Format(time.DateOnly)
	index := &s.dashboard
	valid := index.generation != "" && index.revision == rev && index.day == day
	origin, last, _ := strings.Cut(known, ".")
	binding := func() string { return identity.Hash("dashboard/v1/" + index.generation + "/" + session) }
	var cur snapshot
	var read stateRead
	mode := "full"
	if valid && last != "" && identity.Matches(origin, binding()) {
		cur.Revision = rev
		cur.Catalog.Nodes = index.nodes
		read.reuseCatalog = true
		if identity.Matches(last, index.usage) {
			mode = "unchanged"
			read.skipUsage = true
		} else {
			mode = "today"
			read.day = day
		}
	} else {
		var err error
		cur, err = current(s.db)
		if err != nil {
			return out, err
		}
		if !valid || cur.Revision != rev {
			index.init(cur, day)
		}
	}
	var err error
	out.State, err = s.readState(controller, true, cur, read)
	if err != nil {
		return dashboardResponse{}, err
	}
	for _, st := range out.Nodes {
		if n := s.flows.nodes[st.ID]; n != nil && st.Online && !st.Diverged {
			for k, v := range n.issues {
				listener := k[:len(k)-4]
				if index.bindings[listener] == st.ID {
					if out.Alerts == nil {
						out.Alerts = map[string]string{}
					}
					if out.ProtocolAlerts == nil {
						out.ProtocolAlerts = map[string]map[string]string{}
					}
					if out.ProtocolAlerts[listener] == nil {
						out.ProtocolAlerts[listener] = map[string]string{}
					}
					proto := k[len(k)-3:]
					out.ProtocolAlerts[listener][proto] = v
					// Keep the old single-value projection deterministic.
					if proto == "tcp" || out.Alerts[listener] == "" {
						out.Alerts[listener] = v
					}
				}
			}
		}
	}
	out.Refresh = dashboardCursor{Token: binding() + "." + index.usage, Mode: mode, Day: day}
	return out, nil
}

func (s *Server) stateForHTTP(r *http.Request, p principal, controller string) (any, error) {
	if p.staff != nil {
		return s.staffState(p.staff)
	}
	if p.scope == "admin" && p.actor == "admin" && r.Header.Get("Authorization") == "" {
		opt := r.Header.Get("X-HopAxis-State")
		if proto, cursor, _ := strings.Cut(opt, " "); proto == dashboardProtocol && len(cursor) <= 128 {
			if c, err := r.Cookie(cookieName); err == nil {
				v, err := s.dashboardState(controller, c.Value, cursor)
				// A first-run console has no data worth caching. Omitting the
				// token keeps its empty response identical to the public contract.
				if err == nil && v.Refresh.Mode == "full" && len(v.Nodes) == 0 && len(v.Usage) == 0 && len(v.History) <= 1 && len(v.Catalog.Services) == 0 {
					return v.State, nil
				}
				return v, err
			}
		}
	}
	return s.state(controller, p.scope == "admin")
}
