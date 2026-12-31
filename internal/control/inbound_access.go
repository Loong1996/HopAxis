package control

import (
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// An on-demand administrator projection. Never expose the assignment itself:
// it can contain tunnel credentials, unrelated customer rules or relay keys.
type inboundPort struct {
	ID       string              `json:"id"`
	Node     string              `json:"node"`
	Port     int                 `json:"port"`
	Protocol string              `json:"protocol"`
	Role     string              `json:"role"`
	State    string              `json:"state"`
	Group    string              `json:"group,omitempty"`
	Allow    []string            `json:"allow,omitempty"`
	Upstream []string            `json:"upstream,omitempty"`
	Services []string            `json:"services,omitempty"`
	Reasons  map[string][]string `json:"reasons,omitempty"`
}
type inboundView struct {
	Revision int64         `json:"revision"`
	Ports    []inboundPort `json:"ports"`
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /inbound-access", s.inboundAccess)
	}})
}

func (s *Server) inboundAccess(r *http.Request) (any, error) {
	q := r.URL.Query()
	node, service := q.Get("node"), q.Get("service")
	rev, e := strconv.ParseInt(q.Get("revision"), 10, 64)
	if e != nil || len(q) != 2 || len(q["revision"]) != 1 || len(q["node"])+len(q["service"]) != 1 || (node == "") == (service == "") {
		return nil, problem(400, "请指定当前版本及一个节点或线路")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, e := current(s.db)
	if e != nil {
		return nil, e
	}
	if cur.Revision != rev {
		return nil, problem(409, "配置已变化，请刷新后查看入站访问控制")
	}
	nodes := make(map[string]spec.Node, len(cur.Catalog.Nodes))
	for _, n := range cur.Catalog.Nodes {
		nodes[n.ID] = n
	}
	if _, ok := nodes[node]; node != "" && !ok {
		return nil, problem(404, "节点不存在")
	}
	var graph heartbeatIndex
	graph.indexFlowPlan(cur.Plan)
	// Index once even for large shared IX listeners and hot standby paths.
	services := map[string]map[string]bool{}
	for _, route := range cur.Plan.Routes {
		if service != "" && service != route.ServiceID {
			continue
		}
		note := func(ids ...string) {
			for _, id := range ids {
				l := graph.flows[id]
				if l == nil || node != "" && l.Node != node {
					continue
				}
				if services[id] == nil {
					services[id] = map[string]bool{}
				}
				services[id][route.ServiceID] = true
			}
		}
		add := func(ids []string, exits []spec.ExitBranch) {
			note(ids...)
			if len(ids) > 0 {
				if a := graph.flows[ids[0]]; a != nil && a.Strategy == "reverse" && a.Tunnel != nil {
					note(a.Tunnel.RelayID)
				}
			}
			for _, b := range exits {
				note(b.ListenerID)
				note(b.ListenerIDs...)
			}
		}
		add(route.ListenerIDs, route.Exits)
		for _, b := range route.RelayPaths {
			add(b.ListenerIDs, b.Exits)
		}
	}
	if service != "" && len(services) == 0 {
		return nil, problem(404, "未找到该线路的有效入口")
	}
	book, e := ixLoad(s.db)
	if e != nil {
		return nil, e
	}
	keys, e := ixKeys(s.db, book)
	if e != nil {
		return nil, e
	}
	evidence := map[[2]string][]ixRecord{}
	for _, record := range book {
		if !ixBound(s.db, record, keys) {
			record.clearPeer()
		}
		pair := [2]string{record.From, record.To}
		evidence[pair] = append(evidence[pair], record)
	}
	out := inboundView{Revision: rev, Ports: []inboundPort{}}
	// Only an authenticated receipt for the current assignment can confirm a
	// listener. Keep the committed rules visible as pending when disconnected.
	states := map[string]string{}
	confirmed := map[[2]string]bool{}
	index := make(map[string]*spec.Listener, len(cur.Plan.Listeners))
	for i := range cur.Plan.Listeners {
		l := &cur.Plan.Listeners[i]
		index[l.ID] = l
	}
	for _, l := range cur.Plan.Listeners {
		if node != "" && node != l.NodeID || service != "" && services[l.ID] == nil {
			continue
		}
		if states[l.NodeID] == "" {
			st, err := status(s.db, l.NodeID)
			if err != nil {
				return nil, err
			}
			a, err := read[flowBinding](s.db, "SELECT body FROM assignments WHERE id=?", l.NodeID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			states[l.NodeID] = "pending"
			if !st.Online {
				states[l.NodeID] = "offline"
			} else if a.acknowledged(st) {
				for _, v := range a.Listeners {
					if cur := index[v.ID]; cur != nil && cur.NodeID == l.NodeID && cur.Port == v.Port && cur.Protocol == v.Protocol && cur.AccessGroup == v.Group && slices.Equal(cur.Allow, v.Allow) {
						confirmed[[2]string{l.NodeID, v.ID}] = true
					}
				}
			}
		}
		item := inboundPort{ID: l.ID, Node: l.NodeID, Port: l.Port, Protocol: l.Protocol, Role: l.Role, State: states[l.NodeID], Group: l.AccessGroup, Allow: l.Allow, Upstream: graph.flows[l.ID].from, Services: slices.Sorted(maps.Keys(services[l.ID]))}
		if confirmed[[2]string{l.NodeID, l.ID}] {
			item.State = "applied"
		}
		if l.Strategy == "reverse-exit" {
			item.State = "outbound"
		}
		if l.Strategy == "reverse-accept" {
			item.Role = "reverse"
		}
		if l.AccessGroup == "" {
			item.Reasons = map[string][]string{}
			for _, prefix := range l.Allow {
				var reasons []string
				add := func(k string) {
					if !slices.Contains(reasons, k) {
						reasons = append(reasons, k)
					}
				}
				p, err := netip.ParsePrefix(prefix)
				switch {
				case l.WireGuard != "":
					add("private")
				case l.Role == "entry" && len(item.Upstream) == 0:
					add("entry")
				case err == nil && p.IsSingleIP():
					ip := p.Addr().String()
					for _, up := range item.Upstream {
						n := nodes[up]
						if n.EgressIP != "" {
							if n.EgressIP == ip {
								add("fixed")
							}
							continue
						}
						if n.Address == ip {
							add("literal")
						}
						for _, rec := range evidence[[2]string{up, l.NodeID}] {
							if slices.Contains(rec.DNS, ip) {
								add("dns")
							}
							for _, v := range rec.TCP {
								if v.IP == ip {
									add("tcp")
								}
							}
							for _, v := range rec.UDP {
								if v.IP == ip {
									add("udp")
								}
							}
							if slices.Contains(rec.Peer, ip) && !slices.Contains(reasons, "tcp") && !slices.Contains(reasons, "udp") {
								add("observed")
							}
						}
					}
				}
				if len(reasons) == 0 {
					add("policy")
				}
				item.Reasons[prefix] = reasons
			}
		}
		out.Ports = append(out.Ports, item)
	}
	return out, nil
}
