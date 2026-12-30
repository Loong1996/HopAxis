package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type stationSpeed struct {
	Permit spec.HealthIperf `json:"permit"`
	ID     string           `json:"id"`
}
type customerStation struct {
	ID          string               `json:"id"`
	Alias       string               `json:"alias"`
	Online      bool                 `json:"online"`
	Domains     map[string]string    `json:"domains,omitempty"`
	Targets     []spec.HealthStation `json:"targets"`
	Clients     []stationSpeed       `json:"clients,omitempty"`
	Trace       bool                 `json:"traceroute"`
	MTR         bool                 `json:"mtr"`
	node, local string
}
type stationTest struct {
	ID      string            `json:"id"`
	Station string            `json:"station"`
	Method  string            `json:"method"`
	Target  string            `json:"target,omitempty"`
	Pinned  string            `json:"pinned,omitempty"`
	Port    int               `json:"port,omitempty"`
	At      int64             `json:"at"`
	Expires int64             `json:"expires"`
	Client  string            `json:"client,omitempty"`
	Result  spec.HealthResult `json:"result"`
}
type stationRecord struct {
	Account, Binding, Node, Request string
	Test                            stationTest
}

func (r stationRecord) save(tx *sql.Tx) error { return persist.Save(tx, diagnosisKey(r.Test.ID), r) }
func (g stationApproval) handle(account, node string) string {
	return memberHash([]string{"station", account, node, g.Generation, g.Local})
}
func (s *Server) customerStations(tx *sql.Tx, cur snapshot, account string) ([]customerStation, error) {
	result := []customerStation{}
	access, e := stationPolicy(tx)
	if e != nil || !access.Enabled {
		return result, e
	}
	ok, e := stationEligible(tx, cur, account)
	if !ok || e != nil {
		return result, e
	}
	protected, e := s.healthProtected(tx)
	if e != nil {
		return nil, e
	}
	for _, node := range cur.Catalog.Nodes {
		rule, ok := access.Nodes[node.ID]
		if !ok || rule.Generation == "" || !slices.Contains(rule.Grant.Accounts, account) {
			continue
		}
		b, e := readHealth(tx, node.ID)
		if e != nil {
			return nil, e
		}
		if b.Manifest.State != "ready" || b.Authority == "" || rule.Local != b.Authority {
			continue
		}
		st, e := status(tx, node.ID)
		if e != nil {
			return nil, e
		}
		row := customerStation{ID: rule.handle(account, node.ID), Alias: rule.Grant.Alias, Online: st.Online && !st.Diverged && slices.Contains(st.Drivers, spec.HealthFeature),
			node: node.ID, Domains: map[string]string{}, local: b.Manifest.Fingerprint(), Targets: []spec.HealthStation{}, Trace: b.Manifest.Trace, MTR: b.Manifest.MTR}
		for _, t := range b.Manifest.Policy.Stations {
			if t.Validate() == nil && slices.Contains(rule.Grant.Targets, memberHash(t)) && !slices.Contains(protected, t.Address) {
				name := rule.Grant.Domains[memberHash(t)]
				if name != "" {
					if canonical, err := spec.SelfDomain(name); err != nil || name != canonical || spec.SelfHostProtected(protected, name) {
						continue
					}
					row.Domains[name] = t.Address
				}
				row.Targets = append(row.Targets, t)
			}
		}
		for _, p := range b.Manifest.Policy.Iperf {
			permit := memberHash(p)
			if b.Manifest.Iperf && p.Validate() == nil && !slices.Contains(protected, p.Client) && slices.ContainsFunc(rule.Grant.Clients, func(c stationClient) bool { return c.Account == account && c.Permit == permit }) {
				row.Clients = append(row.Clients, stationSpeed{ID: memberHash([]string{row.ID, permit}), Permit: p})
			}
		}
		if len(row.Targets)+len(row.Clients) > 0 {
			result = append(result, row)
		}
	}
	return result, nil
}

// Check the current projection for both history reads and idempotent
// retries. Management protection can narrow a grant without editing it.
func (s customerStation) authorizes(r stationRecord) bool {
	if s.ID != r.Binding || s.node != r.Node || r.Test.Station != s.ID {
		return false
	}
	if r.Test.Method == "iperf3" {
		return slices.ContainsFunc(s.Clients, func(c stationSpeed) bool { return c.ID == r.Test.Client })
	}
	host := r.Test.Target
	if r.Test.Pinned != "" {
		if s.Domains[host] != r.Test.Pinned {
			return false
		}
		host = r.Test.Pinned
	}
	if r.Test.Method == "tcping" {
		host = net.JoinHostPort(host, strconv.Itoa(r.Test.Port))
	}
	return s.permits(spec.HealthEndpoint{Kind: r.Test.Method, Target: host})
}

func stationHistory(tx *sql.Tx, account string, stations []customerStation) ([]stationTest, error) {
	out := []stationTest{}
	if len(stations) == 0 {
		return out, nil
	}
	tests, e := readCustomerTests(tx, account)
	if e != nil {
		return nil, e
	}
	for _, prev := range slices.Backward(tests.Tests) {
		if prev.Scope != "station" && prev.Scope != "iperf3" || prev.At < time.Now().Unix()-86400 || !slices.ContainsFunc(stations, func(s customerStation) bool { return s.ID == prev.Binding }) {
			continue
		}
		var r stationRecord
		if e := persist.Load(tx, diagnosisKey(prev.ID), &r); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				continue
			}
			return nil, e
		}
		if r.Account != account || r.Binding != prev.Binding || r.Test.ID != prev.ID || !slices.ContainsFunc(stations, func(st customerStation) bool { return st.authorizes(r) }) {
			continue
		}
		if stationPending(r.Test.Result.State) && r.Test.Expires <= time.Now().Unix() {
			r.Test.Result = spec.HealthResult{ID: r.Test.ID, State: "unavailable", Code: "expired"}
		}
		out = append(out, r.Test)
		if len(out) >= 12 {
			break
		}
	}
	return out, nil
}

// Keep a rolling window independent of portal reloads, toggling an
// approval and the ordinary per-account check counter. Retries hit the
// idempotency lookup before this point and consume no extra slot.
func reserveIperf(tx *sql.Tx, account, node string, now int64) error {
	for _, scope := range []struct {
		key   string
		limit int
	}{
		{"account/" + identity.Hash(account), 12},
		{"node/" + identity.Hash(node), 24},
	} {
		key := "network-tests/iperf-window/" + scope.key
		var recent []int64
		if e := tgLoad(tx, key, &recent); e != nil {
			return e
		}
		recent = slices.DeleteFunc(recent, func(at int64) bool { return at <= now-3600 })
		if len(recent) >= scope.limit {
			return problem(429, "最近一小时的测速申请已达上限，请稍后再试")
		}
		if e := persist.Save(tx, key, append(recent, now)); e != nil {
			return e
		}
	}
	return nil
}

func stationPending(state string) bool {
	return state == "queued" || state == "issued" || state == "running"
}
func (s customerStation) permits(ep spec.HealthEndpoint) bool {
	return slices.ContainsFunc(s.Targets, func(st spec.HealthStation) bool {
		if !slices.Contains(st.Methods, ep.Kind) {
			return false
		}
		if ep.Kind == "tcping" {
			return st.Port > 0 && ep.Target == net.JoinHostPort(st.Address, strconv.Itoa(st.Port))
		}
		return st.Address == ep.Target
	})
}
func (s *Server) customerStartStation(tx *sql.Tx, cmd customerTestRequest) (any, error) {
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	stations, e := s.customerStations(tx, cur, cmd.Account)
	if e != nil {
		return nil, e
	}
	denied := problem(403, "当前账户、主机、检测方式或单个目标未获授权")
	i := slices.IndexFunc(stations, func(v customerStation) bool { return v.ID == cmd.Station })
	if i < 0 {
		return nil, denied
	}
	station := stations[i]
	tests, e := readCustomerTests(tx, cmd.Account)
	if e != nil {
		return nil, e
	}
	now := time.Now().Unix()
	if cmd.Action == "cancel" {
		var previous stationRecord
		if !slices.ContainsFunc(tests.Tests, func(x customerTestRef) bool { return x.ID == cmd.ID && x.Binding == station.ID && x.Scope != "rule" }) ||
			persist.Load(tx, diagnosisKey(cmd.ID), &previous) != nil || previous.Account != cmd.Account || previous.Node != station.node || previous.Test.ID != cmd.ID {
			return nil, denied
		}
		if e = s.cancelStationJobs(tx, previous.Node, cmd.ID, "cancelled"); e != nil {
			return nil, e
		}
		return map[string]bool{"cancelled": true}, audit(tx, "selfservice:portal:"+cmd.Account, "station_stop", cmd.ID)
	}
	for _, ref := range slices.Backward(tests.Tests) {
		if ref.Key != cmd.Key {
			continue
		}
		if ref.Binding != station.ID || ref.Scope != cmd.Action {
			return nil, problem(409, "请更换本次检测编号")
		}
		var original stationRecord
		if e = persist.Load(tx, diagnosisKey(ref.ID), &original); e != nil {
			return nil, e
		}
		if original.Account != cmd.Account || original.Test.ID != ref.ID || !station.authorizes(original) {
			return nil, denied
		}
		if original.Request != memberHash(cmd) {
			return nil, problem(409, "检测参数已更新，请重新提交")
		}
		if stationPending(original.Test.Result.State) && original.Test.Expires <= now {
			original.Test.Result = spec.HealthResult{ID: original.Test.ID, State: "unavailable", Code: "expired"}
		}
		return original.Test, nil
	}
	if !station.Online {
		return nil, problem(409, "当前检测主机暂不可用")
	}
	b, e := readHealth(tx, station.node)
	if e != nil {
		return nil, e
	}
	j := healthJob{Account: cmd.Account, Binding: station.ID, Task: spec.HealthTask{ID: identity.Random(), Scope: cmd.Action, Policy: station.local, TimeoutMS: 4500, Expires: now + 45}}
	out := stationTest{ID: j.Task.ID, Station: station.ID, Method: cmd.Method, Target: cmd.Target, Port: cmd.Port, Client: cmd.Client, At: now, Result: spec.HealthResult{ID: j.Task.ID, State: "queued"}}
	j.Task.Protected, e = s.healthProtected(tx)
	if e != nil {
		return nil, e
	}
	switch cmd.Action {
	case "station":
		address := cmd.Target
		if pin, ok := station.Domains[cmd.Target]; ok {
			address = pin
			out.Pinned = pin
		}
		if !spec.HealthIP(address) || cmd.Method == "tcping" && (cmd.Port < 1 || cmd.Port > 65535) || cmd.Method != "tcping" && cmd.Port != 0 {
			return nil, problem(422, "请填写已批准的单个公网 IP 或固定域名和对应端口")
		}
		value := address
		if cmd.Method == "tcping" {
			value = net.JoinHostPort(address, strconv.Itoa(cmd.Port))
		}
		j.Task.Endpoint = spec.HealthEndpoint{Kind: cmd.Method, Target: value}
		if !station.permits(j.Task.Endpoint) {
			return nil, denied
		}
		if cmd.Method == "traceroute" && !station.Trace || cmd.Method == "mtr" && !station.MTR {
			return nil, problem(409, "本机缺少可信工具或未安装相应依赖")
		}
		if cmd.Method == "traceroute" || cmd.Method == "mtr" {
			j.Task.TimeoutMS = 15000
			j.Task.Expires = now + 60
		}
	case "iperf3":
		if healthHandlers["iperf3"].admit == nil {
			return nil, problem(409, "当前节点未启用测速能力")
		}
		index := slices.IndexFunc(station.Clients, func(c stationSpeed) bool { return c.ID == cmd.Client })
		if index < 0 {
			return nil, denied
		}
		permit := station.Clients[index].Permit
		if b.Active != nil || len(b.Queue) > 0 || !validIperfPort(tx, cur, station.node, permit) {
			return nil, problem(409, "测速专用端口与业务资源冲突，或已有任务运行")
		}
		j.Task.Iperf = &permit
		j.Task.TimeoutMS = permit.Seconds * 1000
		j.Task.Expires = now + int64(permit.Seconds)
		out.Method = "iperf3"
	default:
		return nil, denied
	}
	if e := tests.allow(now); e != nil {
		return nil, e
	}
	for _, ref := range slices.Backward(tests.Tests) {
		if now-ref.At > 120 {
			break
		}
		if ref.Scope == "rule" {
			continue
		}
		var old stationRecord
		if e := persist.Load(tx, diagnosisKey(ref.ID), &old); e != nil {
			return nil, e
		}
		if old.Test.Expires > now && stationPending(old.Test.Result.State) {
			return nil, problem(429, "请先停止现有检测或等待任务完成")
		}
	}
	if now-b.StationAt < 10 || slices.ContainsFunc(b.Queue, func(v healthJob) bool { return v.Task.Scope == "station" || v.Task.Scope == "iperf3" }) || b.Active != nil && b.Active.Task.Scope != "service" {
		return nil, problem(429, "该主机已有检测任务，请稍后再试")
	}
	if cmd.Action == "iperf3" {
		if e := reserveIperf(tx, cmd.Account, station.node, now); e != nil {
			return nil, e
		}
	}
	b.StationAt = now
	if e = b.save(tx, s, station.node); e != nil {
		return nil, e
	}
	out.Expires = j.Task.Expires
	rec := stationRecord{Account: cmd.Account, Node: station.node, Binding: station.ID, Request: memberHash(cmd), Test: out}
	if e = rec.save(tx); e != nil {
		return nil, e
	}
	if e = tests.remember(tx, cmd.Account, customerTestRef{ID: j.Task.ID, Key: cmd.Key, Scope: j.Task.Scope, Binding: j.Binding, At: now}); e != nil {
		return nil, e
	}
	if e = healthEnqueue(tx, s, map[string][]healthJob{station.node: {j}}); e != nil {
		return nil, e
	}
	return out, audit(tx, "selfservice:portal:"+cmd.Account, "station_"+j.Task.Scope, j.Task.ID+"/"+station.node+"/"+memberHash(cmd))
}
func admitStation(s *Server, tx *sql.Tx, node string, j healthJob, b *healthBook) (bool, error) {
	if !s.appEnabled("commerce") || j.Account == "" || b.Manifest.State != "ready" || j.Task.Policy != b.Manifest.Fingerprint() {
		return false, nil
	}
	cur, e := current(tx)
	if e != nil {
		return false, e
	}
	stations, e := s.customerStations(tx, cur, j.Account)
	if e != nil {
		return false, e
	}
	for _, item := range stations {
		if item.ID != j.Binding || item.node != node {
			continue
		}
		if j.Task.Scope == "station" {
			return item.permits(j.Task.Endpoint), nil
		}
		if j.Task.Scope == "iperf3" && j.Task.Iperf != nil {
			return slices.ContainsFunc(item.Clients, func(p stationSpeed) bool { return p.Permit == *j.Task.Iperf }), nil
		}
	}
	return false, nil
}
func validStationResult(r spec.HealthResult, j healthJob) bool {
	if r.ID != j.Task.ID || r.DNS != "" || r.HTTP != 0 || r.Region != "" || r.DurationMS < 0 || r.DurationMS > 90000 || r.LatencyMS < 0 || r.LatencyMS > 60000 || len(r.Hops) > 12 {
		return false
	}
	if j.Task.Scope == "iperf3" {
		p := j.Task.Iperf
		if p == nil || len(r.Hops) != 0 || r.Bytes < 0 || r.Bytes > int64(p.MiB)<<20 || r.DurationMS > int64(p.Seconds)*1000 ||
			r.State == "ok" && (r.Bytes == 0 || r.DurationMS == 0) || r.State != "ok" && (r.Bytes != 0 || r.DurationMS != 0) {
			return false
		}
	}
	if j.Task.Scope == "station" && (r.Bytes != 0 || r.DurationMS != 0) {
		return false
	}
	switch r.State {
	case "running":
		if r.Code != "running" && (r.Code != "listening" || j.Task.Scope != "iperf3") || len(r.Hops) > 0 || r.LatencyMS != 0 {
			return false
		}
	case "ok":
		if r.Code != "reachable" || j.Task.Scope == "station" && len(r.Hops) == 0 {
			return false
		}
	case "failed":
		if !slices.Contains([]string{"network", "refused", "timeout", "budget", "process", "conflict", "limit"}, r.Code) {
			return false
		}
	case "unavailable":
		if !slices.Contains([]string{"offline", "authorization", "unsupported", "expired", "permission", "family", "no_report", "busy", "invalid", "cancelled"}, r.Code) {
			return false
		}
	default:
		return false
	}
	prior := 0
	for _, h := range r.Hops {
		if h.Index <= prior || h.Index > 12 || h.Sent < 1 || h.Sent > 3 || h.Received < 0 || h.Received > h.Sent || h.MaxMS < h.MinMS {
			return false
		}
		prior = h.Index
		for _, x := range []float64{h.MinMS, h.AverageMS, h.MaxMS, h.JitterMS} {
			if x < 0 || x > 60000 || math.IsNaN(x) || math.IsInf(x, 0) {
				return false
			}
		}
	}
	return true
}
func stationProgress(_ *Server, tx *sql.Tx, node string, j healthJob, r spec.HealthResult, _ *healthBook) error {
	var rec stationRecord
	e := persist.Load(tx, diagnosisKey(j.Task.ID), &rec)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	if rec.Account != j.Account || rec.Node != node || rec.Test.ID != j.Task.ID || rec.Binding != j.Binding || !stationPending(rec.Test.Result.State) {
		return nil
	}
	if r.State == "issued" && j.Issued == 0 {
		r = spec.HealthResult{ID: j.Task.ID, State: "issued"}
	} else if !validStationResult(r, j) {
		r = spec.HealthResult{ID: j.Task.ID, State: "unavailable", Code: "invalid"}
	}
	if rec.Test.Result.State == "running" && r.State == "running" && (rec.Test.Result.Code == r.Code || j.Task.Scope == "iperf3" && rec.Test.Result.Code == "running") {
		return nil
	}
	rec.Test.Result = r
	if e = rec.save(tx); e != nil {
		return e
	}
	if stationPending(r.State) {
		return nil
	}
	return audit(tx, "node:"+node, "station_result", j.Task.ID+"/"+r.State+"/"+r.Code)
}
func checkStationFields(raw []byte, cmd customerTestRequest) bool {
	keys, ok := map[string]string{"station": "station,target,method,port", "iperf3": "station,client", "cancel": "station,id", "diagnose": "service,revision"}[cmd.Action]
	if !ok {
		return false
	}
	allowed := strings.Split("account,key,action,"+keys, ",")
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for k := range fields {
		if !slices.Contains(allowed, k) {
			return false
		}
	}
	return true
}
func init() {
	healthHandlers["station"] = healthHandler{admit: admitStation, result: stationProgress}
}
