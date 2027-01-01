package control

import (
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type forwardMeasurement struct {
	ID       string `json:"id"`
	Rule     string `json:"rule"`
	Entry    string `json:"entry"`
	Protocol string `json:"protocol"`
	Revision int64  `json:"revision"`
	Version  int64  `json:"version"`
	Confirm  bool   `json:"confirm"`
}

// A combined measurement terminates at the last managed listener. There is
// no supplied host or port. Every junction is proved by the committed chain
// and verified again at dispatch by its source and destination Node.
func forwardSpeedPlan(tx *sql.Tx, cur snapshot, state forwardState, m forwardMeasurement, now time.Time, paths ...pathProofs) (probeRun, error) {
	var run probeRun
	if len(paths) > 0 {
		run.paths = paths[0]
	}
	g := state.Group
	if g.Paused || m.Entry == "" || m.Protocol != "tcp" && m.Protocol != "udp" || g.Protocol != "both" && m.Protocol != g.Protocol || state.Signature != groupBinding(cur.Catalog, g) {
		return run, problem(409, "请选择已启用且配置一致的转发组和协议")
	}
	index := slices.IndexFunc(state.Traces, func(v groupTrace) bool { return v.Member == g.Selected && v.Rule == m.Rule })
	if index < 0 {
		return run, problem(409, "未找到当前启用的业务规则")
	}
	insp, e := newGroupInspector(tx, cur, now)
	if e != nil {
		return run, e
	}
	chain := append([]string{g.service(m.Rule, "", 0)}, state.Traces[index].Services...)
	combined := spec.Route{ServiceID: chain[0], Entry: m.Entry}
	for i, id := range chain {
		why, e := insp.check(id, "")
		if e != nil {
			return run, e
		}
		if why != "" {
			return run, problem(409, why)
		}
		rr := insp.routes[id]
		k := slices.IndexFunc(rr, func(r spec.Route) bool { return i != 0 || r.Entry == m.Entry })
		if k < 0 {
			return run, problem(409, "缺少已授权的入口")
		}
		r := rr[k]
		if len(r.RelayPaths) > 0 || len(r.Exits) > 1 || len(r.Via) != len(r.ListenerIDs)-1 {
			return run, problem(422, "多分支段请在分段测速中明确选择路径")
		}
		for _, lid := range r.ListenerIDs {
			l := insp.listeners[lid]
			st := insp.states[l.NodeID]
			if !l.SpeedAllowed() || !slices.Contains(st.Drivers, spec.StageFeature) || st.Resources == nil || !st.Resources.Speed || !st.Resources.Chain {
				return run, problem(409, "路径包含不支持整链测速的节点或承载")
			}
		}
		combined.ListenerIDs = append(combined.ListenerIDs, r.ListenerIDs...)
		combined.Via = append(combined.Via, r.Via...)
		if i < len(chain)-1 {
			combined.Via = append(combined.Via, r.Target)
		}
	}
	if len(combined.ListenerIDs) > 10 {
		return run, problem(422, "整链测速限 10 台相邻自管节点，长链请分段测试")
	}
	kind := m.Protocol + "-chain-rate"
	run.Summary = probeSummary{probeInput: probeInput{Kind: kind, ServiceID: combined.ServiceID, Entry: combined.Entry}, ID: identity.Random(), Revision: cur.Revision, Created: now, Expires: now.Add(30 * time.Second)}
	e = run.configureSpeed(tx, cur, combined, insp.listeners, speedInput{Load: &spec.SpeedProfile{Seconds: 3, Mbps: 8}})
	return run, e
}
func (s *Server) forwardSpeed(r *http.Request) (any, error) {
	var requested forwardMeasurement
	if e := decode(r, &requested); e != nil {
		return nil, e
	}
	if !s.appEnabled("observe") {
		return nil, problem(404, "请先启用监控应用")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result probeSummary
	e := s.db.Update(func(tx *sql.Tx) error {
		now := time.Now().UTC()
		b, e := readForwardBook(tx)
		if e != nil {
			return e
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if requested.Revision != cur.Revision || requested.Version != b.Version {
			return problem(409, "目录或成员已改变，请重新核对测试路径")
		}
		if d, e := active(tx); e != nil {
			return e
		} else if d.Job.ID != "" {
			return problem(409, "请等待配置作业结束")
		}
		state, ok := b.Groups[requested.ID]
		if !ok {
			return problem(404, "转发组已移除")
		}
		run, e := forwardSpeedPlan(tx, cur, state, requested, now, s.ix.links)
		if e != nil {
			return e
		}
		result = run.Summary
		if !requested.Confirm {
			return nil
		}
		prev, e := expireProbe(tx, now)
		if e != nil {
			return e
		}
		if len(prev.Commands) != 0 {
			return problem(409, "已有测试执行中")
		}
		var recent int
		if e = tx.QueryRow("SELECT count(*) FROM observe_tasks WHERE created>?", now.Unix()-10).Scan(&recent); e != nil {
			return e
		}
		if recent > 0 {
			return problem(429, "请在上次测试发起 10 秒后再试")
		}
		if _, e = tx.Exec("DELETE FROM observe_tasks WHERE created<? OR rowid IN (SELECT rowid FROM observe_tasks ORDER BY created DESC LIMIT -1 OFFSET 299)", now.AddDate(0, 0, -7).Unix()); e != nil {
			return e
		}
		if e = run.persist(tx); e != nil {
			return e
		}
		for _, leg := range result.Steps {
			if leg.Receiver {
				persist.Notify(tx, "task", leg.Node)
			}
		}
		return audit(tx, "admin", "forward_group_speed", requested.ID+" "+requested.Rule+" "+result.ID)
	})
	return result, e
}
