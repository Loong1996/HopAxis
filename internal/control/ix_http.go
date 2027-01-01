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
type ixCheckView struct {
	Network  string   `json:"network"`
	Samples  []ixSeen `json:"samples,omitempty"`
	Port     int      `json:"port,omitempty"`
	External int      `json:"external,omitempty"`
	Next     int64    `json:"next,omitempty"`
	Issue    string   `json:"issue,omitempty"`
}
type ixView struct {
	Key         string        `json:"key"`
	Checks      []ixCheckView `json:"checks"`
	Missing     []string      `json:"missing,omitempty"`
	Destination string        `json:"destination"`
	Literal     bool          `json:"literal,omitempty"`
	From        string        `json:"from"`
	To          string        `json:"to"`
	Host        string        `json:"host"`
	Family      string        `json:"family"`
	DNS         []string      `json:"dns,omitempty"`
	Observed    []string      `json:"observed,omitempty"`
	Matched     []string      `json:"reported,omitempty"`
	DNSAt       int64         `json:"dns_at,omitempty"`
	PeerAt      int64         `json:"peer_at,omitempty"`
	Issue       string        `json:"issue,omitempty"`
	Cached      bool          `json:"cached,omitempty"`
	Updating    bool          `json:"updating,omitempty"`
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /ix-sources", s.ixStatus)
		s.adminRoute(m, "POST /ix-sources/check", s.ixManual)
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
	items, err := s.ixRows(c, id)
	return map[string]any{"revision": cur.Revision, "items": items}, err
}

func (s *Server) ixRows(c spec.Catalog, id string) ([]ixView, error) {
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
		v := ixView{Key: k, Literal: ixNumber(e.Domain), Destination: e.Host, From: e.From, To: e.To, Host: e.Domain, Family: "IPv4", DNS: rec.DNS, DNSAt: rec.DNSAt}
		if strings.Contains(e.Bind, ":") {
			v.Family = "IPv6"
		}
		if !ixBound(s.db, rec, keys) {
			rec.clearPeer()
		}
		v.Observed, v.PeerAt = rec.Peer, rec.PeerAt
		for _, node := range []string{e.From, e.To} {
			st := nodes[node]
			if st.Online && !slices.Contains(st.Drivers, spec.IXFeature) {
				v.Missing = append(v.Missing, node)
			}
		}
		var lanes [2]ixLane
		if state := s.ix.links[k]; state != nil {
			lanes = state.lanes
			if state.want.same(rec) {
				rec = state.want
			}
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
		for i, network := range []string{"tcp", "udp"} {
			if e.Protocol != "both" && network != e.Protocol {
				continue
			}
			lane := lanes[i]
			check := ixCheckView{Network: network, Port: lane.Port, External: lane.External, Issue: lane.Issue, Samples: rec.TCP}
			if i == 1 {
				check.Samples = rec.UDP
			}
			if !lane.Next.IsZero() {
				check.Next = lane.Next.Unix()
			}
			v.Checks = append(v.Checks, check)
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
	return items, nil
}

func (s *Server) ixManual(r *http.Request) (any, error) {
	var req struct {
		Key      string `json:"key"`
		Revision int64  `json:"revision"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Key == "" || len(req.Key) > 128 || r.URL.RawQuery != "" {
		return nil, problem(400, "请指定已保存的相邻路径")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.ix.manualAt.After(now) {
		return nil, problem(429, "核验请求过于频繁")
	}
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	if req.Revision != cur.Revision {
		return nil, problem(409, "配置已有更新，请刷新后重新查看。")
	}
	if s.ix.links == nil || s.ix.indexed != s.ix.epoch.Load() {
		if err = s.ixIndex(); err != nil {
			return nil, err
		}
	}
	v := s.ix.links[req.Key]
	if v == nil || !v.proofOnlyUntil.IsZero() {
		return nil, problem(404, "未找到可核验路径")
	}
	if v.manualAt.After(now) {
		return nil, problem(429, "该路径刚刚申请过核验，请稍后再试")
	}
	if err = audit(s.db, "admin", "ix.recheck", v.edge.From+" → "+v.edge.To); err != nil {
		return nil, err
	}
	s.ix.manualAt = now.Add(time.Second)
	v.manualAt = now.Add(10 * time.Second)
	v.resetChecks()
	v.dnsAt = time.Time{}
	s.ix.signal(false)
	return map[string]bool{"queued": true}, nil
}
