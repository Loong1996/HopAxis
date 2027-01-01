package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const observeSchema = `
CREATE TABLE IF NOT EXISTS observe_samples(node TEXT NOT NULL,minute INTEGER NOT NULL,body BLOB NOT NULL,PRIMARY KEY(node,minute));
CREATE TABLE IF NOT EXISTS observe_tasks(id TEXT PRIMARY KEY,created INTEGER NOT NULL,active INTEGER NOT NULL,body BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS observe_active ON observe_tasks(active,created);
`

const hostHistoryMinutes = 72 * 60

type recordPoint struct {
	At     int64    `json:"at"`
	Load   *float64 `json:"load,omitempty"`
	CPU    *float64 `json:"cpu"`
	Memory *float64 `json:"memory"`
	Disk   *float64 `json:"disk"`
	TCP    *uint64  `json:"tcp"`
	UDP    *uint64  `json:"udp"`
	RX     uint64   `json:"rx"`
	TX     uint64   `json:"tx"`
}

func sampleResources(tx *sql.Tx, id string, r spec.NodeStatus, now time.Time) error {
	x := r.Resources
	if x == nil {
		return nil
	}
	for _, v := range []*float64{x.CPU, x.Memory, x.Disk} {
		if v != nil && (*v < 0 || *v > 100) {
			return problem(400, "节点资源数值无效")
		}
	}
	if len(x.Public) > 64 || len(x.Addresses) > 64 || x.ProbePort < 0 || x.ProbePort > 65535 {
		return problem(400, "节点资源信息格式错误")
	}
	for _, addresses := range [][]string{x.Public, x.Addresses} {
		for _, a := range addresses {
			ip, e := netip.ParseAddr(a)
			if e != nil || ip.Zone() != "" || len(a) > 64 {
				return problem(400, "节点网卡地址无效")
			}
		}
	}
	minute := now.Unix() / 60
	p := recordPoint{At: now.Unix(), CPU: x.CPU, Memory: x.Memory, Disk: x.Disk, TCP: x.TCP, UDP: x.UDP, RX: r.RXRate, TX: r.TXRate}
	if x.HasLoad {
		p.Load = &x.Load[0]
	}
	b, e := json.Marshal(p)
	if e != nil {
		return e
	}
	result, e := tx.Exec("INSERT OR IGNORE INTO observe_samples VALUES(?,?,?)", id, minute, b)
	if e != nil {
		return e
	}
	if n, _ := result.RowsAffected(); n > 0 {
		if _, e = tx.Exec("DELETE FROM observe_samples WHERE node=? AND minute<=?", id, minute-hostHistoryMinutes); e != nil {
			return e
		}
	}
	return nil
}

type probeInput struct {
	ServiceID string `json:"service_id"`
	Entry     string `json:"entry"`
	Kind      string `json:"kind"`
	Hop       int    `json:"hop"`
}
type probeStep struct {
	UDP      string           `json:"udp,omitempty"` // receive, send or target for one-click tests
	Node     string           `json:"node"`
	Target   string           `json:"target"`
	Receiver bool             `json:"receiver,omitempty"`
	Relay    bool             `json:"relay,omitempty"`
	Result   spec.ProbeResult `json:"result"`
}
type probeSummary struct {
	probeInput
	Speed    *speedSummary `json:"speed,omitempty"`
	ID       string        `json:"id"`
	Revision int64         `json:"revision"`
	Created  time.Time     `json:"created"`
	Expires  time.Time     `json:"expires"`
	Steps    []probeStep   `json:"steps"`
	Finished bool          `json:"finished"`
}
type probeRun struct {
	paths        pathProofs
	Quality      map[string]string `json:",omitempty"`
	ExitListener string            `json:",omitempty"`
	Versions     []speedAssignment `json:",omitempty"`
	Summary      probeSummary
	Commands     []spec.ProbeCommand
	Fingerprint  string
}

func (run *probeRun) settle(reason string) {
	shouldStop := reason != ""
	speed := isSpeed(run.Summary.Kind) && len(run.Commands) > 0 && run.Commands[0].Receive
	if speed {
		for _, st := range run.Summary.Steps {
			if st.Result.Status == "failed" {
				shouldStop = true
				reason = "对端测试未完成，已停止"
			}
		}
	}
	done := true
	for i := range run.Summary.Steps {
		x := &run.Summary.Steps[i].Result
		if x.Status == "done" || x.Status == "failed" || x.Status == "skipped" {
			continue
		}
		if shouldStop {
			x.Status = "failed"
			x.Error = reason
		} else {
			done = false
		}
	}
	run.Summary.Finished = done
	if done {
		run.Commands = nil
		run.Versions = nil
		run.ExitListener = ""
	}
}
func (run *probeRun) persist(tx *sql.Tx) error {
	b, e := json.Marshal(run)
	if e != nil {
		return e
	}
	_, e = tx.Exec("INSERT INTO observe_tasks VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET active=excluded.active,body=excluded.body", run.Summary.ID, run.Summary.Created.Unix(), !run.Summary.Finished, b)
	if e == nil && run.Summary.Finished && run.Fingerprint != "" {
		if e = run.saveLatency(tx); e == nil {
			e = run.saveQuality(tx)
		}
	}
	return e
}
func expireProbe(tx *sql.Tx, now time.Time) (probeRun, error) {
	run, e := read[probeRun](tx, "SELECT body FROM observe_tasks WHERE active=1 LIMIT 1")
	if errors.Is(e, sql.ErrNoRows) {
		return probeRun{}, nil
	}
	if e != nil {
		return probeRun{}, e
	}
	var revision int64
	if e = tx.QueryRow("SELECT MAX(revision) FROM versions").Scan(&revision); e != nil {
		return probeRun{}, e
	}
	d, e := active(tx)
	if e != nil {
		return probeRun{}, e
	}
	switch {
	case !now.Before(run.Summary.Expires):
		run.settle("未在时限内收到结果，请检查管理连接")
	case run.Summary.Revision != revision || d.Job.ID != "":
		run.settle("配置正在变更，测试已停止")
	default:
		return run, nil
	}
	return probeRun{}, run.persist(tx)
}

func (s *Server) observeExchange(tx *sql.Tx, id string, r spec.Report, reply *spec.Reply) error {
	return s.observeExchangeCurrent(tx, id, r, reply, true)
}
func (s *Server) observeExchangeCurrent(tx *sql.Tx, id string, r spec.Report, reply *spec.Reply, sampled bool) error {
	reply.Features = append(reply.Features, spec.TraceFeature, spec.SpeedFeature, spec.RouteProbeFeature)
	now := time.Now().UTC()
	if sampled {
		if e := sampleResources(tx, id, r.Status, now); e != nil {
			return e
		}
	}
	if r.Probe != nil {
		if len(r.Probe.Error) > 512 || len(r.Probe.ID) > 96 || len(r.Probe.Output) > spec.TraceOutputLimit {
			return problem(400, "测试报告无效")
		}
		reply.ProbeAck = r.Probe.ID
	}
	run, e := expireProbe(tx, now)
	if e != nil || len(run.Commands) == 0 {
		return e
	}
	if run.Summary.Kind == diagnoseKind {
		return run.diagnoseExchange(tx, id, r, reply)
	}
	if r.Probe != nil && r.Probe.Datagram != nil {
		return nil
	}
	if run.Summary.Speed != nil && run.Summary.Entry == id &&
		(speedPaused(r.Status, run.Summary.ServiceID) || run.ExitListener != "" && slices.Contains(reply.BlockedRelays, run.ExitListener)) {
		run.settle("线路或所选出口已暂停，测速已停止")
		return run.persist(tx)
	}
	for i, step := range run.Summary.Steps {
		if step.Node != id || step.Result.Status == "done" || step.Result.Status == "failed" {
			continue
		}
		cmd := run.Commands[i]
		if isSpeed(cmd.Kind) && !run.speedDispatch(i, r, reply) {
			run.settle("节点的配置、授权、在线状态或测速端口已变化，测速已停止")
			return run.persist(tx)
		}
		if cmd.Trace != nil {
			if err := checkTraceDispatch(tx, run.Summary, cmd, r, s.ix.links); err != nil {
				run.settle("节点授权或已应用配置变化，诊断已停止")
				return run.persist(tx)
			}
		}
		if r.Probe != nil && cmd.ID == r.Probe.ID {
			x := r.Probe
			if !validTraceResult(cmd, x) {
				return problem(400, "路由诊断结果无效")
			}
			if x.Status != "done" && x.Status != "failed" && !(cmd.Receive && x.Status == "ready") && !(cmd.Speed != nil && x.Status == "running") {
				return problem(400, "测试状态不合法")
			}
			if x.Attempts < 0 || x.Attempts > 3 || x.Received < 0 || x.Received > x.Attempts {
				return problem(400, "探测次数错误")
			}
			if !validSpeedResult(cmd, step.Result, *x) {
				return problem(400, "测速方向、状态或样本无效")
			}
			if x.Status == "failed" && cmd.Speed != nil {
				if x.Upload == nil {
					x.Upload = step.Result.Upload
				}
				if x.Download == nil {
					x.Download = step.Result.Download
				}
			}
			run.Summary.Steps[i].Result = *x
			if x.Status == "ready" && step.Result.Status != "ready" {
				for _, next := range run.Summary.Steps {
					if !next.Receiver {
						persist.Notify(tx, "task", next.Node)
					}
				}
			}
			run.settle("")
			if e = run.persist(tx); e != nil {
				return e
			}
			if run.Summary.Finished || x.Status == "done" || x.Status == "failed" {
				return nil
			}
		}
		if !cmd.Receive && run.Commands[0].Receive {
			for _, st := range run.Summary.Steps {
				if st.Receiver && st.Result.Status != "ready" && st.Result.Status != "running" && st.Result.Status != "done" {
					return nil
				}
			}
		}
		if reply.Target == nil && r.Status.Error == "" && !r.Status.Diverged {
			reply.Probe = &cmd
		}
		break
	}
	return nil
}

func (s *Server) observeRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /observe/history", s.observeHistory)
	s.adminRoute(mux, "GET /observe/tests", s.observeTests)
	s.adminRoute(mux, "POST /observe/tests", s.observeStart)
	s.adminRoute(mux, "POST /observe/path", s.previewMeasurement)
	s.adminRoute(mux, "POST /observe/path/verify", s.verifyMeasurement)
	s.adminRoute(mux, "POST /observe/authorize", s.observeAuthorize)
	s.adminRoute(mux, "GET /observe/latency", s.observeLatency)
	s.adminRoute(mux, "POST /observe/schedule", s.scheduleProbe)
}
func (s *Server) observeHistory(r *http.Request) (any, error) {
	id := r.URL.Query().Get("node")
	if id == "" || len(id) > 64 {
		return nil, problem(400, "请选择节点")
	}
	rows, e := s.db.QueryContext(r.Context(), "SELECT body FROM observe_samples WHERE node=? AND minute>? ORDER BY minute", id, time.Now().Unix()/60-hostHistoryMinutes)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []recordPoint{}
	for rows.Next() {
		var b []byte
		var p recordPoint
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &p); e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
func (s *Server) observeTests(r *http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var active probeRun
	if e := s.db.Update(func(tx *sql.Tx) error {
		var err error
		active, err = expireProbe(tx, time.Now().UTC())
		return err
	}); e != nil {
		return nil, e
	}
	actor, _ := r.Context().Value(principalKey{}).(principal)
	// Avoid loading 30 historical curves on every live refresh. Fall back
	// to the full list when the requested measurement has settled.
	if id := r.URL.Query().Get("live"); id != "" && id == active.Summary.ID && (active.Summary.Speed != nil || active.Summary.Kind == diagnoseKind && actor.staff == nil) {
		if actor.staff != nil {
			active.Summary.Speed.Path = nil
		}
		return []probeSummary{active.Summary}, nil
	}
	rows, e := list[probeRun](s.db, "SELECT body FROM observe_tasks ORDER BY created DESC LIMIT 30")
	if e != nil {
		return nil, e
	}
	out := make([]probeSummary, 0, len(rows))
	for _, v := range rows {
		if actor.staff != nil {
			if isTrace(v.Summary.Kind) || v.Summary.Kind == diagnoseKind {
				continue
			}
			if v.Summary.Speed != nil {
				// Internal addresses and dedicated ports stay admin-only.
				v.Summary.Speed.Path = nil
			}
		}
		out = append(out, v.Summary)
	}
	return out, nil
}
func (s *Server) observeStart(r *http.Request) (any, error) {
	var req struct {
		probeInput
		speedInput
		Revision *int64 `json:"revision,omitempty"`
		Grant    string `json:"grant"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	in := req.probeInput
	if r.URL.RawQuery != "" || (!isTrace(in.Kind) && req.Grant != "") || (!isSpeed(in.Kind) && (req.speedInput != (speedInput{}) || req.Revision != nil && in.Kind != "tcp" && in.Kind != diagnoseKind)) {
		return nil, problem(400, "不支持额外的测试参数")
	}
	var run probeRun
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Update(func(tx *sql.Tx) error {
		now := time.Now().UTC()
		cur, e := current(tx)
		if e != nil {
			return e
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "请等待当前配置变更结束")
		}
		prev, e := expireProbe(tx, now)
		if e != nil {
			return e
		}
		if len(prev.Commands) > 0 {
			return problem(409, "已有测试执行中")
		}
		var count int
		if e = tx.QueryRow("SELECT count(*) FROM observe_tasks WHERE created>?", now.Unix()-10).Scan(&count); e != nil {
			return e
		}
		if count > 0 {
			return problem(429, "请在上次测试发起 10 秒后再试")
		}
		if (isSpeed(in.Kind) || in.Kind == diagnoseKind) && s.carrier.active != nil {
			return problem(409, "请等待现有承载任务完成")
		}
		if (in.Kind == "tcp" && req.Revision != nil && *req.Revision != cur.Revision) || (in.Kind == diagnoseKind && (req.Revision == nil || *req.Revision != cur.Revision || in.Hop != 0)) {
			return problem(409, "线路已变化，请重新诊断")
		}
		if isSpeed(in.Kind) && ((req.Revision != nil && cur.Revision != *req.Revision) || req.Revision == nil && req.speedInput != (speedInput{})) {
			return problem(409, "请刷新后确认当前配置版本与测速路径")
		}
		if isTrace(in.Kind) {
			run, e = startTrace(tx, cur, in, req.Grant, now, s.ix.links)
		} else {
			run, e = makeConfiguredRun(tx, cur, in, now, req.speedInput, s.ix.links)
		}
		if e != nil {
			return e
		}
		if run.Summary.Speed != nil && run.Summary.Speed.Exit != "" {
			excluded, err := s.excludedNodes(tx, now)
			if err != nil {
				return err
			}
			if excluded[run.Summary.Speed.Exit] {
				return problem(409, "所选出口已因调度配额暂停，请选择可用出口")
			}
		}
		if _, e = tx.Exec("DELETE FROM observe_tasks WHERE created<? OR rowid IN (SELECT rowid FROM observe_tasks ORDER BY created DESC LIMIT -1 OFFSET 299)", now.AddDate(0, 0, -7).Unix()); e != nil {
			return e
		}
		if e = run.persist(tx); e != nil {
			return e
		}
		for _, step := range run.Summary.Steps {
			if len(run.Commands) > 0 && (!run.Commands[0].Receive || step.Receiver) {
				persist.Notify(tx, "task", step.Node)
			}
		}
		detail := in.Kind + " " + in.ServiceID + "/" + in.Entry
		if speed := run.Summary.Speed; speed != nil {
			detail += fmt.Sprintf(" hop=%d relay_path=%d exit=%s %.1f Mbit/s %d B", in.Hop, speed.RelayPath, speed.Exit, speed.Mbps, speed.Bytes)
		}
		return audit(tx, "admin", "observe", detail)
	})
	return run.Summary, err
}

func makeRun(tx *sql.Tx, cur snapshot, in probeInput, now time.Time) (probeRun, error) {
	return makeConfiguredRun(tx, cur, in, now, speedInput{})
}
func makeConfiguredRun(tx *sql.Tx, cur snapshot, in probeInput, now time.Time, options speedInput, paths ...pathProofs) (probeRun, error) {
	speed := isSpeed(in.Kind)
	if !speed && in.Kind != "ping" && in.Kind != "tcp" && in.Kind != diagnoseKind {
		return probeRun{}, problem(400, "请选择已支持的测试类型")
	}
	routeIndex := slices.IndexFunc(cur.Plan.Routes, func(r spec.Route) bool { return r.ServiceID == in.ServiceID && r.Entry == in.Entry })
	if routeIndex < 0 {
		return probeRun{}, problem(404, "只能测试已启用的线路及其入口")
	}
	route := cur.Plan.Routes[routeIndex]
	if len(route.ListenerIDs) == 0 || in.Hop < 0 || in.Hop >= len(route.ListenerIDs) || (speed && in.Hop+1 >= len(route.ListenerIDs)) {
		return probeRun{}, problem(400, "测速仅允许线路中相邻的自管节点")
	}
	ids := map[string]spec.Listener{}
	for _, l := range cur.Plan.Listeners {
		ids[l.ID] = l
	}
	if !speed {
		idsToCheck := make([]string, 0, len(route.ListenerIDs))
		for _, lid := range route.ListenerIDs {
			idsToCheck = append(idsToCheck, ids[lid].NodeID)
		}
		if err := featureCheck(tx, "diagnosis", idsToCheck...); err != nil {
			return probeRun{}, err
		}
	}
	if ids[route.ListenerIDs[0]].Strategy == "reverse" {
		return probeRun{}, problem(422, "反向隧道不支持正向测速")
	}
	for _, id := range route.ListenerIDs {
		if ids[id].Driver == "external" || ids[id].ExternalProfile != "" {
			return probeRun{}, problem(422, "本机传输服务不允许绕过承载探测目标")
		}
		if ids[id].WireGuard != "" {
			return probeRun{}, problem(422, "WireGuard 监听禁止通过主机网络探测")
		}
	}
	run := probeRun{Summary: probeSummary{probeInput: in, ID: identity.Random(), Revision: cur.Revision, Created: now, Expires: now.Add(30 * time.Second)}}
	if len(paths) > 0 {
		run.paths = paths[0]
	}
	if in.Kind == diagnoseKind {
		err := run.configureDiagnosis(tx, cur, route, ids)
		return run, err
	}
	if speed {
		if e := run.configureSpeed(tx, cur, route, ids, options); e != nil {
			return probeRun{}, e
		}
		return run, nil
	}
	add := func(l spec.Listener, target string, c spec.ProbeCommand) error {
		st, e := status(tx, l.NodeID)
		if e != nil {
			return e
		}
		if !st.Online || st.Diverged || st.Error != "" || st.Resources == nil {
			return problem(409, fmt.Sprintf("节点 %s 未连接、版本不符或尚未上报监控能力", l.NodeID))
		}
		if st.Limits != nil {
			for _, u := range st.Limits.Entries {
				if u.ServiceID == in.ServiceID && u.Paused != "" {
					return problem(409, "线路因额度或期限暂停，已取消探测")
				}
			}
		}
		c.ID = identity.Random()
		c.ListenerID = l.ID
		c.Kind = in.Kind
		c.Expires = run.Summary.Expires
		run.Summary.Steps = append(run.Summary.Steps, probeStep{Node: l.NodeID, Target: target, Receiver: c.Receive, Relay: c.NextPort != 0, Result: spec.ProbeResult{ID: c.ID, Status: "pending"}})
		run.Commands = append(run.Commands, c)
		return nil
	}
	run.Fingerprint = routeFingerprint(route, ids)
	run.Quality = qualityRollups(cur, in)
	for i, id := range route.ListenerIDs {
		l := ids[id]
		target := route.Target
		if i < len(route.Via) {
			target = route.Via[i]
		}
		if e := add(l, target, spec.ProbeCommand{Endpoint: target}); e != nil {
			return probeRun{}, e
		}
	}
	return run, nil
}
