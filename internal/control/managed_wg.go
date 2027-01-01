package control

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const managedWGStore = "private-network/wg-v1"

type wgMember struct {
	Node     string     `json:"node"`
	Local    netip.Addr `json:"local"`
	Listen   uint16     `json:"listen"`
	Outer    netip.Addr `json:"outer,omitzero"`
	External uint16     `json:"external,omitempty"`
}
type wgEdge struct {
	From       string   `json:"from"`
	To         string   `json:"to"`
	Ports      []uint16 `json:"ports"`
	PlainRelay bool     `json:"gost_tcp,omitempty"`
}
type wgDefinition struct {
	Transport string     `json:"transport,omitempty"`
	Name      string     `json:"name"`
	MTU       int        `json:"mtu"`
	Members   []wgMember `json:"members"`
	Edges     []wgEdge   `json:"edges"`
}
type wgNodeAck struct {
	State  string `json:"state"`
	Public string `json:"public,omitempty"`
	Reason string `json:"reason,omitempty"`
	At     int64  `json:"at,omitempty"`
}
type wgNetwork struct {
	Compatibility [4]uint32 `json:"compatibility,omitzero"`
	wgDefinition
	Version uint64               `json:"version"`
	Epoch   uint64               `json:"epoch"`
	Peers   map[string]wgNodeAck `json:"peers"`
	Remove  map[string]wgNodeAck `json:"remove,omitempty"`
	Frozen  bool                 `json:"frozen,omitempty"`
}
type wgConfig struct {
	Revision uint64                `json:"revision"`
	Networks map[string]*wgNetwork `json:"networks"`
}
type wgEdit struct {
	Revision   uint64       `json:"revision"`
	Catalog    int64        `json:"catalog"`
	Action     string       `json:"action"`
	Definition wgDefinition `json:"network"`
	Confirm    bool         `json:"confirm"`
}

func loadManagedWG(db persist.DB) (wgConfig, error) {
	v := wgConfig{Networks: map[string]*wgNetwork{}}
	e := tgLoad(db, managedWGStore, &v)
	return v, e
}
func (v wgConfig) save(tx *sql.Tx) error { return persist.Save(tx, managedWGStore, v) }

func (d wgDefinition) member(id string) (wgMember, bool) {
	for _, p := range d.Members {
		if p.Node == id {
			return p, true
		}
	}
	return wgMember{}, false
}

func (g *wgNetwork) ready() bool {
	if g.Frozen || len(g.Members) == 0 {
		return false
	}
	for _, n := range g.Members {
		if g.Peers[n.Node].State != "active" {
			return false
		}
	}
	return true
}
func (cfg wgConfig) routes() spec.ManagedWGRoutes {
	if len(cfg.Networks) == 0 {
		return nil
	}
	routes := spec.ManagedWGRoutes{}
	for name, g := range cfg.Networks {
		entries := map[string]spec.ManagedWGRoute{}
		for _, n := range g.Members {
			entries[n.Node] = spec.ManagedWGRoute{Version: g.Version, Local: n.Local, Listen: n.Listen, Allowed: map[string][]uint16{}, GOST: map[string][]uint16{}}
		}
		for _, edge := range g.Edges {
			rec := entries[edge.To]
			if edge.PlainRelay {
				rec.GOST[edge.From] = edge.Ports
			} else {
				rec.Allowed[edge.From] = edge.Ports
			}
		}
		routes[name] = entries
	}
	return routes
}
func guardWGPlan(db persist.DB, plan spec.Plan) error {
	cfg, e := loadManagedWG(db)
	if e != nil {
		return e
	}
	ports := map[string]map[int]bool{}
	for _, g := range cfg.Networks {
		for _, p := range g.Members {
			if p.Listen == 0 {
				continue
			}
			if ports[p.Node] == nil {
				ports[p.Node] = map[int]bool{}
			}
			ports[p.Node][int(p.Listen)] = true
		}
	}
	for _, l := range plan.Listeners {
		if (l.Role == "entry" || l.WireGuard == "") && l.Protocol != "tcp" && ports[l.NodeID][l.Port] {
			return problem(409, "UDP 监听与托管 WireGuard 承载端口冲突")
		}
		if g := cfg.Networks[l.WireGuard]; g != nil {
			if !g.ready() || l.WGVersion != g.Version || g.Peers[l.NodeID].State != "active" {
				return problem(409, "专网未就绪或已变更，请先核对所有成员回执并重新预览")
			}
		} else if l.WGVersion != 0 {
			return problem(409, "专网已撤销，请重新预览")
		}
	}
	return nil
}
func guardWGMembers(db persist.DB, c spec.Catalog) error {
	cfg, e := loadManagedWG(db)
	if e != nil {
		return e
	}
	for _, g := range cfg.Networks {
		for _, p := range g.Members {
			v, ok := getNode(c, p.Node)
			if !ok {
				return problem(409, "删除节点前请先从托管 WireGuard 移除该成员")
			}
			if p.Listen != 0 && !wgBound(v, p.Outer) {
				return problem(409, "专网外层地址已绑定，请先调整专网或保留原有主地址")
			}
		}
	}
	return nil
}
func wgBound(n spec.Node, ip netip.Addr) bool {
	for _, s := range []string{n.Address, n.PrimaryIPv4, n.PrimaryIPv6} {
		if a, e := netip.ParseAddr(s); e == nil && a == ip {
			return true
		}
	}
	return false
}
func wgInUse(cur snapshot, name string) bool {
	for _, l := range cur.Plan.Listeners {
		if l.WireGuard == name {
			return true
		}
	}
	return false
}
func (v wgConfig) validate(db persist.DB, cur snapshot, d wgDefinition) error {
	if !slices.Contains([]string{"", "wireguard", "forwardxwg", "mimic"}, d.Transport) {
		return problem(422, "该专网模式不可用")
	}
	if !spec.WireGuardName(d.Name) || d.MTU < 1280 || d.MTU > 1420 || len(d.Members) < 2 || len(d.Members) > 64 || len(d.Edges) < 1 || len(d.Edges) > 256 {
		return problem(422, "专网需要有效名称、2–64 名成员、1–256 条授权和 1280–1420 MTU")
	}
	features, e := readFeatures(db)
	if e != nil {
		return e
	}
	used := map[netip.Addr]bool{}
	nodes := map[string]wgMember{}
	for _, p := range d.Members {
		n, ok := getNode(cur.Catalog, p.Node)
		if !ok || nodes[p.Node].Node != "" || !spec.WireGuardIP(p.Local) || used[p.Local] || p.Local.BitLen() != d.Members[0].Local.BitLen() {
			return problem(422, "请使用不同成员和同地址族、不重复的私网地址")
		}
		if err := features.allow(p.Node, "wireguard"); err != nil {
			return err
		}
		if d.Transport == "forwardxwg" || d.Transport == "mimic" {
			if err := features.allow(p.Node, d.Transport); err != nil {
				return err
			}
		}
		st, e := status(db, p.Node)
		if e != nil {
			return e
		}
		if d.Transport == "mimic" {
			if d.MTU != 1280 || p.Listen < 1024 || p.External != p.Listen {
				return problem(422, "Mimic 需要每个成员独立授权高位端口，MTU 1280，不能复用外部映射")
			}
			if !slices.Contains(st.Drivers, spec.MimicFeature) {
				return problem(409, "节点 "+p.Node+" 的 Mimic 0.7.1 缺少本机授权、专用接口、运行权限或内核支持")
			}
		}
		if d.Transport == "forwardxwg" && !slices.Contains(st.Drivers, spec.ForwardxWGFeature) {
			return problem(409, "节点 "+p.Node+" 缺少受信任的 ForwardxWG 适配组件")
		}
		if !st.Enrolled || !slices.Contains(st.Drivers, spec.ManagedWGFeature) {
			return problem(409, "节点 "+p.Node+" 尚未在本机授权托管 WireGuard")
		}
		if p.Listen != 0 {
			if p.Listen < 1024 || !wgBound(n, p.Outer) || p.Outer.Is4In6() || p.Outer.Zone() != "" || (!p.Outer.IsGlobalUnicast() && !p.Outer.IsLoopback()) {
				return problem(422, "外层须使用节点已登记的单播 IP 和高位 UDP 端口")
			}
			port := p.Listen
			for _, m := range n.NAT {
				if m.Port == int(p.Listen) {
					port = uint16(m.External)
				}
			}
			if p.External != port {
				return problem(422, "外层端口须匹配节点的原始端口或 NAT 映射")
			}
			for _, l := range cur.Plan.Listeners {
				if l.NodeID == p.Node && l.Port == int(p.Listen) && l.Protocol != "tcp" {
					return problem(409, "WireGuard 外层 UDP 与现有业务冲突")
				}
			}
		} else if p.Outer.IsValid() || p.External != 0 {
			return problem(422, "仅拨出成员无须提供外层地址和端口")
		}
		for name, g := range v.Networks {
			if name == d.Name {
				continue
			}
			if other, ok := g.member(p.Node); ok && (p.Local == other.Local || p.Listen != 0 && p.Listen == other.Listen) {
				return problem(409, "本机专网地址或 UDP 端口与其他网络冲突")
			}
		}
		nodes[p.Node] = p
		used[p.Local] = true
	}
	seen := map[[2]string]bool{}
	granted := map[string]int{}
	for _, edge := range d.Edges {
		pair := [2]string{edge.From, edge.To}
		if edge.From == edge.To || nodes[edge.From].Node == "" || nodes[edge.To].Listen == 0 || seen[pair] || len(edge.Ports) == 0 || len(edge.Ports) > 256 {
			return problem(422, "授权须逐对指定相邻成员，接收方要有 UDP 监听，且每个方向限一条授权")
		}
		seen[pair] = true
		slices.Sort(edge.Ports)
		if edge.Ports[0] == 0 || len(slices.Compact(slices.Clone(edge.Ports))) != len(edge.Ports) {
			return problem(422, "请填写各不重复的私网端口")
		}
		granted[edge.From] += len(edge.Ports)
		granted[edge.To] += len(edge.Ports)
	}
	for id := range nodes {
		if granted[id] == 0 || granted[id] > 4096 {
			return problem(422, "每个成员都需要 1–4096 个明确授权的私网端点")
		}
	}
	return nil
}

func wgChange(tx *sql.Tx, c wgEdit) (wgConfig, error) {
	var zero wgConfig
	v, e := loadManagedWG(tx)
	if e != nil {
		return zero, e
	}
	cur, e := current(tx)
	if e != nil {
		return zero, e
	}
	job, e := active(tx)
	if e != nil {
		return zero, e
	}
	name := c.Definition.Name
	if !c.Confirm || !spec.WireGuardName(name) {
		return zero, problem(422, "请确认本次专网操作")
	}
	if v.Revision != c.Revision || cur.Revision != c.Catalog || job.Job.ID != "" {
		return zero, problem(409, "专网、节点或线路版本已有变化，请刷新并重新确认")
	}
	if wgInUse(cur, name) {
		return zero, problem(409, "先停用引用此专网的业务，再编辑、轮换或撤销")
	}
	old := v.Networks[name]
	if old == nil && c.Action != "save" {
		return zero, problem(404, "专网不存在")
	}
	if old == nil && len(v.Networks) >= 128 {
		return zero, problem(422, "专网数量已达上限")
	}
	v.Revision++
	g := &wgNetwork{Version: v.Revision, Epoch: v.Revision, Peers: map[string]wgNodeAck{}, Remove: map[string]wgNodeAck{}}
	if old != nil {
		for id := range old.Peers {
			g.Remove[id] = wgNodeAck{State: "pending"}
		}
		for id := range old.Remove {
			g.Remove[id] = wgNodeAck{State: "pending"}
		}
	}
	switch c.Action {
	case "remove":
		g.Name = name
	case "rotate", "save", "retry":
		g.wgDefinition = c.Definition
		if c.Action != "save" {
			g.wgDefinition = old.wgDefinition
		}
		if e = v.validate(tx, cur, g.wgDefinition); e != nil {
			return zero, e
		}
		if c.Action == "retry" && !old.Frozen {
			g.Epoch = old.Epoch
		}
		if g.Transport == "forwardxwg" {
			if c.Action == "retry" && !old.Frozen {
				g.Compatibility = old.Compatibility
			} else {
				for i := range g.Compatibility {
					var value [2]byte
					for {
						rand.Read(value[:])
						v := uint32(binary.BigEndian.Uint16(value[:])) << 16
						if v != 0 && !slices.Contains(g.Compatibility[:i], v) {
							g.Compatibility[i] = v
							break
						}
					}
				}
			}
		}
		for _, p := range g.Members {
			g.Peers[p.Node] = wgNodeAck{State: "pending"}
			delete(g.Remove, p.Node)
		}
	default:
		return zero, problem(422, "未知专网动作")
	}
	v.Networks[name] = g
	for id := range g.Remove {
		st, e := status(tx, id)
		if e != nil {
			return zero, e
		}
		if !st.Enrolled {
			delete(g.Remove, id)
		} else {
			persist.Notify(tx, "task", id)
		}
	}
	for id := range g.Peers {
		persist.Notify(tx, "task", id)
	}
	if len(g.Remove)+len(g.Peers) == 0 {
		delete(v.Networks, name)
	}
	if err := v.save(tx); err != nil {
		return zero, err
	}
	return v, audit(tx, "admin", "wg_"+c.Action, fmt.Sprintf("%s/%d", name, g.Version))
}

// Immediately invalidate the peer set on identity revocation. Reopening
// requires a fresh administrative confirmation and new keys.
func quarantineWG(tx *sql.Tx, id string) error {
	v, e := loadManagedWG(tx)
	if e != nil {
		return e
	}
	changed := false
	for _, g := range v.Networks {
		if _, present := g.Peers[id]; !present {
			continue
		}
		changed = true
		v.Revision++
		g.Version = v.Revision
		g.Frozen = true
		for n := range g.Peers {
			g.Peers[n] = wgNodeAck{State: "pending"}
			persist.Notify(tx, "task", n)
		}
	}
	if changed {
		return v.save(tx)
	}
	return nil
}

func (g *wgNetwork) command(id string) *spec.ManagedWGCommand {
	c := &spec.ManagedWGCommand{Name: g.Name, Version: g.Version, Epoch: g.Epoch}
	if removal, ok := g.Remove[id]; ok && removal.State != "failed" {
		c.Action = "remove"
		return c
	}
	m, ok := g.member(id)
	if !ok {
		return nil
	}
	ack := g.Peers[id]
	if ack.State == "failed" || ack.State == "active" || ack.State == "blocked" {
		return nil
	}
	if g.Frozen {
		c.Action = "block"
		return c
	}
	if ack.Public == "" {
		c.Action = "prepare"
		return c
	}
	for _, v := range g.Peers {
		if v.Public == "" {
			return nil
		}
	}
	c.Action = "apply"
	c.Transport = g.Transport
	c.Compatibility = g.Compatibility
	c.MTU = g.MTU
	c.Local = m.Local
	c.Listen = m.Listen
	c.Public = ack.Public
	for _, p := range g.Members {
		if id == p.Node {
			continue
		}
		peer := spec.ManagedWGPeer{Node: p.Node, Public: g.Peers[p.Node].Public, Address: p.Local}
		for _, edge := range g.Edges {
			dial := edge.To == p.Node && edge.From == id
			accept := edge.From == p.Node && edge.To == id
			if !dial && !accept {
				continue
			}
			if dial {
				peer.Dial = edge.Ports
				peer.Endpoint = netip.AddrPortFrom(p.Outer, p.External)
			}
			if accept {
				peer.Accept = edge.Ports
			}
			if edge.PlainRelay {
				peer.Carrier = append(peer.Carrier, edge.Ports...)
			}
		}
		if len(peer.Dial)+len(peer.Accept) > 0 {
			slices.Sort(peer.Carrier)
			peer.Carrier = slices.Compact(peer.Carrier)
			c.Peers = append(c.Peers, peer)
		}
	}
	return c
}
func validWGPublic(s string) bool {
	b, e := base64.StdEncoding.Strict().DecodeString(s)
	return e == nil && len(s) == 44 && len(b) == 32 && slices.ContainsFunc(b, func(x byte) bool { return x != 0 })
}
func managedWGExchange(tx *sql.Tx, r spec.Report, out *spec.Reply) error {
	if !slices.Contains(r.Status.Drivers, spec.ManagedWGFeature) {
		return nil
	}
	out.Features = append(out.Features, spec.ManagedWGFeature)
	v, e := loadManagedWG(tx)
	if e != nil {
		return e
	}
	id := r.Status.ID
	if a := r.ManagedWG; a != nil {
		if !spec.WireGuardName(a.Name) || len(a.Public) > 44 || len(a.Reason) > 32 || !slices.Contains([]string{"prepared", "active", "failed", "removed", "blocked"}, a.State) {
			return problem(400, "专网回执格式错误")
		}
		out.ManagedWGAck = a
		if g := v.Networks[a.Name]; g != nil && g.Version == a.Version {
			ack, member := g.Peers[id]
			_, removing := g.Remove[id]
			updated := wgNodeAck{State: a.State, At: time.Now().Unix(), Public: a.Public}
			if a.State == "failed" {
				updated.Public = ""
				if !slices.Contains([]string{"closed", "static", "permission", "endpoint", "limit", "conflict", "in_use", "recovery", "start", "version", "key", "component"}, a.Reason) {
					return problem(400, "无效专网错误分类")
				}
				updated.Reason = a.Reason
			}
			switch {
			case removing && a.State == "removed":
				delete(g.Remove, id)
			case removing && a.State == "failed":
				g.Remove[id] = updated
			case member && a.State == "failed":
				g.Peers[id] = updated
			case member && g.Frozen && a.State == "blocked":
				updated.Public = ""
				g.Peers[id] = updated
			case member && !g.Frozen && (a.State == "prepared" || a.State == "active"):
				if !validWGPublic(a.Public) || ack.Public != "" && ack.Public != a.Public || a.State == "active" && ack.Public != a.Public {
					return problem(409, "请重新轮换该专网的节点公钥")
				}
				for other, rec := range g.Peers {
					if other != id && rec.Public == a.Public {
						return problem(409, "专网公钥不可复用")
					}
				}
				g.Peers[id] = updated
				if ack.Public == "" {
					for node := range g.Peers {
						if node != id {
							persist.Notify(tx, "task", node)
						}
					}
				}
			default:
				return nil
			}
			if len(g.Peers)+len(g.Remove) == 0 {
				delete(v.Networks, g.Name)
			}
			if e = v.save(tx); e != nil {
				return e
			}
		}
	}
	if out.Target != nil || out.Maintenance != nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(v.Networks)) {
		if cmd := v.Networks[name].command(id); cmd != nil {
			out.ManagedWG = cmd
			break
		}
	}
	return nil
}
func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /managed-wireguard", func(r *http.Request) (any, error) {
			var result any
			e := s.db.Update(func(tx *sql.Tx) error {
				v, e := loadManagedWG(tx)
				if e != nil {
					return e
				}
				cur, e := current(tx)
				if e != nil {
					return e
				}
				used := map[string]bool{}
				for k, g := range v.Networks {
					used[k] = wgInUse(cur, k)
					g.Compatibility = [4]uint32{}
					for id, value := range g.Peers {
						if value.Public != "" {
							value.Public = identity.Hash(value.Public)[:12]
							g.Peers[id] = value
						}
					}
				}
				result = map[string]any{"config": v, "catalog": cur.Revision, "in_use": used}
				return nil
			})
			return result, e
		})
		s.adminRoute(m, "POST /managed-wireguard", func(r *http.Request) (any, error) {
			var cmd wgEdit
			if err := decode(r, &cmd); err != nil {
				return nil, err
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			var revision uint64
			e := s.db.Update(func(tx *sql.Tx) error { v, e := wgChange(tx, cmd); revision = v.Revision; return e })
			return map[string]uint64{"revision": revision}, e
		})
	}})
}
