package control

import (
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// These short-lived values are produced by the two authenticated IX
// participants. Do not persist them as permanent NAT or catalog changes.
type ixProof struct {
	at               time.Time
	from, to, id     string
	port, external   int
	addresses, peers []string
}
type pathProofs map[string]*ixState

func (p pathProofs) verified(tx *sql.Tx, from, to spec.Node, host string, lane int) (ixProof, bool) {
	link := p[planner.IXSourceKey(from, to, host)]
	if link == nil || link.edge.From != from.ID || link.edge.To != to.ID || lane < 0 || lane >= 2 {
		return ixProof{}, false
	}
	v := link.lanes[lane].proof
	if v.id == "" || time.Since(v.at) > 8*time.Minute || v.at.After(time.Now()) || len(v.addresses) != spec.IXSamples || len(v.peers) != spec.IXSamples {
		return ixProof{}, false
	}
	a, ea := streamPeerID(tx, from.ID)
	b, eb := streamPeerID(tx, to.ID)
	if ea != nil || eb != nil || a != v.from || b != v.to || a == "" || b == "" {
		return ixProof{}, false
	}
	return v, true
}

type measurePath struct {
	local, external   int
	lease, ip, family string
}

func (p pathProofs) plan(tx *sql.Tx, cur snapshot, from, to spec.Node, dst spec.Listener, endpoint string, st spec.NodeStatus, peers []string, udp bool) (measurePath, error) {
	port := st.Resources.ProbePort
	path := measurePath{local: port, external: port, family: "ipv4"}
	if strings.Contains(dst.Bind, ":") {
		path.family = "ipv6"
	}
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil {
		return path, problem(409, "无法核对已部署的下一跳")
	}
	proto := "tcp"
	lane := 0
	if udp {
		proto = "udp"
		lane = 1
	}
	if port >= 1024 && port <= 65535 && slices.Contains(st.Drivers, spec.AutoPortFeature) && slices.Contains(st.Drivers, spec.PathProbeFeature) {
		// Revalidate that the proven tuple still belongs to the same peer and
		// is free in the current plan. Only use a verified source from this edge.
		if proof, ok := p.verified(tx, from, to, host, lane); ok && proof.port >= 1024 && proof.external >= 1024 {
			local, external := 0, 0
			for offset := 0; offset < 16; offset++ {
				x, y := planner.IXProbePort(to, cur.Plan, proto, offset)
				if x == proof.port && y == proof.external {
					local, external = x, y
					break
				}
				if x == 0 || to.IXProbePort != 0 {
					break
				}
			}
			if local != 0 && !slices.ContainsFunc(cur.Plan.Listeners, func(l spec.Listener) bool { return l.NodeID == to.ID && l.Port == local }) {
				for j, peer := range proof.peers {
					if pos := slices.Index(peers, peer); pos >= 0 {
						path.local, path.external, path.lease, path.ip = local, external, proof.id, proof.addresses[j]
						peers[0], peers[pos] = peers[pos], peers[0]
						break
					}
				}
			}
		}
	}
	if path.lease == "" {
		for _, mapping := range to.NAT {
			if mapping.Port == port {
				path.external = mapping.External
			}
		}
	}
	if err = speedPort(cur, to, from.ID, dst, endpoint, path.local); err != nil {
		return path, err
	}
	check := spec.Plan{Listeners: []spec.Listener{{NodeID: to.ID, Bind: dst.Bind, Port: path.local, Role: "transit", Protocol: proto}}}
	if guardManagementListeners(tx, check) != nil {
		return path, problem(409, fmt.Sprintf("节点 %s 的测速端口与管理中继冲突", to.ID))
	}
	return path, nil
}

func traceAddresses(p pathProofs, tx *sql.Tx, from, to spec.Node, host string, st spec.NodeStatus, bind string) string {
	var allow []string
	add := func(v string) {
		a, err := netip.ParseAddr(v)
		if err != nil || a.Zone() != "" || a.Is4In6() || !a.IsGlobalUnicast() || a.Is4() == strings.Contains(bind, ":") || len(allow) >= 32 {
			return
		}
		if !slices.Contains(allow, a.String()) {
			allow = append(allow, a.String())
		}
	}
	for i := 0; i < 2; i++ {
		if proof, ok := p.verified(tx, from, to, host, i); ok {
			for _, ip := range proof.addresses {
				add(ip)
			}
		}
	}
	if len(allow) == 0 {
		for _, ip := range st.Resources.Addresses {
			add(ip)
		}
	}
	slices.Sort(allow)
	return strings.Join(allow, ",")
}

// A read-only dry run for the confirmation sheet. Never return the per-hop
// keys, source addresses, peer fingerprints, or command IDs.
func (s *Server) previewMeasurement(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可以查看测速映射")
	}
	var req struct {
		probeInput
		speedInput
		Revision *int64 `json:"revision"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if !isSpeed(req.Kind) || req.Revision == nil || r.URL.RawQuery != "" {
		return nil, problem(400, "请指定测速线路和当前配置版本")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []speedEdge
	e := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if cur.Revision != *req.Revision {
			return problem(409, "线路已变化，请重新诊断")
		}
		run, e := makeConfiguredRun(tx, cur, req.probeInput, time.Now(), req.speedInput, s.ix.links)
		if e != nil {
			return e
		}
		out = run.Summary.Speed.Path
		return nil
	})
	return map[string]any{"revision": *req.Revision, "path": out}, e
}
