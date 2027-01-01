package control

import (
	"database/sql"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const diagnoseKind = "diagnose"

type diagnosticNode struct {
	node     spec.Node
	listener spec.Listener
	applied  spec.Listener
	version  speedAssignment
	port     int
	reason   string
	udpIssue string
	status   spec.NodeStatus
}

func diagnosisNode(tx *sql.Tx, cur snapshot, l spec.Listener, service string) (diagnosticNode, error) {
	var info diagnosticNode
	n, ok := getNode(cur.Catalog, l.NodeID)
	if !ok || l.ID == "" || !l.SpeedAllowed() {
		return info, problem(422, "仅能检查已部署的正向自管线路")
	}
	st, err := status(tx, n.ID)
	if err != nil {
		return info, err
	}
	if speedPaused(st, service) {
		return info, problem(409, "线路因额度或期限暂停，已取消诊断")
	}
	info.node, info.listener = n, l
	if !st.Enrolled || !st.Online || st.Diverged || st.Error != "" || st.Resources == nil {
		info.reason = "节点未连接或未上报监控能力"
		return info, nil
	}
	a, err := read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", n.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return info, err
	}
	pos := slices.IndexFunc(a.Listeners, func(x spec.Listener) bool {
		return x.ID == l.ID && x.NodeID == l.NodeID && x.Port == l.Port && x.Driver == l.Driver && x.Role == l.Role && x.Protocol == l.Protocol && x.Bind == l.Bind && x.SpeedAllowed()
	})
	if pos < 0 || a.Operation == "" || a.Generation <= 0 || st.Revision != a.Revision || st.Resources.AppliedGeneration != 0 && st.Resources.AppliedGeneration != a.Generation {
		info.reason = "监听尚未确认"
		return info, nil
	}
	info.version = speedAssignment{Generation: a.Generation, Operation: a.Operation, Revision: a.Revision}
	info.applied = a.Listeners[pos]
	info.status = st
	info.port = st.Resources.ProbePort
	if !slices.Contains(st.Drivers, spec.RouteProbeFeature) || st.Resources.AppliedGeneration != a.Generation {
		info.udpIssue = "节点版本不支持主动 UDP 诊断，请升级后重试"
	} else if info.port < 1024 || info.port > 65535 {
		info.udpIssue = "节点未启用 UDP 诊断端口"
	}
	return info, nil
}

func (n diagnosticNode) udpBinding() *spec.DatagramBinding {
	return &spec.DatagramBinding{Operation: n.version.Operation, Generation: n.version.Generation}
}
func (run *probeRun) diagnosticStep(n diagnosticNode, mode, target string, c spec.ProbeCommand, skip string) {
	c.ID = identity.Random()
	c.Expires = run.Summary.Expires
	c.ListenerID = n.listener.ID
	step := probeStep{Node: n.node.ID, Target: target, Receiver: c.Receive, UDP: mode, Result: spec.ProbeResult{ID: c.ID, Status: "pending"}}
	if skip != "" {
		step.Result.Status, step.Result.Error = "skipped", skip
	}
	run.Summary.Steps = append(run.Summary.Steps, step)
	run.Commands = append(run.Commands, c)
	run.Versions = append(run.Versions, n.version)
}

func (run *probeRun) configureDiagnosis(tx *sql.Tx, cur snapshot, route spec.Route, ids map[string]spec.Listener) error {
	chain := make([]diagnosticNode, 0, len(route.ListenerIDs))
	visited := map[string]bool{}
	for _, id := range route.ListenerIDs {
		l := ids[id]
		if visited[l.NodeID] {
			return problem(422, "不能诊断含重复节点的路径")
		}
		visited[l.NodeID] = true
		current, err := diagnosisNode(tx, cur, l, route.ServiceID)
		if err != nil {
			return err
		}
		chain = append(chain, current)
	}
	if len(chain) == 0 || chain[0].node.ID != route.Entry || chain[0].listener.ServiceID != route.ServiceID || len(route.Via) < len(chain)-1 {
		return problem(422, "没有可核对的线路路径")
	}
	// Classify by the client-facing protocol. A UDP service may itself ride
	// a TCP tunnel. Only attempt TCP where the actual listener permits it.
	proto := chain[0].listener.Protocol
	if tun := chain[0].listener.Tunnel; tun != nil && tun.Protocol != "" {
		proto = tun.Protocol
	}
	if proto != "udp" {
		for i, n := range chain {
			target := route.Target
			if i < len(route.Via) {
				target = route.Via[i]
			}
			reason := n.reason
			if n.listener.SelfTargets != nil && i == len(chain)-1 {
				reason = "受限落地仅使用实际业务样本"
			}
			run.diagnosticStep(n, "", target, spec.ProbeCommand{Kind: "tcp", Endpoint: target}, reason)
		}
	}
	if proto != "tcp" {
		// Alternate edges never share a node. This bounds the number of
		// serial receiver leases independently of the length of the path.
		for parity := 0; parity < 2; parity++ {
			for i := parity; i < len(chain); i += 2 {
				src := chain[i]
				if i == len(chain)-1 {
					reason := firstIssue(src.reason, src.udpIssue)
					if reason == "" && (len(route.Via) != i || !src.listener.UDPDestination(route.Target) || !src.applied.UDPDestination(route.Target)) {
						reason = "非固定或受限落地仅使用实际业务样本"
					}
					b := src.udpBinding()
					b.External = true
					run.diagnosticStep(src, "target", route.Target, spec.ProbeCommand{Kind: spec.DatagramKind, Datagram: b, Endpoint: route.Target}, reason)
					continue
				}
				dst := chain[i+1]
				endpoint := route.Via[i]
				reason := firstIssue(src.reason, dst.reason, src.udpIssue, dst.udpIssue)
				if reason == "" && (!src.listener.SpeedEndpoint(dst.listener.ID, endpoint) || !src.applied.SpeedEndpoint(dst.listener.ID, endpoint)) {
					reason = "该段没有已确认的相邻监听"
				}
				var selected measurePath
				var peers []string
				if reason == "" {
					var err error
					peers, err = measurementPeers(tx, cur, src.node, dst.node, dst.listener, dst.applied, endpoint, true)
					if err != nil {
						reason = "未确认该段的允许来源，请先核验中转来源"
					} else {
						selected, err = run.paths.plan(tx, cur, src.node, dst.node, dst.listener, endpoint, dst.status, peers, true)
						if err != nil {
							reason = "相邻端口或地址不匹配，请检查 NAT 和测速端口"
						}
						if !slices.Contains(src.status.Drivers, spec.PathProbeFeature) {
							selected.ip = ""
						}
					}
				}
				if reason != "" {
					run.diagnosticStep(src, "send", dst.node.ID, spec.ProbeCommand{Kind: spec.DatagramKind}, reason)
					continue
				}
				key := identity.Random() + identity.Random()
				recv, send := dst.udpBinding(), src.udpBinding()
				recv.ExtraPeers = peers[1:]
				send.NextListener = dst.listener.ID
				send.Family = "ipv4"
				if strings.Contains(dst.listener.Bind, ":") {
					send.Family = "ipv6"
				}
				run.diagnosticStep(dst, "receive", src.node.ID, spec.ProbeCommand{Kind: spec.DatagramKind, Datagram: recv, Receive: true, Peer: peers[0], Secret: key, Port: selected.local, IXLease: selected.lease}, "")
				run.diagnosticStep(src, "send", dst.node.ID, spec.ProbeCommand{Kind: spec.DatagramKind, Datagram: send, Endpoint: endpoint, Secret: key, Port: selected.external, DialIP: selected.ip}, "")
			}
		}
	}
	run.settle("")
	return nil
}

func firstIssue(issues ...string) string {
	for _, v := range issues {
		if v != "" {
			return v
		}
	}
	return ""
}

func validDiagnostic(c spec.ProbeCommand, x spec.ProbeResult) bool {
	if x.Output != "" || x.Upload != nil || x.Download != nil || x.ID != c.ID {
		return false
	}
	if x.Status == "failed" {
		return x.Error != "" && x.Datagram == nil && x.Attempts >= 0 && x.Attempts <= 3 && x.Received == 0
	}
	if x.Error != "" {
		return false
	}
	if c.Kind == "tcp" {
		return x.Status == "done" && x.Attempts == 3 && x.Received > 0 && x.Received <= 3 && x.Min >= 0 && x.Min <= x.Average && x.Average <= x.Max && x.Max < 30000 && x.Datagram == nil
	}
	if c.Datagram == nil || x.Attempts != 0 || x.Received != 0 || x.Average != 0 || x.Min != 0 || x.Max != 0 {
		return false
	}
	if x.Status == "ready" {
		return c.Receive && x.Datagram == nil
	}
	m := x.Datagram
	if x.Status != "done" || m == nil || m.Received < 0 || m.Received > m.Sent || m.Sent > spec.DatagramCount ||
		m.Jitter < 0 || m.Jitter > 30000 || m.RTT < 0 || m.RTT > 30000 || math.IsNaN(m.Jitter) || math.IsNaN(m.RTT) {
		return false
	}
	if c.Receive {
		if m.Sent != m.Received || m.RTT != 0 || m.Verdict == "refused" {
			return false
		}
	} else if m.Sent == 0 || c.Datagram.External && (m.Sent != 1 || m.Jitter != 0) {
		return false
	}
	switch m.Verdict {
	case "reply":
		return m.Received > 0
	case "refused", "silent":
		return m.Received == 0 && m.RTT == 0 && m.Jitter == 0
	}
	return false
}

func completedMeasurement(step probeStep) bool {
	return step.Result.Status == "done" || step.Result.Status == "failed" || step.Result.Status == "skipped"
}

func (run *probeRun) diagnoseExchange(tx *sql.Tx, id string, r spec.Report, reply *spec.Reply) error {
	steps := run.Summary.Steps
	if len(steps) != len(run.Commands) || len(steps) != len(run.Versions) {
		run.settle("诊断计划不完整，已停止")
		return run.persist(tx)
	}
	for i, step := range steps {
		if step.Node != id || completedMeasurement(step) {
			continue
		}
		cmd, v, st := run.Commands[i], run.Versions[i], r.Status
		if reply.Target != nil || st.Error != "" || st.Diverged || r.Applied != v.Generation || r.Operation != v.Operation || st.Revision != v.Revision ||
			st.Resources == nil || speedPaused(st, run.Summary.ServiceID) || cmd.Datagram != nil && (!slices.Contains(st.Drivers, spec.RouteProbeFeature) ||
			st.Resources.AppliedGeneration != v.Generation || st.Resources.ProbePort == 0 || cmd.Receive && (cmd.IXLease == "" && st.Resources.ProbePort != cmd.Port || cmd.IXLease != "" && (!slices.Contains(st.Drivers, spec.AutoPortFeature) || !slices.Contains(st.Drivers, spec.PathProbeFeature))) ||
			slices.Contains(reply.BlockedRelays, cmd.Datagram.NextListener)) {
			run.settle("节点授权、监听或端口已变化，检查已停止")
			return run.persist(tx)
		}
		if cmd.Datagram != nil && cmd.Receive {
			// Do not open the temporary receiver while its sender is busy on
			// another edge. Unrelated edges in the same wave may run concurrently.
			for _, other := range steps[:i] {
				if other.Node == step.Target && !completedMeasurement(other) {
					return nil
				}
			}
		}
		if step.UDP == "send" {
			if i == 0 || steps[i-1].UDP != "receive" || steps[i-1].Node != step.Target || steps[i-1].Target != id {
				run.settle("相邻节点不匹配，已停止")
				return run.persist(tx)
			}
			dst := steps[i-1]
			if dst.Result.Status == "failed" || dst.Result.Status == "done" && (r.Probe == nil || r.Probe.ID != cmd.ID) && dst.Result.Datagram != nil && dst.Result.Datagram.Received == 0 {
				steps[i].Result.Status = "failed"
				steps[i].Result.Error = "接收节点未就绪或已超时"
				run.settle("")
				return run.persist(tx)
			}
			if dst.Result.Status != "ready" && dst.Result.Status != "done" {
				return nil
			}
		}
		if r.Probe != nil && r.Probe.ID == cmd.ID {
			x := *r.Probe
			if !validDiagnostic(cmd, x) {
				return problem(400, "线路诊断结果无效")
			}
			steps[i].Result = x
			run.settle("")
			if err := run.persist(tx); err != nil {
				return err
			}
			if !run.Summary.Finished && x.Status != step.Result.Status {
				for _, other := range steps {
					if !completedMeasurement(other) {
						persist.Notify(tx, "task", other.Node)
					}
				}
			}
			if completedMeasurement(steps[i]) {
				return nil
			}
		}
		reply.Probe = &cmd
		return nil
	}
	return nil
}
