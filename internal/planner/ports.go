package planner

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type span struct{ first, last int }
type pool []span

func parsePort(raw string) (int, bool) {
	if len(raw) == 0 || len(raw) > 5 {
		return 0, false
	}
	n, err := strconv.ParseUint(raw, 10, 16)
	return int(n), err == nil && n > 0
}

// Disjoint, sorted intervals avoid expanding a 1–65535 pool for each Node.
func parsePool(raw string) (pool, error) {
	if raw == "" {
		return nil, nil
	}
	var out pool
	for part := range strings.SplitSeq(raw, ",") {
		lo, hi, ranged := strings.Cut(strings.TrimSpace(part), "-")
		if !ranged {
			hi = lo
		}
		first, ok1 := parsePort(strings.TrimSpace(lo))
		last, ok2 := parsePort(strings.TrimSpace(hi))
		if !ok1 || !ok2 || last < first {
			return nil, fmt.Errorf("端口池 %q 无效，示例 23007,23010-23020", part)
		}
		out = append(out, span{first, last})
	}
	slices.SortFunc(out, func(a, b span) int { return a.first - b.first })
	merged := out[:0]
	for _, r := range out {
		if i := len(merged) - 1; i >= 0 && r.first <= merged[i].last+1 {
			merged[i].last = max(merged[i].last, r.last)
		} else {
			merged = append(merged, r)
		}
	}
	return merged, nil
}

func (p pool) next(start int) int {
	i := sort.Search(len(p), func(i int) bool { return p[i].last >= start })
	if i == len(p) {
		return 0
	}
	return max(start, p[i].first)
}

func bandwidth(up, down int) error {
	if min(up, down) < 0 || max(up, down) > 1_000_000 {
		return fmt.Errorf("上行和下行限速范围为 0–1000000 Mbit/s，0 表示不限")
	}
	return nil
}

type node struct {
	spec.Node
	address, source netip.Addr
	ports           pool
	excluded        map[int]bool
	nat, inverse    map[int]int
	used            map[int]occupied
}

func newNode(r spec.Node) (*node, error) {
	if err := r.ValidatePrimary(); err != nil {
		return nil, err
	}
	n := &node{Node: r, excluded: make(map[int]bool), nat: make(map[int]int), inverse: make(map[int]int), used: make(map[int]occupied)}
	if err := bandwidth(r.UpMbps, r.DownMbps); err != nil {
		return nil, err
	}
	var err error
	if n.Address, err = host(r.Address); err != nil {
		return nil, err
	}
	n.address, _ = ipAddress(n.Address, false)
	n.source = n.address
	if r.EgressIP != "" {
		var ok bool
		if n.source, ok = ipAddress(r.EgressIP, false); !ok {
			return nil, fmt.Errorf("实际出口 IP 无效")
		}
	}
	if r.Bind == "" {
		n.Bind = "0.0.0.0"
		if n.address.Is6() {
			n.Bind = "::"
		}
	} else {
		ip, ok := ipAddress(r.Bind, true)
		if !ok {
			return nil, fmt.Errorf("监听地址应为本机 IP 或通配 IP")
		}
		n.Bind = ip.String()
	}
	if n.ports, err = parsePool(r.Pool); err != nil {
		return nil, err
	}
	for _, p := range r.Excluded {
		if p < 1 || p > 65535 || n.excluded[p] {
			return nil, fmt.Errorf("排除端口 %d 重复或越界", p)
		}
		n.excluded[p] = true
	}
	for _, m := range r.NAT {
		if min(m.Port, m.External) < 1 || max(m.Port, m.External) > 65535 || n.nat[m.Port] != 0 || n.inverse[m.External] != 0 {
			return nil, fmt.Errorf("NAT 映射 %d → %d 重复或越界", m.Port, m.External)
		}
		n.nat[m.Port] = m.External
		n.inverse[m.External] = m.Port
	}
	seen := map[string]bool{}
	if p := r.IXProbePort; p != 0 {
		if p < 1024 || len(n.ports) == 0 || n.invalid(p) != "" || n.external(p) < 1024 {
			return nil, fmt.Errorf("中转核验端口必须在端口池内且未排除，内外端口均须不小于 1024")
		}
		n.excluded[p] = true // dedicated, never available to a business listener or reservation
	}
	for _, name := range r.Interfaces {
		if !interfaceName.MatchString(name) || seen[name] {
			return nil, fmt.Errorf("网卡 %q 无效或重复", name)
		}
		seen[name] = true
	}
	return n, nil
}

func (n *node) external(port int) int {
	if mapped := n.nat[port]; mapped != 0 {
		return mapped
	}
	return port
}

func (n *node) endpoint(port int) string {
	return net.JoinHostPort(n.Address, strconv.Itoa(n.external(port)))
}

// An external NAT number cannot simultaneously be an implicit identity
// mapping for a different listener on this Node.
func (n *node) invalid(port int) string {
	switch {
	case port < 1 || port > 65535:
		return "端口超出 1–65535"
	case len(n.ports) > 0 && n.ports.next(port) != port:
		return "不在端口池内"
	case n.excluded[port]:
		return "已排除"
	case n.nat[port] == 0 && n.inverse[port] != 0:
		return "已作为其他 NAT 映射的对外端口"
	}
	return ""
}

type occupied struct{ tcp, udp string }

func (o occupied) conflict(proto string) string {
	if proto != "udp" && o.tcp != "" {
		return o.tcp
	}
	if proto != "tcp" && o.udp != "" {
		return o.udp
	}
	return ""
}
func (o *occupied) add(proto, ref string) {
	if proto != "udp" {
		o.tcp = ref
	}
	if proto != "tcp" {
		o.udp = ref
	}
}

type socket struct {
	host string
	port int
}

// A request selects one common local port for an entry group, or one
// independent port on a single managed transit. Reservations are never
// shared between requests — compatible transits are coalesced beforehand.
type request struct {
	cursorScope        string
	nodes              []*node
	ids                []string
	proto, description string
	fixed, preferred   int
}

// Each entry group shares one local port, but its NAT endpoints may differ.
// A disabled hold is a normal fixed reservation with no listener IDs, so it
// participates in both collision checks without creating a route or socket.
// When resuming, pin the actual entry request instead of reserving it twice.
func (inv *inventory) holdRequests(holds map[string]spec.EntryHold) ([]request, error) {
	if len(holds) == 0 {
		return nil, nil
	}
	var requests []request
	found := 0
	for i, s := range inv.services {
		h, ok := holds[s.ID]
		if !ok {
			continue
		}
		found++
		t := inv.templates[s.TemplateID]
		if h.Owner == "" || s.Owner != h.Owner || len(h.Ports) != len(t.Paths) {
			return nil, fmt.Errorf("计费线路 %s 的预留入口需要核对，请检查原授权", s.ID)
		}
		r := request{proto: t.Protocol, description: "计费线路预留 " + s.ID, fixed: s.Port}
		for _, path := range t.Paths {
			n := inv.nodes[path.Entry]
			v := h.Ports[path.Entry]
			if v.Port < 1 || v.Port > 65535 || n.endpoint(v.Port) != v.Endpoint || r.fixed != 0 && r.fixed != v.Port {
				return nil, fmt.Errorf("计费线路 %s 的预留端口或对外映射已变化", s.ID)
			}
			r.fixed = v.Port
			r.nodes = append(r.nodes, n)
		}
		if s.Disabled {
			requests = append(requests, r)
		} else {
			inv.services[i].Port = r.fixed
		}
	}
	if found != len(holds) {
		return nil, fmt.Errorf("缺少仍有端口预留的计费线路")
	}
	return requests, nil
}

func (r request) eligible(port int) error {
	for _, n := range r.nodes {
		if why := n.invalid(port); why != "" {
			return fmt.Errorf("%s 在节点 %s 的端口 %d %s", r.description, n.ID, port, why)
		}
	}
	return nil
}

// The only state that changes during fitting is the table of reservations.
// Skip entire intervals absent from another member's pool.
func (r request) common(start int) int {
	for {
		p := start
		for _, n := range r.nodes {
			p = n.ports.next(p)
			if p == 0 {
				return 0
			}
		}
		if p == start {
			return p
		}
		start = p
	}
}

type allocator struct {
	advertised map[socket]occupied
	cursor     map[string]int
}

func newAllocator(inv *inventory) *allocator {
	a := &allocator{advertised: make(map[socket]occupied), cursor: make(map[string]int)}
	for _, m := range inv.vendors {
		h, p, _ := net.SplitHostPort(m.Endpoint)
		num, _ := parsePort(p)
		key := socket{h, num}
		o := a.advertised[key]
		o.add(m.Protocol, "商家映射 "+m.ID)
		a.advertised[key] = o
	}
	return a
}

// Test the tuple on all Nodes, including NAT collisions inside one request.
func (a *allocator) fits(r request, port int) error {
	seen := map[socket]bool{}
	for _, n := range r.nodes {
		if by := n.used[port].conflict(r.proto); by != "" {
			return fmt.Errorf("%s 在节点 %s 的 %s 端口 %d 已被%s占用", r.description, n.ID, r.proto, port, by)
		}
		key := socket{n.Address, n.external(port)}
		if by := a.advertised[key].conflict(r.proto); by != "" {
			return fmt.Errorf("%s 在节点 %s 的对外地址 %s 已被%s占用", r.description, n.ID, n.endpoint(port), by)
		}
		if seen[key] {
			return fmt.Errorf("%s 多个入口共用对外地址 %s，请核对 NAT 映射", r.description, n.endpoint(port))
		}
		seen[key] = true
	}
	return nil
}

func (a *allocator) reserve(r request, port int) {
	for _, n := range r.nodes {
		local := n.used[port]
		local.add(r.proto, r.description)
		n.used[port] = local
		key := socket{n.Address, n.external(port)}
		external := a.advertised[key]
		external.add(r.proto, r.description)
		a.advertised[key] = external
	}
}

func (a *allocator) pick(r request) (int, error) {
	group := make([]string, len(r.nodes))
	for i, n := range r.nodes {
		group[i] = n.ID
	}
	key := r.proto + "/" + strings.Join(group, ",") + "/" + r.cursorScope
	p := r.common(max(1, a.cursor[key]))
	for p > 0 {
		if r.eligible(p) == nil && a.fits(r, p) == nil {
			a.cursor[key] = p + 1
			return p, nil
		}
		p = r.common(p + 1)
	}
	return 0, fmt.Errorf("%s 在节点 %s 无可用的 %s 端口，请检查端口池交集、占用、排除项和 NAT 映射", r.description, strings.Join(group, "、"), r.proto)
}

func (b *builder) allocate() error {
	a := newAllocator(b.inventory)
	var pending []request
	claim := func(r request, port int) {
		a.reserve(r, port)
		for _, id := range r.ids {
			b.listeners[id].Port = port
		}
	}
	// Protect both fixed ports and existing leases *before* any fresh
	// first-fit search. A lexicographically earlier service cannot steal
	// an older service's port when a group is edited or reordered.
	for _, r := range b.requests {
		port := r.fixed
		if port == 0 {
			for _, n := range r.nodes {
				if len(n.ports) == 0 {
					return fmt.Errorf("%s 在节点 %s 缺少自动分配所需的端口池", r.description, n.ID)
				}
			}
			if r.preferred == 0 || r.eligible(r.preferred) != nil {
				pending = append(pending, r)
				continue
			}
			port = r.preferred
		} else if err := r.eligible(port); err != nil {
			return err
		}
		if err := a.fits(r, port); err != nil {
			return err
		}
		claim(r, port)
	}
	// Fit multi-Node intersections before independent single-Node requests.
	// Stable ordering preserves the canonical service order for ties.
	slices.SortStableFunc(pending, func(a, b request) int { return len(b.nodes) - len(a.nodes) })
	for _, r := range pending {
		port, err := a.pick(r)
		if err != nil {
			return err
		}
		claim(r, port)
	}
	return nil
}

// DisjointPools permits recovery of co-located Nodes only when both
// advertised pools are explicit and there is no overlapping interval.
func DisjointPools(a, b string) bool {
	x, e := parsePool(a)
	if e != nil || len(x) == 0 {
		return false
	}
	y, e := parsePool(b)
	if e != nil || len(y) == 0 {
		return false
	}
	for _, r := range x {
		if n := y.next(r.first); n > 0 && n <= r.last {
			return false
		}
	}
	return true
}
