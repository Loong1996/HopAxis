package control

import (
	"database/sql"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type groupInspector struct {
	now         time.Time
	blocked     map[string]bool
	services    map[string]spec.Service
	routes      map[string][]spec.Route
	listeners   map[string]spec.Listener
	states      map[string]spec.NodeStatus
	assignments map[string]spec.Assignment
	tx          *sql.Tx
}

func newGroupInspector(tx *sql.Tx, cur snapshot, now time.Time) (*groupInspector, error) {
	v := &groupInspector{tx: tx, now: now, blocked: map[string]bool{}, services: map[string]spec.Service{}, routes: map[string][]spec.Route{}, listeners: map[string]spec.Listener{}, states: map[string]spec.NodeStatus{}, assignments: map[string]spec.Assignment{}}
	excluded, e := entryBlocked(tx, now)
	if e != nil {
		return nil, e
	}
	for id, d := range excluded {
		v.blocked[id] = d.Excluded
	}
	for _, r := range cur.Plan.Routes {
		if isForwardChild(r.ServiceID) {
			v.routes[r.ServiceID] = append(v.routes[r.ServiceID], r)
		}
	}
	for _, s := range cur.Catalog.Services {
		if isForwardChild(s.ID) {
			v.services[s.ID] = s
		}
	}
	for _, l := range cur.Plan.Listeners {
		v.listeners[l.ID] = l
	}
	return v, nil
}
func (v *groupInspector) check(id, kind string) (string, error) {
	svc, exists := v.services[id]
	if !exists || svc.Disabled || len(v.routes[id]) == 0 {
		return "监听已停用或没有有效分配", nil
	}
	for _, r := range v.routes[id] {
		if len(r.ListenerIDs) == 0 {
			return "缺少路径回执", nil
		}
		if dnsExitsExhausted(r, v.blocked) {
			return "所有可选出口都已退出调度", nil
		}
		for i, lid := range r.ListenerIDs {
			l, ok := v.listeners[lid]
			if !ok {
				return "监听与版本不一致", nil
			}
			uid := l.NodeID
			if v.blocked[uid] {
				return uid + " 已达到节点调度额度", nil
			}
			st, seen := v.states[uid]
			if !seen {
				var e error
				st, e = status(v.tx, uid)
				if e != nil {
					return "", e
				}
				v.states[uid] = st
			}
			if !st.Enrolled || !st.Online || st.Diverged || st.Error != "" || st.Update != nil && st.Update.Busy {
				return uid + " 离线、正在维护或状态异常", nil
			}
			a, seen := v.assignments[uid]
			if !seen {
				var e error
				a, e = read[spec.Assignment](v.tx, "SELECT body FROM assignments WHERE id=?", uid)
				if e != nil && !errors.Is(e, sql.ErrNoRows) {
					return "", e
				}
				v.assignments[uid] = a
			}
			if !dnsApplied(l, a, st) {
				return uid + " 等待当前监听运行确认", nil
			}
			if i == 0 && dnsPaused(svc, st, v.now) {
				return uid + " 的业务已暂停", nil
			}
			if l.Strategy == "reverse" && !slices.ContainsFunc(st.Exits, func(x spec.ExitStatus) bool { return x.ListenerID == lid && x.Connected }) {
				return uid + " 等待出口回连", nil
			}
		}
		if kind != "" {
			d := dnsSource{node: r.Entry, signature: routeFingerprint(r, v.listeners)}
			if e := d.checkProbe(v.tx, kind, r, v.listeners, v.now); e != nil {
				return "", e
			}
			if d.reason != "" {
				return d.reason, nil
			}
		}
	}
	return "", nil
}
func (v *groupInspector) inspect(st forwardState) ([]groupSignal, error) {
	var out []groupSignal
	for _, m := range st.Group.Members {
		signal := groupSignal{Member: m.ID, Reason: "暂无已启用的规则", Since: v.now.Unix()}
		for _, trace := range st.Traces {
			if trace.Member != m.ID {
				continue
			}
			for _, id := range trace.Services {
				reason, e := v.check(id, st.Group.Probe)
				if e != nil {
					return nil, e
				}
				signal.Reason = reason
				if reason != "" {
					break
				}
			}
			if signal.Reason != "" {
				break
			}
		}
		signal.OK = signal.Reason == ""
		for _, last := range st.Samples {
			if last.Member == signal.Member && last.OK == signal.OK && last.Since > 0 && last.Since <= signal.Since && st.Checked >= v.now.Unix()-30 {
				signal.Since = last.Since
			}
		}
		out = append(out, signal)
	}
	return out, nil
}
func inspectForward(tx *sql.Tx, cur snapshot, st forwardState, now time.Time) ([]groupSignal, error) {
	v, e := newGroupInspector(tx, cur, now)
	if e != nil {
		return nil, e
	}
	return v.inspect(st)
}

// All candidates need a confirmed running assignment. A gap in observations
// restarts the qualification clock, and no candidate means no change.
func forwardChoice(st forwardState, now int64) string {
	g := st.Group
	if !g.Automatic || g.Paused || st.Updated+20 > now || st.Next > now {
		return ""
	}
	active := slices.IndexFunc(st.Samples, func(x groupSignal) bool { return x.Member == g.Selected })
	if active < 0 {
		return ""
	}
	current := st.Samples[active]
	if current.OK && !g.Failback || !current.OK && now-current.Since < int64(g.FailSeconds) {
		return ""
	}
	for _, v := range st.Samples {
		if v.Member == g.Selected && current.OK {
			break
		}
		if v.OK && now-v.Since >= int64(g.RecoverSeconds) {
			return v.Member
		}
	}
	return ""
}

func (s *Server) monitorForward(now time.Time) error {
	s.handoff.gate.RLock()
	defer s.handoff.gate.RUnlock()
	if s.handoff.stopped || s.updates.draining {
		return nil
	}
	var enabled bool
	if e := tgLoad(s.db, groupAutoKey, &enabled); e != nil || !enabled {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		d, e := active(tx)
		if e != nil || d.Job.ID != "" {
			return e
		}
		b, e := readForwardBook(tx)
		if e != nil {
			return e
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		view, e := newGroupInspector(tx, cur, now)
		if e != nil {
			return e
		}
		changed := false
		for _, id := range slices.Sorted(maps.Keys(b.Groups)) {
			st := b.Groups[id]
			g := st.Group
			if !g.Automatic || g.Paused || st.Next > now.Unix() {
				continue
			}
			if st.Signature != groupBinding(cur.Catalog, g) {
				if st.Warning == "" {
					st.Warning = "来源配置变化，自动切换已暂停，请重新预览同步"
					st.Samples = nil
					changed = true
					b.Groups[id] = st
				}
				continue
			}
			last := st.Samples
			st.Samples, e = view.inspect(st)
			if e != nil {
				return e
			}
			if !slices.Equal(st.Samples, last) || st.Checked+20 <= now.Unix() || st.Warning != "" {
				changed = true
			}
			st.Checked = now.Unix()
			st.Warning = ""
			b.Groups[id] = st
			choice := forwardChoice(st, now.Unix())
			if choice == "" {
				continue
			}
			g.Selected = choice
			p, e := buildForwardPreview(tx, cur, b, forwardInput{Action: "auto", Version: b.Version, Revision: cur.Revision, Group: g})
			if e != nil {
				var validation *fail
				if !errors.As(e, &validation) {
					return e
				}
				changed = true
				st.Warning = validation.msg
				st.Next = now.Unix() + 60
				b.Groups[id] = st
				continue
			}
			if e = persist.Save(tx, groupBookKey, b); e != nil {
				return e
			}
			_, e = submitForward(tx, cur, p, "auto")
			return e
		}
		if !changed {
			return nil
		}
		return persist.Save(tx, groupBookKey, b)
	})
}
