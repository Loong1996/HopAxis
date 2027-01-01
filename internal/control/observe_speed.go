package control

import (
	"database/sql"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type speedInput struct {
	Exit      string             `json:"exit,omitempty"`
	RelayPath int                `json:"relay_path,omitempty"`
	Load      *spec.SpeedProfile `json:"load,omitempty"`
}

type speedEdge struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Endpoint  string `json:"endpoint"`
	ProbePort int    `json:"probe_port"`
	External  int    `json:"external_port,omitempty"`
	Verified  bool   `json:"verified,omitempty"`
}

type speedSummary struct {
	speedInput
	Cancelled bool        `json:"cancelled,omitempty"`
	Live      bool        `json:"live"`
	Bytes     int         `json:"bytes_per_direction"`
	Mbps      float64     `json:"mbps"`
	Path      []speedEdge `json:"path"`
}

// V1 participants must also acknowledge the same assignment at dispatch.
// Keep the binding private even when a legacy Node cannot interpret it.
type speedAssignment struct {
	Generation int64
	Operation  string
	Revision   int64
}

func isSpeed(kind string) bool {
	return kind == "tcp-rate" || kind == "udp-rate" || kind == "tcp-chain-rate" || kind == "udp-chain-rate"
}

// Clone before substituting the chosen exit. Via can also have a vendor
// suffix, which is never considered a managed edge.
func selectedSpeedRoute(route spec.Route, options speedInput, ids map[string]spec.Listener) (spec.Route, error) {
	deny := problem(422, "测速只允许选择当前入口已配置的自管中转路径和出口")
	if options.RelayPath < 0 || options.RelayPath > len(route.RelayPaths) {
		return route, deny
	}
	if options.RelayPath > 0 {
		branch := route.RelayPaths[options.RelayPath-1]
		route.ListenerIDs, route.Via, route.Exits = branch.ListenerIDs, branch.Via, branch.Exits
	}
	n := len(route.ListenerIDs)
	if n < 2 || len(route.Via) < n-1 {
		return route, problem(400, "测速仅允许线路中相邻的自管节点")
	}
	if options.Exit != "" {
		index := slices.IndexFunc(route.Exits, func(x spec.ExitBranch) bool { return x.NodeID == options.Exit })
		if index < 0 {
			return route, deny
		}
		branch := route.Exits[index]
		if branch.Endpoint == "" || ids[branch.ListenerID].NodeID != branch.NodeID {
			return route, deny
		}
		if len(branch.ListenerIDs) != 0 {
			if len(branch.ListenerIDs) != n || len(branch.Via) != n-1 || branch.ListenerIDs[0] != route.ListenerIDs[0] || branch.ListenerIDs[n-1] != branch.ListenerID {
				return route, deny
			}
			route.ListenerIDs, route.Via = branch.ListenerIDs, branch.Via
		} else {
			route.ListenerIDs = slices.Clone(route.ListenerIDs)
			route.Via = slices.Clone(route.Via)
			route.ListenerIDs[n-1], route.Via[n-2] = branch.ListenerID, branch.Endpoint
		}
	}
	seen := make(map[string]bool)
	for i, id := range route.ListenerIDs {
		l, ok := ids[id]
		if !ok || id == "" || l.NodeID == "" || seen[l.NodeID] || !l.SpeedAllowed() ||
			i == 0 && (l.Role != "entry" || l.NodeID != route.Entry || l.ServiceID != route.ServiceID) ||
			i > 0 && l.Role != "transit" && !(l.GroupReceiver && l.Role == "entry" && ids[route.ListenerIDs[i-1]].StageEndpoint(id, route.Via[i-1])) {
			return route, deny
		}
		seen[l.NodeID] = true
		if i > 0 && !ids[route.ListenerIDs[i-1]].SpeedEndpoint(id, route.Via[i-1]) {
			return route, deny
		}
	}
	return route, nil
}

func speedPeer(n spec.Node) (string, error) {
	ip := n.EgressIP
	if ip == "" {
		ip = n.Address
	}
	peer, err := netip.ParseAddr(ip)
	if err != nil || peer.Zone() != "" || peer.Is4In6() || (!peer.IsGlobalUnicast() && !peer.IsLoopback()) {
		return "", problem(409, fmt.Sprintf("请为节点 %s 填写实际出口 IP", n.ID))
	}
	return peer.String(), nil
}

// Select only sources from this directed edge, not the union on a shared
// transit listener. Both the last committed plan and the live listener must
// permit each address. An explicit source continues to take precedence.
func measurementPeers(tx *sql.Tx, cur snapshot, from, to spec.Node, dst, active spec.Listener, endpoint string, udp bool) ([]string, error) {
	var peers []string
	add := func(ip string) {
		if len(peers) < spec.MaxIXSources && dst.SpeedSource(ip) && active.SpeedSource(ip) && !slices.Contains(peers, ip) {
			peers = append(peers, ip)
		}
	}
	if from.EgressIP != "" {
		add(from.EgressIP)
	} else {
		host, _, err := net.SplitHostPort(endpoint)
		if err != nil {
			return nil, err
		}
		k := planner.IXSourceKey(from, to, host)
		ips := cur.Plan.IXSources[k]
		if len(ips) > 0 {
			book, err := ixLoad(tx)
			if err != nil {
				return nil, err
			}
			rec := book[k]
			if ixBound(tx, rec, map[string]string{}) {
				preferred := rec.TCP
				if udp {
					preferred = rec.UDP
				}
				for _, p := range preferred {
					if slices.Contains(ips, p.IP) {
						add(p.IP)
					}
				}
				for _, v := range rec.Peer {
					if slices.Contains(ips, v) {
						add(v)
					}
				}
			}
			for _, v := range rec.DNS {
				if slices.Contains(ips, v) {
					add(v)
				}
			}
		}
		if ip, err := speedPeer(from); err == nil {
			add(ip)
		}
	}
	if len(peers) == 0 {
		return nil, problem(409, fmt.Sprintf("节点 %s 未确认相邻来源 %s，请先核验中转来源", to.ID, from.ID))
	}
	return peers, nil
}

func speedPort(cur snapshot, n spec.Node, src string, dst spec.Listener, endpoint string, port int) error {
	if port < 1024 || port > 65535 || port == dst.Port {
		return problem(409, fmt.Sprintf("节点 %s 未上报可用的测速端口，请检查版本或本机授权", n.ID))
	}
	host := n.Address
	if override := n.ReachableFrom[src]; override != "" {
		host = override
	}
	external := dst.Port
	conflict := problem(409, fmt.Sprintf("节点 %s 的测速端口与业务监听或 NAT 映射冲突，请使用空闲的专用端口", n.ID))
	for _, m := range n.NAT {
		if m.Port == dst.Port {
			external = m.External
		}
		if m.Port != m.External && (m.External == port || m.Port == port && (m.External < 1024 || m.External > 65535)) {
			return conflict
		}
	}
	if host == "" || external < 1 || endpoint != net.JoinHostPort(host, strconv.Itoa(external)) {
		return problem(409, "测速下一跳与登记节点的已配置连接地址不一致")
	}
	for _, l := range cur.Plan.Listeners {
		if l.NodeID == n.ID && l.Port == port {
			return conflict
		}
	}
	return nil
}

func speedPaused(st spec.NodeStatus, service string) bool {
	return st.Limits != nil && slices.ContainsFunc(st.Limits.Entries, func(v spec.LimitUsage) bool { return v.ServiceID == service && v.Paused != "" })
}

func (run *probeRun) configureSpeed(tx *sql.Tx, cur snapshot, route spec.Route, ids map[string]spec.Listener, options speedInput) error {
	in := run.Summary.probeInput
	volume, bps, e := options.Load.Budget(in.Kind)
	if e != nil {
		return problem(400, e.Error())
	}
	if options.Load.Extended() {
		run.Summary.Expires = run.Summary.Created.Add(options.Load.Lease(30 * time.Second))
	}
	route, e = selectedSpeedRoute(route, options, ids)
	if e != nil {
		return e
	}
	chain := strings.HasSuffix(in.Kind, "-chain-rate")
	begin, end := in.Hop, in.Hop+1
	if chain {
		begin, end = 0, len(route.ListenerIDs)-1
	}
	if begin < 0 || begin >= len(route.ListenerIDs)-1 || end >= len(route.ListenerIDs) || chain && in.Hop != 0 {
		return problem(400, "请选择有效的自管区段，整链测速请从入口开始")
	}
	participants := make([]string, 0, end-begin+1)
	for i := begin; i <= end; i++ {
		participants = append(participants, ids[route.ListenerIDs[i]].NodeID)
	}
	if err := featureCheck(tx, "speed", participants...); err != nil {
		return err
	}
	speed := &speedSummary{speedInput: options, Live: true, Bytes: volume, Mbps: float64(bps) * 8 / 1e6}
	if len(route.Exits) > 0 {
		run.ExitListener = route.ListenerIDs[len(route.ListenerIDs)-1]
		speed.Exit = ids[run.ExitListener].NodeID
	}
	if begin > 0 {
		entry, err := status(tx, in.Entry)
		if err != nil {
			return err
		}
		if speedPaused(entry, in.ServiceID) {
			return problem(409, "线路因额度或期限暂停，已取消测速")
		}
	}
	run.Summary.Speed = speed
	// Build from the tail so each receiver has one private upstream key and
	// each relay has a separate downstream key. No keys enter speedSummary.
	var downstream spec.ProbeCommand
	for i := end; i >= begin; i-- {
		l := ids[route.ListenerIDs[i]]
		n, ok := getNode(cur.Catalog, l.NodeID)
		if !ok {
			return problem(422, "参与测速的自管节点未登记")
		}
		st, err := status(tx, l.NodeID)
		if err != nil {
			return err
		}
		if !st.Enrolled || !st.Online || st.Diverged || st.Error != "" || st.Resources == nil {
			return problem(409, fmt.Sprintf("节点 %s 未连接、版本不符或尚未上报监控能力", l.NodeID))
		}
		if speedPaused(st, in.ServiceID) {
			return problem(409, "线路因额度或期限暂停，已取消测速")
		}
		if options.Load.Extended() && (!st.Resources.Speed || !slices.Contains(st.Drivers, spec.LongSpeedFeature)) {
			return problem(409, "超过 5 秒需升级全部测速节点，或缩短每方向时长")
		}
		if chain && !st.Resources.Chain {
			return problem(409, "请先升级所有参与节点以支持整链测速")
		}
		speed.Live = speed.Live && st.Resources.Speed
		a, err := read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", l.NodeID)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(a.Listeners, func(x spec.Listener) bool {
			return x.ID == l.ID && x.NodeID == l.NodeID && x.Role == l.Role && x.Port == l.Port && x.Bind == l.Bind && x.SpeedAllowed()
		})
		if index < 0 || a.Generation <= 0 || a.Operation == "" ||
			(st.Resources.Speed || st.Revision != 0) && st.Revision != a.Revision ||
			(st.Resources.Speed || st.Resources.AppliedGeneration != 0) && st.Resources.AppliedGeneration != a.Generation {
			return problem(409, fmt.Sprintf("请等待节点 %s 应用并上报当前配置", l.NodeID))
		}
		active := a.Listeners[index]
		binding := spec.SpeedBinding{Generation: a.Generation, Operation: a.Operation, Profile: options.Load}
		cmd := spec.ProbeCommand{ID: identity.Random(), Kind: in.Kind, ListenerID: l.ID, Expires: run.Summary.Expires, Speed: &binding}
		var target string
		if i < end {
			binding.NextListener = route.ListenerIDs[i+1]
			if !active.SpeedEndpoint(binding.NextListener, downstream.Endpoint) {
				return problem(409, "测速下一跳与节点已下发的监听不匹配")
			}
			target = ids[binding.NextListener].NodeID
			cmd.Endpoint = downstream.Endpoint
			if slices.Contains(st.Drivers, spec.PathProbeFeature) {
				cmd.DialIP, cmd.DialFamily = downstream.DialIP, downstream.DialFamily
			}
			if i == begin {
				cmd.Port, cmd.Secret = downstream.Port, downstream.Secret
			} else {
				cmd.NextPort, cmd.NextSecret = downstream.Port, downstream.Secret
			}
		}
		if i > begin {
			src := ids[route.ListenerIDs[i-1]]
			origin, ok := getNode(cur.Catalog, src.NodeID)
			if !ok {
				return problem(422, "测速来源未登记")
			}
			target = src.NodeID
			cmd.Receive = true
			cmd.Port = st.Resources.ProbePort
			endpoint := route.Via[i-1]
			peers, err := measurementPeers(tx, cur, origin, n, l, active, endpoint, strings.HasPrefix(in.Kind, "udp"))
			if err != nil {
				return err
			}
			path, err := run.paths.plan(tx, cur, origin, n, l, endpoint, st, peers, strings.HasPrefix(in.Kind, "udp"))
			if err != nil {
				return err
			}
			cmd.Port, cmd.IXLease = path.local, path.lease
			cmd.Peer = peers[0]
			if slices.Contains(st.Drivers, spec.RouteProbeFeature) {
				binding.ExtraPeers = peers[1:]
			}
			cmd.Secret = identity.Random() + identity.Random()
			downstream = spec.ProbeCommand{DialIP: path.ip, DialFamily: path.family, Port: path.external, Secret: cmd.Secret, Endpoint: endpoint}
			speed.Path = append(speed.Path, speedEdge{From: src.NodeID, To: n.ID, Endpoint: endpoint, ProbePort: cmd.Port, External: path.external, Verified: path.lease != ""})
		}
		run.Versions = append(run.Versions, speedAssignment{Generation: a.Generation, Operation: a.Operation, Revision: a.Revision})
		run.Commands = append(run.Commands, cmd)
		run.Summary.Steps = append(run.Summary.Steps, probeStep{Node: l.NodeID, Target: target, Receiver: cmd.Receive, Relay: cmd.NextPort != 0, Result: spec.ProbeResult{ID: cmd.ID, Status: "pending"}})
	}
	slices.Reverse(speed.Path)
	if !speed.Live {
		if options != (speedInput{}) {
			return problem(409, "自定义负载和分支测速需所有参与节点升级，旧节点仅支持默认路径与固定负载")
		}
		for i := range run.Commands {
			run.Commands[i].Speed = nil
		}
	}
	return nil
}

func (run *probeRun) speedDispatch(i int, r spec.Report, reply *spec.Reply) bool {
	if i >= len(run.Versions) {
		return false
	}
	v := run.Versions[i]
	c := run.Commands[i]
	st := r.Status
	return reply.Target == nil && st.Error == "" && !st.Diverged && st.Resources != nil &&
		r.Applied == v.Generation && r.Operation == v.Operation &&
		(c.Speed == nil || st.Resources.Speed && st.Resources.AppliedGeneration == v.Generation && st.Revision == v.Revision) &&
		(!c.ExtendedSpeed() || slices.Contains(st.Drivers, spec.LongSpeedFeature)) &&
		(c.Speed == nil || len(c.Speed.ExtraPeers) == 0 || slices.Contains(st.Drivers, spec.RouteProbeFeature)) &&
		(!c.Receive || c.IXLease == "" && st.Resources.ProbePort == c.Port || c.IXLease != "" && st.Resources.ProbePort != 0 && slices.Contains(st.Drivers, spec.AutoPortFeature) && slices.Contains(st.Drivers, spec.PathProbeFeature)) && !speedPaused(st, run.Summary.ServiceID) &&
		(!strings.HasSuffix(c.Kind, "-chain-rate") || st.Resources.Chain) &&
		(c.Speed == nil || !slices.Contains(reply.BlockedRelays, c.Speed.NextListener))
}

// Accept retransmissions but never replace a curve with a shorter or
// rewritten prefix, nor let a legacy report supply unbounded sample data.
func validSpeedResult(c spec.ProbeCommand, prev, x spec.ProbeResult) bool {
	if !isSpeed(c.Kind) {
		return x.Upload == nil && x.Download == nil && x.Status != "running"
	}
	if x.Attempts != 0 || x.Received != 0 || x.Average != 0 || x.Min != 0 || x.Max != 0 ||
		c.Receive && c.NextPort == 0 && x.Download != nil || !c.Receive && x.Upload != nil {
		return false
	}
	if c.Speed == nil {
		return x.Status != "running" && (x.Upload == nil || len(x.Upload.Samples) == 0) && (x.Download == nil || len(x.Download.Samples) == 0)
	}
	if c.Receive && prev.Status == "pending" && x.Status != "ready" && x.Status != "failed" {
		return false
	}
	volume, _, err := c.Speed.Profile.Budget(c.Kind)
	if err != nil || x.Status != "failed" && x.Error != "" || x.Status == "ready" && (x.Upload != nil || x.Download != nil || prev.Status == "running") ||
		x.Status == "running" && x.Upload == nil && x.Download == nil ||
		x.Status == "done" && (c.Receive && x.Upload == nil || (!c.Receive || c.NextPort != 0) && x.Download == nil) {
		return false
	}
	udp := strings.HasPrefix(c.Kind, "udp-")
	limit := c.Speed.Profile.Lease(30 * time.Second)
	valid := func(old, v *spec.Throughput) bool {
		if v == nil {
			return old == nil || x.Status == "failed"
		}
		if len(v.Samples) == 0 || len(v.Samples) > spec.MaxSpeedSamples || v.Bytes <= 0 || v.Bytes > int64(volume) ||
			v.Seconds <= 0 || v.Seconds > limit.Seconds() || v.Mbps <= 0 || v.Loss < 0 || v.Loss > 100 || v.Jitter < 0 || v.Jitter > 30000 ||
			math.Abs(v.Mbps-float64(v.Bytes)*8/v.Seconds/1e6) > 0.000001 {
			return false
		}
		if old != nil && (len(old.Samples) > len(v.Samples) || !slices.Equal(old.Samples, v.Samples[:len(old.Samples)])) {
			return false
		}
		var last spec.SpeedSample
		for _, p := range v.Samples {
			if p.ElapsedUS <= last.ElapsedUS || p.ElapsedUS > limit.Microseconds() || p.Bytes <= last.Bytes || udp && p.Bytes%spec.SpeedPacketSize != 0 {
				return false
			}
			last = p
		}
		if last.Bytes != v.Bytes || math.Abs(float64(last.ElapsedUS)-v.Seconds*1e6) > 1.01 {
			return false
		}
		if !udp {
			return v.Loss == 0 && v.Jitter == 0 && (x.Status != "done" || v.Bytes == int64(volume))
		}
		return x.Status != "done" || math.Abs(v.Loss-100*float64(int64(volume)-v.Bytes)/float64(volume)) <= 0.000001
	}
	return valid(prev.Upload, x.Upload) && valid(prev.Download, x.Download)
}

func init() {
	register(module{App: "observe", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "POST /observe/speed/stop", s.stopSpeed)
	}})
}

func (s *Server) stopSpeed(r *http.Request) (any, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if r.URL.RawQuery != "" || in.ID == "" || len(in.ID) > 96 {
		return nil, problem(400, "请指定单次测速编号")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var stopped bool
	err := s.db.Update(func(tx *sql.Tx) error {
		run, e := expireProbe(tx, time.Now().UTC())
		if e != nil {
			return e
		}
		if run.Summary.ID != in.ID || run.Summary.Speed == nil || !isSpeed(run.Summary.Kind) {
			return nil
		}
		run.Summary.Speed.Cancelled = true
		run.settle("管理员已停止本次测速")
		if e = run.persist(tx); e != nil {
			return e
		}
		for _, step := range run.Summary.Steps {
			persist.Notify(tx, "task", step.Node)
		}
		stopped = true
		return audit(tx, "admin", "observe_speed_stop", in.ID)
	})
	if err == nil && !stopped {
		return nil, problem(409, "测速已结束或任务已变更")
	}
	return map[string]bool{"cancelled": stopped}, err
}
