package control

import (
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type trafficNode struct {
	Offline        spec.OfflinePolicy       `json:"offline_policy"`
	OfflineCapable bool                     `json:"offline_capable,omitempty"`
	Queue          *spec.UsageQueue         `json:"usage_queue,omitempty"`
	CPUModel       string                   `json:"cpu_model,omitempty"`
	ID             string                   `json:"id"`
	Policy         spec.CommunicationPolicy `json:"policy"`
	Override       bool                     `json:"override"`
	Enrolled       bool                     `json:"enrolled"`
	Online         bool                     `json:"online"`
	LastSeen       *time.Time               `json:"last_seen,omitempty"`
	Capable        bool                     `json:"capable"`
	Mode           string                   `json:"mode"`
	Stream         bool                     `json:"stream"`
	Opened         *time.Time               `json:"opened,omitempty"`
	StreamProtocol string                   `json:"stream_protocol,omitempty"`
	Live           bool                     `json:"live"`
	Stale          bool                     `json:"stale"`
	Traffic        *spec.ManagementSample   `json:"traffic,omitempty"`
	ProjectionGB   float64                  `json:"projected_gb,omitempty"`
	Rates          *spec.RateSample         `json:"rates,omitempty"`
	Delivery       []deliveryTrace          `json:"delivery,omitempty"`
}
type trafficOverview struct {
	OfflineAfter int                                 `json:"offline_after_seconds"`
	Config       communicationConfig                 `json:"config"`
	Nodes        []trafficNode                       `json:"nodes"`
	Presets      map[string]spec.CommunicationPolicy `json:"presets"`
}

func (s *Server) trafficNode(db persist.DB, st spec.NodeStatus, history bool) (trafficNode, error) {
	t := &s.traffic
	row := trafficNode{ID: st.ID, Online: st.Online, Enrolled: st.Enrolled, LastSeen: st.LastSeen, Policy: t.config.effective(st.ID), Capable: slices.Contains(st.Drivers, spec.CommunicationFeature), Mode: "legacy", Stale: true}
	row.Offline = t.config.offline(st.ID)
	row.OfflineCapable = slices.Contains(st.Drivers, spec.ContinuityFeature)
	if row.OfflineCapable && st.Enrolled {
		var err error
		if row.Queue, err = s.readQueue(db, st.ID); err != nil {
			return row, err
		}
	}
	_, row.Override = t.config.Nodes[st.ID]
	if !st.Enrolled {
		return row, nil
	}
	now := time.Now()
	for _, until := range t.viewers[st.ID] {
		if until.After(now) {
			row.Live = true
			break
		}
	}
	h := &t.events
	h.mu.Lock()
	if n := h.active[st.ID]; n != nil {
		row.Stream = true
		row.Opened = &n.opened
		row.StreamProtocol = n.protocol
	}
	h.mu.Unlock()
	if b := t.nodes[st.ID]; b != nil {
		row.Traffic = b.traffic
		row.CPUModel = b.base.CPUModel
		row.Rates = b.rates
		if history {
			row.Delivery = slices.Clone(b.traces)
		}
		if row.Capable && row.Policy.Mode != "legacy" {
			row.Mode = "pulse"
		}
	} else if history {
		var sample spec.ManagementSample
		if e := persist.Load(s.db, communicationMeter+st.ID, &sample); e == nil {
			row.Traffic = &sample
		} else if !errors.Is(e, sql.ErrNoRows) {
			return row, e
		}
	}
	if v := row.Traffic; v != nil {
		row.Stale = !row.Online || now.Unix()-v.At > 90 || v.At > now.Unix()+30
		if v.At-v.Since >= 60 {
			row.ProjectionGB = (float64(v.Month.Wire.In) + float64(v.Month.Wire.Out)) * 2592000 / 1e9 / float64(v.At-v.Since)
		}
	}
	return row, nil
}

func (s *Server) communicationOverview(r *http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.ensureCommunication(); e != nil {
		return nil, e
	}
	data := trafficOverview{OfflineAfter: int(nodeOfflineAfter / time.Second), Config: s.traffic.config, Nodes: []trafficNode{}, Presets: map[string]spec.CommunicationPolicy{}}
	for _, mode := range []string{"realtime", "balanced", "save", "adaptive", "legacy"} {
		data.Presets[mode] = defaultCommunication(mode).Default
	}
	// Use the narrow catalog projection. Viewing this page never renews a
	// subscription, including when a fleet has thousands of idle Nodes.
	if err := s.db.Update(func(tx *sql.Tx) error {
		h, e := s.heartbeatCatalog(tx)
		if e != nil {
			return e
		}
		nodes := make([]spec.Node, 0, len(h.interfaces))
		for id := range h.interfaces {
			nodes = append(nodes, spec.Node{ID: id})
		}
		rows, e := stateNodes(tx, nodes)
		if e != nil {
			return e
		}
		for _, n := range rows {
			v, e := s.trafficNode(tx, n, false)
			if e != nil {
				return e
			}
			data.Nodes = append(data.Nodes, v)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	selected := r.URL.Query().Get("node")
	if selected != "" {
		n, err := status(s.db, selected)
		if err != nil {
			return nil, err
		}
		for _, v := range data.Nodes {
			if v.ID == selected {
				return s.trafficNode(s.db, n, true)
			}
		}
		return nil, problem(404, "节点不存在")
	}
	slices.SortFunc(data.Nodes, func(a, b trafficNode) int { return strings.Compare(a.ID, b.ID) })
	return data, nil
}

// Merge multiple viewers into a short, per-scope lease. Renewals in the
// same scope do not enqueue more wakes or create persistent account data.
// Caller holds Server.mu and has authorized every requested scope.
func (s *Server) subscribe(id, service string, now time.Time) error {
	t := &s.traffic
	if t.viewers == nil {
		t.viewers = make(map[string]map[string]time.Time)
	}
	if t.viewers[id] == nil {
		if len(t.viewers) >= maxManagementStreams {
			for key, rows := range t.viewers {
				for svc, until := range rows {
					if !now.Before(until) {
						delete(rows, svc)
					}
				}
				if len(rows) == 0 {
					delete(t.viewers, key)
				}
			}
			if len(t.viewers) >= maxManagementStreams {
				return problem(429, "实时订阅已达上限，请稍后重试")
			}
		}
		t.viewers[id] = map[string]time.Time{}
	}
	viewers := t.viewers[id]
	for key, until := range viewers {
		if !now.Before(until) {
			delete(viewers, key)
		}
	}
	if _, ok := viewers[service]; !ok {
		limit := 256
		if _, admin := viewers[""]; admin {
			limit++
		}
		if service != "" && len(viewers) >= limit {
			return problem(429, "实时订阅已达上限，请稍后重试")
		}
		s.wakeNode(id)
	}
	viewers[service] = now.Add(spec.LiveLease)
	return nil
}

type liveNode struct {
	ID         string          `json:"id"`
	Resources  *spec.Resources `json:"resources,omitempty"`
	Online     bool            `json:"online"`
	LastSeen   *time.Time      `json:"last_seen,omitempty"`
	RX         uint64          `json:"rx_rate"`
	TX         uint64          `json:"tx_rate"`
	SampledAt  int64           `json:"network_at,omitempty"`
	Management *trafficNode    `json:"management,omitempty"`
}

func (s *Server) liveNodes(r *http.Request) (any, error) {
	var req struct {
		Nodes []string `json:"nodes"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if len(req.Nodes) == 0 || len(req.Nodes) > 32 {
		return nil, problem(422, "请选择 1 至 32 个可见节点")
	}
	p, _ := r.Context().Value(principalKey{}).(principal)
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.ensureCommunication(); e != nil {
		return nil, e
	}
	var rows []liveNode
	at := time.Now()
	seen := map[string]bool{}
	for _, id := range req.Nodes {
		if id == "" || seen[id] || len(id) > 96 {
			return nil, problem(422, "节点选择无效")
		}
		seen[id] = true
		st, e := status(s.db, id)
		if e != nil {
			return nil, e
		}
		v := liveNode{ID: id, Online: st.Online, LastSeen: st.LastSeen, Resources: st.Resources, RX: st.RXRate, TX: st.TXRate}
		if st.Enrolled && slices.Contains(st.Drivers, spec.CommunicationFeature) && s.traffic.config.effective(id).Mode != "legacy" {
			if e = s.subscribe(id, "", at); e != nil {
				return nil, e
			}
			if b := s.traffic.nodes[id]; b != nil && b.rates != nil {
				v.SampledAt = b.rates.At
			}
		}
		if p.scope == "admin" && p.staff == nil {
			info, err := s.trafficNode(s.db, st, false)
			if err != nil {
				return nil, err
			}
			v.Management = &info
		}
		rows = append(rows, v)
	}
	return map[string]any{"nodes": rows, "lease_seconds": int(spec.LiveLease / time.Second)}, nil
}

type serviceSample struct {
	Service    string `json:"service"`
	State      string `json:"state"`
	At         int64  `json:"at,omitempty"`
	RX         uint64 `json:"rx"`
	TX         uint64 `json:"tx"`
	Incomplete bool   `json:"incomplete,omitempty"`
}

func (s *Server) liveServices(r *http.Request) (any, error) {
	var req struct {
		Services []string `json:"services"`
		Focus    string   `json:"focus"`
		Account  string   `json:"account"`
		Revision int64    `json:"revision"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	focused := req.Focus != ""
	if focused && supportMode(r) != nil {
		return nil, problem(403, "仅限客户本人查看")
	}
	if focused && (len(req.Focus) != 32 || req.Account == "" || len(req.Services) != 0) || !focused && (len(req.Services) == 0 || len(req.Services) > 32 || req.Account != "" || req.Revision != 0) {
		return nil, problem(422, "请选择 1 至 32 条可见规则")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.ensureCommunication(); e != nil {
		return nil, e
	}
	rows := make([]serviceSample, 0, len(req.Services))
	var authorize []spec.Listener
	now := time.Now()
	err := s.db.Update(func(tx *sql.Tx) error {
		account, e := commercePrincipal(tx, r)
		if e != nil {
			return e
		}
		if focused && req.Account != account {
			return problem(401, "登录账户已变化")
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		enabled := map[string]bool{}
		if focused {
			if req.Revision != cur.Revision {
				return problem(409, "目录已变化，请刷新")
			}
			for _, v := range cur.Catalog.Services {
				if v.Owner == "" || insightHandle(account, v.ID) != req.Focus {
					continue
				}
				ok, e := insightAvailable(tx, cur, account, v)
				if e != nil {
					return e
				}
				if !ok {
					break
				}
				routes, e := publishedRoutes(tx, cur)
				if e != nil {
					return e
				}
				if slices.ContainsFunc(routes, func(r spec.Route) bool { return r.ServiceID == v.ID }) {
					enabled[v.ID] = true
					req.Services = []string{v.ID}
				}
				break
			}
			if len(req.Services) == 0 {
				return problem(404, "规则不存在或当前不可订阅")
			}
		} else {
			rec, e := selfLoad(tx, account)
			if e != nil {
				return e
			}
			selected := map[string]bool{}
			for _, id := range req.Services {
				if id == "" || selected[id] || len(id) > 80 {
					return problem(422, "规则选择无效")
				}
				selected[id] = true
			}
			for _, v := range cur.Catalog.Services {
				if !selected[v.ID] || !selfLiveAllowed(cur.Catalog, rec, account, v) {
					continue
				}
				enabled[v.ID] = !v.Disabled
			}
		}
		if len(enabled) != len(req.Services) {
			return problem(404, "规则不存在或当前不可订阅")
		}
		byService := map[string][]spec.Listener{}
		for _, v := range cur.Plan.Listeners {
			if v.Role == "entry" && v.Meter && enabled[v.ServiceID] {
				byService[v.ServiceID] = append(byService[v.ServiceID], v)
			}
		}
		verified := map[string]bool{}
		for _, id := range req.Services {
			out := serviceSample{Service: id, State: "unavailable"}
			lines := byService[id]
			// A deliberate legacy policy cannot produce a complete current
			// sample. Do not keep other entries hot for a partial total.
			if len(lines) == 0 || slices.ContainsFunc(lines, func(l spec.Listener) bool {
				return s.traffic.config.effective(l.NodeID).Mode == "legacy"
			}) {
				rows = append(rows, out)
				continue
			}
			out.State = "live"
			for _, l := range lines {
				b := s.traffic.nodes[l.NodeID]
				if b == nil || !recentNodeReport(b.last, now) {
					out.State = "waiting"
					continue
				}
				if !verified[l.NodeID] {
					head, _, err := heartbeatAssignment(tx, l.NodeID, b.applied)
					if err != nil {
						return err
					}
					if head.Generation != b.applied || head.Operation != b.base.Operation {
						out.State = "waiting"
						continue
					}
					verified[l.NodeID] = true
				}
				authorize = append(authorize, l)
				sample, ok := b.live[id]
				if !ok || now.UnixMilli()-sample.At > 12000 || sample.At > now.UnixMilli()+3000 {
					out.State = "waiting"
					continue
				}
				if out.At == 0 || sample.At < out.At {
					out.At = sample.At
				}
				out.RX += sample.RX
				out.TX += sample.TX
				out.Incomplete = out.Incomplete || sample.Incomplete
			}
			if out.State != "live" {
				out.At = 0
				out.RX = 0
				out.TX = 0
			}
			rows = append(rows, out)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, l := range authorize {
		if e := s.subscribe(l.NodeID, l.ServiceID, now); e != nil {
			return nil, e
		}
	}
	// Only return per-service payload counters, never physical listeners,
	// internal IDs, hosts, management operations or aggregate node traffic.
	if focused {
		rows[0].Service = req.Focus
		return map[string]any{"account": req.Account, "sample": rows[0]}, nil
	}
	return map[string]any{"services": rows, "lease_seconds": int(spec.LiveLease / time.Second)}, nil
}

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /management-traffic", s.communicationOverview)
		s.adminRoute(mux, "POST /management-traffic/live", s.liveNodes)
	}})
	register(module{App: "commerce", Routes: func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v2/portal/service-live", func(w http.ResponseWriter, r *http.Request) {
			if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
				write(w, nil, problem(415, "请求须使用 application/json"))
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
			data, err := s.liveServices(r)
			write(w, data, err)
		})
	}})
}
