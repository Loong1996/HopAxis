package control

import (
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type carrierBranch struct {
	LongSpeed         bool             `json:"long_speed"`
	ScheduledProtocol string           `json:"scheduled_protocol,omitempty"`
	ID                string           `json:"id"`
	Name              string           `json:"name"`
	Path              spec.CarrierPath `json:"path"`
	Transport         string           `json:"transport"`
	Signature         string           `json:"signature"`
	Runtime           bool             `json:"runtime"`
	Enabled           bool             `json:"enabled"`
	Approved          bool             `json:"approved"`
	Schedule          int              `json:"schedule,omitempty"`
	Next              int64            `json:"next,omitempty"`
	Reasons           []string         `json:"reasons,omitempty"`
	Last              *carrierSummary  `json:"last,omitempty"`
	IntervalStatus    string           `json:"interval_status,omitempty"`
	version           uint64
}
type carrierCatalog struct {
	cur          snapshot
	nodes        map[string]spec.Node
	online       map[string]spec.NodeStatus
	policies     map[string]healthBook
	wg           wgConfig
	streams      streamRegistry
	blocked      map[string]*dispatchReport
	settings     map[string]entrySetting
	blockedPorts map[string]map[int]bool
}

func newCarrierCatalog(db persist.DB) (carrierCatalog, error) {
	c := carrierCatalog{nodes: map[string]spec.Node{}, online: map[string]spec.NodeStatus{}, policies: map[string]healthBook{},
		blockedPorts: map[string]map[int]bool{}}
	var e error
	c.cur, e = current(db)
	if e != nil {
		return c, e
	}
	rows, e := stateNodes(db, c.cur.Catalog.Nodes)
	if e != nil {
		return c, e
	}
	for _, st := range rows {
		c.online[st.ID] = st
	}
	c.wg, e = loadManagedWG(db)
	if e != nil {
		return c, e
	}
	c.streams, e = loadStreams(db)
	if e != nil {
		return c, e
	}
	c.blocked, e = entryBlocked(db, time.Now())
	if e != nil {
		return c, e
	}
	c.settings, e = entryControl(db)
	if e != nil {
		return c, e
	}
	mark := func(node string, port int) {
		if c.blockedPorts[node] == nil {
			c.blockedPorts[node] = map[int]bool{}
		}
		c.blockedPorts[node][port] = true
	}
	for _, n := range c.cur.Catalog.Nodes {
		c.nodes[n.ID] = n
		if !slices.Contains(c.online[n.ID].Drivers, spec.CarrierFeature) {
			continue
		}
		b, e := readHealth(db, n.ID)
		if e != nil {
			return c, e
		}
		c.policies[n.ID] = b
		for _, p := range n.Excluded {
			mark(n.ID, p)
		}
		for _, m := range n.NAT {
			mark(n.ID, m.Port)
			mark(n.ID, m.External)
		}
		if r := c.online[n.ID].Resources; r != nil {
			mark(n.ID, r.ProbePort)
		}
		for _, test := range b.Manifest.Policy.Iperf {
			mark(n.ID, test.Port)
		}
	}
	for _, l := range c.cur.Plan.Listeners {
		mark(l.NodeID, l.Port)
	}
	for _, h := range c.cur.Plan.EntryHolds {
		for node, p := range h.Ports {
			mark(node, p.Port)
		}
	}
	for _, h := range c.cur.Plan.SelfHolds {
		for node, rows := range h.Ports {
			for _, p := range rows {
				mark(node, p.Port)
			}
		}
	}
	for _, g := range c.wg.Networks {
		for _, v := range g.Members {
			mark(v.Node, int(v.Listen))
		}
	}
	return c, nil
}
func carrierModel(t spec.Template, transport string, stream streamInfo) string {
	value := t.Driver
	if t.Driver == "gost" {
		kind := t.Carrier
		if kind == "" {
			kind = "tls"
		}
		value = "GOST · " + strings.ToUpper(kind)
	}
	if t.Driver == "nginx" {
		value = "Nginx Stream"
		if stream.SNI != "" {
			value += " · TLS (TCP)"
		}
	}
	if t.FXPV3Transport != "" {
		value += " · " + t.FXPV3Transport
	}
	if t.WireGuard != "" {
		if t.Driver == "native" {
			value = "WireGuard"
		} else {
			value += " · WireGuard"
		}
		if transport != "" && transport != "wireguard" {
			value += " · " + transport
		}
	}
	return value
}
func carrierMatch(t spec.Template, nodes []string, p spec.CarrierPath) bool {
	if p.Template != t.ID || p.Driver != t.Driver || p.WireGuard != t.WireGuard || p.Carrier != t.Carrier || p.FXPV3Transport != t.FXPV3Transport || p.FXPV3Options.Scope() != t.FXPV3Options.Scope() ||
		p.Stream != t.StreamProfile || p.Protocol != t.Protocol || p.Reverse != (t.Policy != nil && t.Policy.Strategy == "reverse") || len(nodes) != len(p.Nodes) {
		return false
	}
	for i, id := range nodes {
		if p.Nodes[i].ID != id {
			return false
		}
	}
	return true
}
func (b *carrierBranch) reject(note string) {
	if !slices.Contains(b.Reasons, note) {
		b.Reasons = append(b.Reasons, note)
	}
	b.Runtime = false
}
func (c *carrierCatalog) branch(t spec.Template, nodes []string) carrierBranch {
	id := memberHash([]any{t.ID, nodes})
	b := carrierBranch{LongSpeed: true, ID: id, Name: t.Name, Runtime: true, Approved: true}
	if b.Name == "" {
		b.Name = t.ID
	}
	if len(nodes) < 2 || len(nodes) > 10 {
		b.reject("path")
		return b
	}
	p := spec.CarrierPath{Template: t.ID, Driver: t.Driver, Protocol: t.Protocol, WireGuard: t.WireGuard, Carrier: t.Carrier, FXPV3Options: t.FXPV3Options.Clone(), FXPV3Transport: t.FXPV3Transport, Stream: t.StreamProfile,
		Reverse: t.Policy != nil && t.Policy.Strategy == "reverse", Sink: 52890}
	network := c.wg.Networks[t.WireGuard]
	transport := ""
	if network != nil {
		transport = network.Transport
		b.version = network.Version
		if !network.ready() {
			b.reject("network")
		}
	}
	stream := c.streams.Items[t.StreamProfile]
	if t.Driver == "nginx" && (stream.ID == "" || stream.Expires > 0 && stream.Expires <= time.Now().Unix()) {
		b.reject("certificate")
	}
	b.Transport = carrierModel(t, transport, stream)
	var local *spec.CarrierPath
	for _, node := range nodes {
		for _, approved := range c.policies[node].Manifest.Policy.Carriers {
			if carrierMatch(t, nodes, approved) {
				copy := approved
				local = &copy
				break
			}
		}
		if local != nil {
			break
		}
	}
	if local != nil {
		p.Sink = local.Sink
	}
	if t.EntryGroup != "" && c.settings[t.EntryGroup].Stop {
		b.reject("paused")
	}
	for i, node := range nodes {
		n, exists := c.nodes[node]
		st := c.online[node]
		b.LongSpeed = b.LongSpeed && slices.Contains(st.Drivers, spec.LongSpeedFeature)
		if !exists || !st.Enrolled || !st.Online || st.Diverged || st.Error != "" {
			b.reject("offline")
		}
		if !slices.Contains(st.Drivers, spec.CarrierFeature) || !slices.Contains(st.Drivers, spec.HealthFeature) {
			b.reject("upgrade")
		}
		driver := t.Driver
		if driver == "gost" {
			driver = "gost-relay"
		}
		if driver == "nginx" {
			driver = spec.StreamFeature
		}
		if spec.FXPDriver(t.Driver) {
			if p.Reverse && !slices.Contains(st.Drivers, spec.FXPReverseFeature) {
				b.reject("upgrade")
			}
			if !p.Reverse && t.WireGuard != "" && !slices.Contains(st.Drivers, spec.FXPWGFeature) {
				b.reject("upgrade")
			}
			if i != 0 && i != len(nodes)-1 {
				driver = "native"
			} else {
				if t.FXPV3Options != nil && !slices.Contains(st.Drivers, spec.FXPOptionsFeature) {
					b.reject("upgrade")
				}
				if len(nodes) > 2 && t.Driver != "fxp-v2udp" && !slices.Contains(st.Drivers, spec.FXPMultiFeature) {
					b.reject("upgrade")
				}
			}
		}
		if !slices.Contains(st.Drivers, driver) || t.WireGuard != "" && !slices.Contains(st.Drivers, "wireguard-v1") {
			b.reject("runtime")
		}
		if d := c.blocked[node]; d != nil && d.Excluded && (i == 0 && d.IncludeEntries || i == len(nodes)-1 && t.Policy != nil && len(t.Policy.Exits) > 1) {
			b.reject("paused")
		}
		q := spec.CarrierPoint{ID: node, Address: n.Address, Bind: n.Bind, Source: n.EgressIP, Port: 51890 + i}
		if local != nil {
			q.Port = local.Nodes[i].Port
		}
		if q.Source == "" {
			q.Source = n.Address
		}
		if q.Bind == "" || q.Bind == "0.0.0.0" || q.Bind == "::" {
			q.Bind = n.Address
		}
		if i > 0 && n.ReachableFrom[nodes[i-1]] != "" {
			q.Address = n.ReachableFrom[nodes[i-1]]
		}
		if p.Reverse && i == 0 {
			if n.ReachableFrom[nodes[1]] != "" {
				q.Address = n.ReachableFrom[nodes[1]]
			}
			if t.Policy.ReverseAddress != "" {
				q.Address = t.Policy.ReverseAddress
			}
		}
		if network != nil {
			who, ok := network.member(node)
			if !ok {
				b.reject("network")
			}
			q.Bind, q.Address, q.Source = who.Local.String(), who.Local.String(), who.Local.String()
			if i > 0 {
				from, to := nodes[i-1], node
				if p.Reverse {
					from, to = to, from
				}
				good := false
				for _, edge := range network.Edges {
					if edge.From != from || edge.To != to || edge.PlainRelay != spec.GOSTWireGuardCarrier(t.Carrier) {
						continue
					}
					for _, port := range edge.Ports {
						v := int(port)
						if v < 1024 || c.blockedPorts[to][v] || local != nil && q.Port != v {
							continue
						}
						q.Port = v
						good = true
						break
					}
					if good {
						break
					}
				}
				if !good {
					b.reject("private_port")
				}
			}
		} else if t.WireGuard != "" {
			// Local profiles are checked on every endpoint. Their private
			// peer addresses must be approved by the same local files.
			if local == nil {
				b.reject("network")
			} else {
				q = local.Nodes[i]
			}
		}
		target := node
		if p.Reverse && i == 1 {
			target = nodes[0]
		}
		if c.blockedPorts[target][q.Port] || i == len(nodes)-1 && c.blockedPorts[node][p.Sink] {
			b.reject("conflict")
		}
		p.Nodes = append(p.Nodes, q)
	}
	b.Path = p
	if p.Validate() != nil {
		b.reject("address")
	}
	authorities := map[string]string{}
	for _, node := range nodes {
		book := c.policies[node]
		authorities[node] = book.Authority
		if book.Authority == "" || book.Manifest.State != "ready" || !slices.ContainsFunc(book.Manifest.Policy.Carriers, func(path spec.CarrierPath) bool { return path.Digest() == p.Digest() }) {
			b.Approved = false
		}
	}
	b.Signature = memberHash([]any{t, p, b.version, transport, stream.Version, stream.SHA, authorities})
	return b
}
func (c *carrierCatalog) branches() []carrierBranch {
	var out []carrierBranch
	seen := map[string]bool{}
	add := func(t spec.Template, nodes []string) {
		key := memberHash([]any{t.ID, nodes})
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, c.branch(t, nodes))
	}
	for _, t := range c.cur.Catalog.Templates {
		if t.Driver == "native" && t.WireGuard != "" {
			if g := c.wg.Networks[t.WireGuard]; g != nil {
				for _, p := range t.Paths {
					for _, edge := range g.Edges {
						if !edge.PlainRelay && edge.From == p.Entry {
							add(t, []string{edge.From, edge.To})
						}
					}
				}
			}
			continue
		}
		if t.Driver != "gost" && !spec.FXPDriver(t.Driver) && t.StreamProfile == "" {
			continue
		}
		for _, ids := range planner.CarrierBranches(t) {
			add(t, ids)
		}
	}
	for key, g := range c.wg.Networks {
		t := spec.Template{ID: "wg-test-" + memberHash(key)[:16], Name: key, Driver: "native", Protocol: "both", WireGuard: key}
		for _, edge := range g.Edges {
			if !edge.PlainRelay {
				add(t, []string{edge.From, edge.To})
			}
		}
	}
	slices.SortFunc(out, func(a, b carrierBranch) int { return strings.Compare(a.ID, b.ID) })
	return out
}
