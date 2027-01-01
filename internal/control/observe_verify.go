package control

import (
	"database/sql"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The client chooses a segment of the very same path as the measurement.
// No address, port or connection parameters are accepted as input.
type measurementCheck struct {
	probeInput
	speedInput
	Segment  int   `json:"segment"`
	Revision int64 `json:"revision"`
	Confirm  bool  `json:"confirm"`
}

func (c measurementCheck) edge(tx *sql.Tx, cur snapshot, paths pathProofs) (planner.IXLink, error) {
	var empty planner.IXLink
	if !c.Confirm || c.Revision != cur.Revision {
		return empty, problem(409, "请刷新并确认当前路径")
	}
	var edge speedEdge
	proto := "tcp"
	if isTrace(c.Kind) {
		if c.Segment != 0 || c.speedInput != (speedInput{}) {
			return empty, problem(422, "请仅指定已部署的相邻跳数")
		}
		pair, e := resolveTrace(tx, cur, c.probeInput, paths)
		if e != nil && e != errTraceProof {
			return empty, e
		}
		edge = speedEdge{From: pair.Source, To: pair.Binding.Node, Endpoint: pair.Endpoint}
		for _, l := range cur.Plan.Listeners {
			if l.ID == pair.Binding.Listener && l.Protocol == "udp" {
				proto = "udp"
			}
		}
	} else {
		if !isSpeed(c.Kind) {
			return empty, problem(422, "请选择测速或路由诊断")
		}
		run, e := makeConfiguredRun(tx, cur, c.probeInput, time.Now(), c.speedInput, paths)
		if e != nil {
			return empty, e
		}
		path := run.Summary.Speed.Path
		if c.Segment < 0 || c.Segment >= len(path) {
			return empty, problem(422, "核验区段超出范围")
		}
		edge = path[c.Segment]
		if strings.HasPrefix(c.Kind, "udp-") {
			proto = "udp"
		}
	}
	from, a := getNode(cur.Catalog, edge.From)
	to, b := getNode(cur.Catalog, edge.To)
	host, _, err := net.SplitHostPort(edge.Endpoint)
	if !a || !b || edge.From == edge.To || err != nil || host == "" {
		return empty, problem(409, "无法核对已部署的下一跳")
	}
	// Reuse the planner's inventory of approved adjacent pairs, including
	// manually pinned sources. Never include user destinations or vendor hops.
	cat := cur.Catalog
	cat.Nodes = slices.Clone(cat.Nodes)
	for i := range cat.Nodes {
		if cat.Nodes[i].ID == from.ID {
			cat.Nodes[i].EgressIP = ""
		}
	}
	link, ok := planner.AutomaticIX(cat)[planner.IXSourceKey(from, to, host)]
	if !ok || link.From != from.ID || link.To != to.ID {
		return empty, problem(422, "仅可核验已部署的自管中转路径")
	}
	link.Protocol = proto
	return link, nil
}

func (s *Server) startMeasurementCheck(req measurementCheck) (*ixFlight, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := &s.ix
	now := time.Now().UTC()
	if x.links == nil || x.indexed != x.epoch.Load() {
		if err := s.ixIndex(); err != nil {
			return nil, err
		}
	}
	if x.manualAt.After(now) || len(x.busy) >= 16 {
		return nil, problem(429, "核验请求过于频繁")
	}
	var cur snapshot
	var link planner.IXLink
	var a, b spec.NodeStatus
	err := s.db.Update(func(tx *sql.Tx) error {
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "请先等待线路作业结束")
		}
		if cur, e = current(tx); e != nil {
			return e
		}
		if link, e = req.edge(tx, cur, x.links); e != nil {
			return e
		}
		if x.busy[link.From] != nil || x.busy[link.To] != nil {
			return problem(409, "相邻节点正在核验，请稍后刷新")
		}
		if existing := x.links[link.Key]; existing != nil && existing.manualAt.After(now) {
			return problem(429, "该路径刚刚申请过核验，请稍后再试")
		}
		if a, e = status(tx, link.From); e != nil {
			return e
		}
		if b, e = status(tx, link.To); e != nil {
			return e
		}
		if !slices.Contains(a.Drivers, spec.PathProbeFeature) || !slices.Contains(b.Drivers, spec.PathProbeFeature) {
			return problem(409, "请先升级相邻节点再核验")
		}
		if !isTrace(req.Kind) && !slices.Contains(b.Drivers, spec.AutoPortFeature) {
			return problem(409, "接收节点指定了固定测速端口，请核对本机设置")
		}
		return audit(tx, "admin", "observe.verify", link.From+" → "+link.To+" "+link.Protocol)
	})
	if err != nil {
		return nil, err
	}
	// The temporary job has its own lane. It cannot touch last-good data,
	// retry policy, or the saved and desired source sets.
	temp := &ixState{edge: link}
	if !s.startIX(cur, temp, a, b, now) {
		return nil, problem(409, "没有可核验的空闲中转端口，请检查地址池和端口映射")
	}
	existing := x.links[link.Key]
	if existing == nil {
		existing = &ixState{edge: link, proofOnlyUntil: now.Add(10 * time.Minute)}
		x.links[link.Key] = existing
	}
	if !existing.proofOnlyUntil.IsZero() {
		existing.proofOnlyUntil = now.Add(10 * time.Minute)
	}
	existing.manualAt = now.Add(10 * time.Second)
	x.manualAt = now.Add(time.Second)
	f := x.busy[link.From]
	f.measurement = make(chan bool, 1)
	return f, nil
}

func (s *Server) verifyMeasurement(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可发起相邻核验")
	}
	var req measurementCheck
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if r.URL.RawQuery != "" {
		return nil, problem(400, "核验不接受附加参数")
	}
	f, e := s.startMeasurementCheck(req)
	if e != nil {
		return nil, e
	}
	timer := time.NewTimer(24 * time.Second)
	defer timer.Stop()
	select {
	case ok := <-f.measurement:
		if ok {
			return map[string]any{"verified": true, "external_port": f.send.Port, "probe_port": f.receive.Port}, nil
		}
	case <-timer.C:
	case <-r.Context().Done():
	}
	s.mu.Lock()
	s.finishIX(f, false, time.Now())
	s.mu.Unlock()
	return nil, problem(409, "相邻端口核验未完成，请检查中转节点的空闲端口、外部映射和防火墙。原白名单保持不变。")
}
