package control

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /route-health", s.routeHealth)
		s.adminRoute(m, "POST /route-health/watch", s.routeWatch)
	}})
}

type healthHop struct {
	Reverse      bool           `json:"reverse,omitempty"`
	Node         string         `json:"node"`
	ID           string         `json:"id"`
	Role         string         `json:"role"`
	Protocol     string         `json:"protocol"`
	Driver       string         `json:"driver"`
	Port         int            `json:"port"`
	Explicit     bool           `json:"explicit"`
	Applied      bool           `json:"applied"`
	Online       bool           `json:"online"`
	Version      string         `json:"version"`
	Supported    bool           `json:"supported"`
	Pending      bool           `json:"pending,omitempty"`
	Limit        bool           `json:"limit,omitempty"`
	Shared       bool           `json:"shared,omitempty"`
	Alternate    bool           `json:"alternate,omitempty"`
	Allowed      []string       `json:"allowed,omitempty"`
	Group        string         `json:"group,omitempty"`
	Counters     []flowWatch    `json:"counters,omitempty"`
	Runtime      []timedRuntime `json:"runtime,omitempty"`
	CaptureUntil int64          `json:"capture_until,omitempty"`
	Rejected     string         `json:"rejected,omitempty"`
	RejectedAt   int64          `json:"rejected_at,omitempty"`
}
type healthPath struct {
	Revision int64       `json:"revision"`
	At       int64       `json:"at"`
	Observe  bool        `json:"observe"`
	Hops     []healthHop `json:"hops"`
	Sources  []ixView    `json:"sources,omitempty"`
}

func selectedPath(cur snapshot, service, entry string) (spec.Route, []spec.Listener, error) {
	idx := slices.IndexFunc(cur.Plan.Routes, func(v spec.Route) bool { return v.ServiceID == service && v.Entry == entry })
	if idx < 0 || service == "" || entry == "" {
		return spec.Route{}, nil, problem(404, "未找到该线路的有效入口")
	}
	route := cur.Plan.Routes[idx]
	var rows []spec.Listener
	index := make(map[string]*spec.Listener, len(cur.Plan.Listeners))
	for i := range cur.Plan.Listeners {
		l := &cur.Plan.Listeners[i]
		index[l.ID] = l
	}
	add := func(ids []string) {
		for _, id := range ids {
			if l := index[id]; l != nil {
				rows = append(rows, *l)
				delete(index, id)
			}
		}
	}
	exits := func(xs []spec.ExitBranch) {
		for _, x := range xs {
			add(x.ListenerIDs)
			add([]string{x.ListenerID})
		}
	}
	add(route.ListenerIDs)
	// Reverse-accept owns the inbound ACL. Its listener does not appear in
	// the forward route and must be bound to this exact entry and carrier.
	if len(rows) > 0 && rows[0].Strategy == "reverse" && rows[0].Tunnel != nil {
		carrier := index[rows[0].Tunnel.RelayID]
		if carrier != nil && carrier.Strategy == "reverse-accept" && carrier.NodeID == entry {
			add([]string{carrier.ID})
		}
	}
	exits(route.Exits)
	for _, v := range route.RelayPaths {
		add(v.ListenerIDs)
		exits(v.Exits)
	}
	return route, rows, nil
}

// Only selected IDs are returned. The actual assignment may contain TLS
// material, relay proofs or merchant credentials and must never be serialized.
type flowBinding struct {
	Generation int64
	Revision   int64
	Listeners  []struct {
		ID       string   `json:"id"`
		Allow    []string `json:"allow"`
		Group    string   `json:"access_group"`
		Protocol string   `json:"protocol"`
		Port     int      `json:"port"`
	}
}

func (a *flowBinding) acknowledged(st spec.NodeStatus) bool {
	return a.Generation > 0 && a.Revision == st.Revision && !st.Diverged && st.Error == "" &&
		(st.Resources == nil || st.Resources.AppliedGeneration == 0 || st.Resources.AppliedGeneration == a.Generation)
}

func (s *Server) routeHealth(r *http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	route, rows, err := selectedPath(cur, r.URL.Query().Get("service"), r.URL.Query().Get("entry"))
	if err != nil {
		return nil, err
	}
	now, session := time.Now(), browserHash(r, cookieName)
	view := healthPath{Revision: cur.Revision, At: now.Unix(), Observe: s.appEnabled("observe")}
	assigned := map[string]flowBinding{}
	states := map[string]spec.NodeStatus{}
	ids := map[string]bool{}
	for _, l := range rows {
		if _, ok := states[l.NodeID]; !ok {
			st, e := status(s.db, l.NodeID)
			if e != nil {
				return nil, e
			}
			states[l.NodeID] = st
			a, e := read[flowBinding](s.db, "SELECT body FROM assignments WHERE id=?", l.NodeID)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return nil, e
			}
			assigned[l.NodeID] = a
		}
		id := l.NodeID
		ids[id] = true
		a, st := assigned[id], states[id]
		node, _ := getNode(cur.Catalog, id)
		h := healthHop{Reverse: l.Strategy == "reverse-accept", ID: l.ID, Node: id, Role: l.Role, Driver: l.Driver, Port: l.Port, Protocol: l.Protocol, Explicit: node.EgressIP != "", Online: st.Online, Version: st.Version,
			Supported: slices.Contains(st.Drivers, spec.RouteHealthFeature) && l.Driver != "nftables" && l.Driver != "iptables", Alternate: !slices.Contains(route.ListenerIDs, l.ID)}
		// Transit counters can represent multiple routes, not an individual bill.
		h.Shared = l.Role == "transit" && l.ServiceID == "" && !h.Reverse && l.Strategy != "reverse-exit"
		if h.Reverse {
			h.Alternate = false
		}
		for _, v := range a.Listeners {
			if v.ID != l.ID || v.Port != l.Port {
				continue
			}
			h.Pending = !a.acknowledged(st) || v.Protocol != l.Protocol || v.Group != l.AccessGroup || !slices.Equal(v.Allow, l.Allow)
			h.Applied = st.Online && !h.Pending
			if h.Applied {
				h.Allowed = v.Allow
				h.Group = v.Group
			}
			break
		}
		if st.Limits != nil {
			for _, usage := range st.Limits.Entries {
				if usage.ServiceID == route.ServiceID && usage.Paused != "" {
					h.Limit = true
				}
			}
		}
		if n := s.flows.nodes[id]; n != nil && n.generation == a.Generation && h.Applied {
			for _, proto := range []string{"tcp", "udp"} {
				if row := n.rows[flowKeyFor(l.ID, proto)]; row != nil {
					h.Counters = append(h.Counters, *row)
				}
			}
			h.Runtime = slices.Clone(n.processes)
			if q := n.focus; q != nil && session != "" && session == q.session && q.request.Ticket != "" && now.Unix() < q.request.Until && slices.Contains(q.request.Listeners, l.ID) {
				h.CaptureUntil = q.request.Until
				if q.sample != nil && q.sample.Listener == l.ID {
					h.Rejected = q.sample.IP
					h.RejectedAt = q.sample.At
				}
			}
		}
		view.Hops = append(view.Hops, h)
	}
	for _, svc := range cur.Catalog.Services {
		if svc.ID != route.ServiceID {
			continue
		}
		c := cur.Catalog
		for i, tpl := range c.Templates {
			if tpl.ID != svc.TemplateID {
				continue
			}
			c.Templates = c.Templates[i : i+1 : i+1]
			info, e := s.ixRows(c, "")
			if e != nil {
				return nil, e
			}
			for _, v := range info {
				if ids[v.From] && ids[v.To] {
					view.Sources = append(view.Sources, v)
				}
			}
			break
		}
		break
	}
	return view, nil
}

func (s *Server) routeWatch(r *http.Request) (any, error) {
	var req struct {
		Service  string `json:"service"`
		Entry    string `json:"entry"`
		Revision int64  `json:"revision"`
		Action   string `json:"action"`
		Confirm  bool   `json:"confirm"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	session := browserHash(r, cookieName)
	if session == "" || req.Action != "capture" && req.Action != "watch" && req.Action != "stop" {
		return nil, problem(400, "请选择临时诊断操作")
	}
	if req.Action == "capture" && !req.Confirm {
		return nil, problem(422, "请确认有权查看这条线路的拒绝来源")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	if cur.Revision != req.Revision {
		return nil, problem(409, "线路已变化，请重新打开诊断")
	}
	_, rows, err := selectedPath(cur, req.Service, req.Entry)
	if err != nil {
		return nil, err
	}
	scopes := map[string][]string{}
	for _, l := range rows {
		if len(scopes[l.NodeID]) >= 32 {
			continue
		}
		n := s.flows.nodes[l.NodeID]
		if n == nil || now.Sub(n.last) > 30*time.Second {
			continue
		}
		if q := n.focus; q != nil && q.request.Ticket != "" && q.request.Until > now.Unix() {
			if q.session != session && req.Action == "capture" {
				return nil, problem(409, "该节点有其他会话正在查看来源")
			}
			if req.Action == "watch" || q.session != session {
				continue
			}
		}
		scopes[l.NodeID] = append(scopes[l.NodeID], l.ID)
	}
	if req.Action == "capture" && len(scopes) == 0 {
		return nil, problem(409, "请先升级线路上的节点并等待心跳")
	}
	if req.Action != "watch" {
		if err = audit(s.db, "admin", "flow."+req.Action, req.Service+"/"+req.Entry); err != nil {
			return nil, err
		}
	}
	until := now.Add(time.Minute)
	for id, ids := range scopes {
		n := s.flows.nodes[id]
		if req.Action == "stop" {
			n.focus = nil
			s.wakeNode(id)
			continue
		}
		f := &flowLease{session: session, request: spec.FlowRequest{Listeners: ids, Generation: n.generation, Until: until.Unix()}}
		if req.Action == "capture" {
			f.request.Ticket = identity.Random()
		}
		n.focus = f
		s.wakeNode(id)
	}
	if req.Action == "capture" {
		time.AfterFunc(time.Until(until), func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			for id := range scopes {
				if n := s.flows.nodes[id]; n != nil && n.focus != nil && n.focus.request.Until <= time.Now().Unix() {
					n.focus = nil
				}
			}
		})
	}
	return map[string]any{"nodes": len(scopes), "until": until.Unix()}, nil
}
