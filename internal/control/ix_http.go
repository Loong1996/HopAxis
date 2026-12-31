package control

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only the main console can inspect observations. No task, certificate,
// private proof, other application's ACL, or caller-supplied URL is exposed.
type ixView struct {
	From     string   `json:"from"`
	To       string   `json:"to"`
	Host     string   `json:"host"`
	Family   string   `json:"family"`
	DNS      []string `json:"dns,omitempty"`
	Observed []string `json:"observed,omitempty"`
	Matched  []string `json:"reported,omitempty"`
	DNSAt    int64    `json:"dns_at,omitempty"`
	PeerAt   int64    `json:"peer_at,omitempty"`
	Issue    string   `json:"issue,omitempty"`
	Cached   bool     `json:"cached,omitempty"`
	Updating bool     `json:"updating,omitempty"`
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /ix-sources", s.ixStatus)
	}})
}

func (s *Server) ixStatus(r *http.Request) (any, error) {
	id, template := r.URL.Query().Get("node"), r.URL.Query().Get("template")
	if (id == "") == (template == "") {
		return nil, problem(400, "请指定节点或模板")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	c := cur.Catalog
	if id != "" {
		if _, ok := getNode(c, id); !ok {
			return nil, problem(404, "未找到节点")
		}
	} else {
		i := slices.IndexFunc(c.Templates, func(t spec.Template) bool { return t.ID == template })
		if i < 0 {
			return nil, problem(404, "未找到模板")
		}
		c.Templates = c.Templates[i : i+1 : i+1]
	}
	edges := planner.AutomaticIX(c)
	b, err := ixLoad(s.db)
	if err != nil {
		return nil, err
	}
	var nodes map[string]spec.NodeStatus
	if len(edges) > 0 {
		statuses, e := stateNodes(s.db, c.Nodes)
		if e != nil {
			return nil, e
		}
		nodes = map[string]spec.NodeStatus{}
		for _, st := range statuses {
			nodes[st.ID] = st
		}
	}
	now := time.Now()
	keys, err := ixKeys(s.db, b)
	if err != nil {
		return nil, err
	}
	items := []ixView{}
	for _, k := range slices.Sorted(maps.Keys(edges)) {
		e := edges[k]
		if id != "" && id != e.From {
			continue
		}
		rec := b[k]
		v := ixView{From: e.From, To: e.To, Host: e.Domain, Family: "IPv4", DNS: rec.DNS, DNSAt: rec.DNSAt}
		if strings.Contains(e.Bind, ":") {
			v.Family = "IPv6"
		}
		if ixBound(s.db, rec, keys) {
			v.Observed, v.PeerAt = rec.Peer, rec.PeerAt
		}
		if state := s.ix.links[k]; state != nil {
			v.Cached = state.dnsFailed && len(v.DNS) > 0
			v.Issue = state.issue
			v.Updating = !state.want.same(rec)
			if slices.Equal(state.want.DNS, rec.DNS) {
				v.DNSAt = max(v.DNSAt, state.want.DNSAt)
			}
			if slices.Equal(state.want.Peer, v.Observed) {
				v.PeerAt = max(v.PeerAt, state.want.PeerAt)
			}
		}
		// Address reports are corroboration only. A private NIC or a
		// preferred address cannot turn into a grant on its own.
		st := nodes[e.From]
		if st.Online && !st.Diverged && recentInterfaces(st.Resources, now) {
			public, local := interfaceIPs(st.Resources)
			for _, ip := range append(public, local...) {
				if slices.Contains(v.DNS, ip.String()) || slices.Contains(v.Observed, ip.String()) {
					v.Matched = append(v.Matched, ip.String())
				}
			}
		}
		items = append(items, v)
	}
	return map[string]any{"revision": cur.Revision, "items": items}, nil
}
