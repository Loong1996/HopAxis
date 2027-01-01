package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var errTraceProof = problem(409, "下一跳尚未通过相邻节点核验，请先核验域名与端口")

const traceGrantKey = "observe/trace-grant-v1"

type tracePair struct {
	Input                      probeInput
	Revision                   int64
	Source, Listener, Endpoint string
	Binding                    spec.TraceBinding
	PeerOperation              string
}
type traceGrant struct {
	Pair   tracePair
	Digest string
	Until  time.Time
}

func isTrace(kind string) bool { return kind == "traceroute" || kind == "mtr" }

// Derive the pair only from the committed route. Via may contain a final
// vendor endpoint, so its length alone conveys no permission.
func resolveTrace(tx *sql.Tx, cur snapshot, in probeInput, paths ...pathProofs) (tracePair, error) {
	var pair tracePair
	deny := problem(422, "路由诊断仅允许固定线路上相邻的两台已登记自管节点")
	i := slices.IndexFunc(cur.Plan.Routes, func(r spec.Route) bool { return r.ServiceID == in.ServiceID && r.Entry == in.Entry })
	if !isTrace(in.Kind) || i < 0 {
		return pair, deny
	}
	route := cur.Plan.Routes[i]
	h := in.Hop
	if h < 0 || h >= len(route.ListenerIDs)-1 || h >= len(route.Via) {
		return pair, deny
	}
	var src, dst spec.Listener
	for _, l := range cur.Plan.Listeners {
		switch l.ID {
		case route.ListenerIDs[h]:
			src = l
		case route.ListenerIDs[h+1]:
			dst = l
		}
	}
	if src.ID == "" || dst.ID == "" || src.NodeID == dst.NodeID || dst.Role != "transit" || dst.WireGuard != "" || dst.Strategy != "" ||
		(h == 0 && (src.Role != "entry" || src.NodeID != in.Entry || src.ServiceID != in.ServiceID)) || (h > 0 && src.Role != "transit") ||
		(len(route.Exits) > 0 && (h != 0 || len(src.RelayChain) == 0 || !dst.RelayHop)) {
		return pair, deny
	}
	if e := featureCheck(tx, "trace", src.NodeID, dst.NodeID); e != nil {
		return pair, e
	}
	target := src.TraceEndpoint(dst.ID)
	if target == "" {
		return pair, deny
	}
	n, ok := getNode(cur.Catalog, dst.NodeID)
	if !ok {
		return pair, deny
	}
	origin, ok := getNode(cur.Catalog, src.NodeID)
	if !ok {
		return pair, deny
	}
	host := n.Address
	if alt := n.ReachableFrom[src.NodeID]; alt != "" {
		host = alt
	}
	port := dst.Port
	for _, m := range n.NAT {
		if m.Port == port {
			port = m.External
			break
		}
	}
	if host == "" || port < 1 || port > 65535 || target != route.Via[h] || target != net.JoinHostPort(host, strconv.Itoa(port)) {
		return pair, problem(422, "下一跳不符合已部署的相邻节点地址或端口")
	}
	ip, parseErr := netip.ParseAddr(host)
	literal := parseErr == nil
	if literal && (!ip.IsGlobalUnicast() || ip.Is4In6() || ip.Zone() != "") {
		return pair, deny
	}
	var proof pathProofs
	if len(paths) > 0 {
		proof = paths[0]
	}
	modern := false
	pair = tracePair{Input: in, Revision: cur.Revision, Source: src.NodeID, Listener: src.ID, Endpoint: target,
		Binding: spec.TraceBinding{Node: dst.NodeID, Listener: dst.ID}}
	for _, l := range []spec.Listener{src, dst} {
		st, e := status(tx, l.NodeID)
		if e != nil {
			return pair, e
		}
		if !st.Enrolled || !st.Online || st.Diverged || st.Error != "" || st.Resources == nil {
			return pair, problem(409, "参与诊断的节点需已登记、在线且运行正常")
		}
		if st.Limits != nil {
			for _, u := range st.Limits.Entries {
				if u.ServiceID == in.ServiceID && u.Paused != "" {
					return pair, problem(409, "线路已暂停")
				}
			}
		}
		a, e := read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", l.NodeID)
		if e != nil {
			return pair, e
		}
		if a.Generation <= 0 || a.Operation == "" || st.Revision != a.Revision || st.Resources.AppliedGeneration != a.Generation ||
			!slices.ContainsFunc(a.Listeners, func(v spec.Listener) bool {
				return v.ID == l.ID && v.NodeID == l.NodeID && v.Role == l.Role && v.Port == l.Port &&
					v.WireGuard == "" && (l.ID != src.ID || v.TraceEndpoint(dst.ID) == target)
			}) {
			return pair, problem(409, "请等待两台节点应用并上报当前配置")
		}
		if l.ID == src.ID {
			modern = slices.Contains(st.Drivers, spec.PathProbeFeature)
			tools := st.Resources.LinuxTools
			if tools == nil || !tools.TraceEnabled || !tools.Builtin && ((in.Kind == "traceroute" && !tools.Traceroute) || (in.Kind == "mtr" && !tools.MTR)) {
				return pair, problem(409, "发起节点未启用路由诊断或缺少对应系统工具")
			}
			pair.Binding.Generation = a.Generation
			pair.Binding.Operation = a.Operation
		} else {
			if !literal || !slices.Contains(st.Resources.Addresses, ip.String()) {
				if !modern {
					return pair, problem(409, "请升级发起节点以支持域名与映射入口诊断")
				}
				addresses := traceAddresses(proof, tx, origin, n, host, st, dst.Bind)
				if addresses == "" || literal && !slices.Contains(strings.Split(addresses, ","), ip.String()) {
					return pair, errTraceProof
				}
				pair.Binding.Addresses = addresses
			}
			pair.PeerOperation = a.Operation
		}
	}
	return pair, nil
}

func (s *Server) observeAuthorize(r *http.Request) (any, error) {
	var req struct {
		probeInput
		Revision int64 `json:"revision"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if r.URL.RawQuery != "" || !isTrace(req.Kind) {
		return nil, problem(400, "只能授权指定的路由诊断类型")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	token := identity.Random()
	until := time.Now().UTC().Add(time.Minute)
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" || cur.Revision != req.Revision {
			return problem(409, "线路配置有变，请刷新后重新授权")
		}
		pair, e := resolveTrace(tx, cur, req.probeInput, s.ix.links)
		if e != nil {
			return e
		}
		if e = persist.Save(tx, traceGrantKey, traceGrant{pair, identity.Hash(token), until}); e != nil {
			return e
		}
		return audit(tx, "admin", "observe_authorize", fmt.Sprintf("%s %s/%s %s -> %s #%d", req.Kind, req.ServiceID, req.Entry, pair.Source, pair.Binding.Node, cur.Revision))
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"grant": token, "expires": until}, nil
}

func startTrace(tx *sql.Tx, cur snapshot, in probeInput, token string, now time.Time, paths ...pathProofs) (probeRun, error) {
	var g traceGrant
	var run probeRun
	e := persist.Load(tx, traceGrantKey, &g)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return run, e
	}
	deny := problem(403, "请先为当前区段和诊断类型完成一次性管理员授权")
	if token == "" || !now.Before(g.Until) || g.Pair.Input != in || g.Pair.Revision != cur.Revision || !identity.Matches(g.Digest, identity.Hash(token)) {
		return run, deny
	}
	p, e := resolveTrace(tx, cur, in, paths...)
	if e != nil {
		return run, e
	}
	if p != g.Pair {
		return run, deny
	}
	if e = persist.Save(tx, traceGrantKey, traceGrant{}); e != nil {
		return run, e
	}
	cmd := spec.ProbeCommand{ID: identity.Random(), Kind: in.Kind, ListenerID: p.Listener, Endpoint: p.Endpoint, Trace: &p.Binding, Expires: now.Add(30 * time.Second)}
	run.Commands = []spec.ProbeCommand{cmd}
	run.Summary = probeSummary{probeInput: in, ID: identity.Random(), Revision: cur.Revision, Created: now, Expires: cmd.Expires,
		Steps: []probeStep{{Node: p.Source, Target: p.Binding.Node, Result: spec.ProbeResult{ID: cmd.ID, Status: "pending"}}}}
	return run, nil
}

func checkTraceDispatch(tx *sql.Tx, s probeSummary, c spec.ProbeCommand, r spec.Report, paths ...pathProofs) error {
	cur, e := current(tx)
	if e != nil {
		return e
	}
	p, e := resolveTrace(tx, cur, s.probeInput, paths...)
	if e != nil {
		return e
	}
	if p.Source != r.Status.ID || p.Listener != c.ListenerID || p.Endpoint != c.Endpoint || p.Binding != *c.Trace ||
		r.Applied != p.Binding.Generation || r.Operation != p.Binding.Operation || c.Kind != s.Kind {
		return problem(409, "路由诊断授权失效")
	}
	return nil
}

func validTraceResult(c spec.ProbeCommand, x *spec.ProbeResult) bool {
	if c.Trace == nil {
		return x.Output == ""
	}
	if x.Upload != nil || x.Download != nil || x.Attempts != 0 || x.Received != 0 || x.Min != 0 || x.Max != 0 || x.Average != 0 {
		return false
	}
	if x.Status == "failed" {
		return x.Output == ""
	}
	if strings.TrimSpace(x.Output) == "" || x.Error != "" || len(x.Output) > spec.TraceOutputLimit {
		return false
	}
	for _, ch := range x.Output {
		if ch != '\n' && ch != '\t' && (ch < 32 || ch > 126) {
			return false
		}
	}
	return true
}
