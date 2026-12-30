package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const entrySettings = "entry-control/v1"
const entryState = "entry-receipt/"

type entrySetting struct {
	Version uint64 `json:"version"`
	Stop    bool   `json:"stop"`
	At      int64  `json:"at"`
}
type entryReceipt struct {
	Applied, Desired string
	// While acknowledgements are pending, include all stops and quota holds
	// we have sent, not just those previously acknowledged. A late report may
	// confirm any of them. A matching receipt replaces both lists atomically.
	Stop, Quota []string
	Attempts    int
	Next, At    int64
}
type entryTarget struct {
	Listener, Group string
	Capacity        bool
}
type entryMemberView struct {
	Node     string `json:"node"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
	Attempts int    `json:"failures"`
	Retry    int64  `json:"retry,omitempty"`
	Quota    bool   `json:"quota"`
}
type groupOperation struct {
	entrySetting
	ID       string            `json:"id"`
	Revision int64             `json:"revision"`
	Review   string            `json:"review"`
	Members  []entryMemberView `json:"members"`
	Services int               `json:"services"`
	Manual   int               `json:"manual"`
}

func entryControl(db persist.DB) (map[string]entrySetting, error) {
	out := map[string]entrySetting{}
	e := tgLoad(db, entrySettings, &out)
	if out == nil {
		out = map[string]entrySetting{}
	}
	return out, e
}
func entryTopology(cur snapshot) map[string][]entryTarget {
	byTemplate := map[string]spec.Template{}
	mapping := map[[2]string]bool{}
	byService := map[string]string{}
	for _, t := range cur.Catalog.Templates {
		byTemplate[t.ID] = t
		for _, p := range t.Paths {
			if p.Mapping != "" {
				mapping[[2]string{t.ID, p.Entry}] = true
			}
		}
	}
	for _, v := range cur.Catalog.Services {
		byService[v.ID] = v.TemplateID
	}
	out := map[string][]entryTarget{}
	for _, r := range cur.Plan.Routes {
		t := byTemplate[byService[r.ServiceID]]
		if len(r.ListenerIDs) == 0 || t.EntryGroup == "" && len(t.Paths) < 2 {
			continue
		}
		managed := !mapping[[2]string{t.ID, r.Entry}]
		out[r.Entry] = append(out[r.Entry], entryTarget{r.ListenerIDs[0], t.EntryGroup, managed})
	}
	return out
}
func computeEntryGate(entries []entryTarget, settings map[string]entrySetting, excluded bool) spec.EntryGate {
	var g spec.EntryGate
	for _, v := range entries {
		if v.Group != "" && settings[v.Group].Stop {
			g.Stop = append(g.Stop, v.Listener)
		}
		if excluded && v.Capacity {
			g.Quota = append(g.Quota, v.Listener)
		}
	}
	slices.Sort(g.Stop)
	slices.Sort(g.Quota)
	g.Stop = slices.Compact(g.Stop)
	g.Quota = slices.Compact(g.Quota)
	return g
}
func entryBlocked(db persist.DB, now time.Time) (map[string]*dispatchReport, error) {
	rules, err := loadDispatch(db)
	if err != nil {
		return nil, err
	}
	return dispatchReports(db, rules, now, false)
}

func pruneEntrySettings(tx *sql.Tx, next spec.Catalog, removed []string) error {
	groups, err := entryControl(tx)
	if err != nil {
		return err
	}
	before := len(groups)
	active := map[string]bool{}
	for _, g := range next.EntryGroups {
		active[g.ID] = true
	}
	maps.DeleteFunc(groups, func(id string, _ entrySetting) bool { return !active[id] })
	if before != len(groups) {
		if err = persist.Save(tx, entrySettings, groups); err != nil {
			return err
		}
	}
	for _, id := range removed {
		if _, err = tx.Exec("DELETE FROM kv WHERE k=?", entryState+id); err != nil {
			return err
		}
	}
	return nil
}
func checkEntryGuards(db persist.DB, cur, next snapshot) error {
	cfg, err := entryControl(db)
	if err != nil {
		return err
	}
	rules, err := loadDispatch(db)
	if err != nil {
		return err
	}
	if len(cfg) == 0 && len(rules) == 0 {
		return nil
	}
	held := map[string]string{}
	for _, targets := range entryTopology(cur) {
		for _, v := range targets {
			if cfg[v.Group].Stop {
				held[v.Listener] = v.Group
			}
		}
	}
	drivers := map[string]string{}
	for _, l := range next.Plan.Listeners {
		if l.Role != "entry" {
			continue
		}
		drivers[l.ID] = l.Driver
	}
	for node, targets := range entryTopology(next) {
		enabled := rules[node].Rule.Enabled && rules[node].Rule.IncludeEntries
		var checked bool
		for _, v := range targets {
			if old, ok := held[v.Listener]; ok && v.Group == old {
				delete(held, v.Listener)
			}
			if !cfg[v.Group].Stop && !(enabled && v.Capacity) {
				continue
			}
			if drivers[v.Listener] == "nftables" || drivers[v.Listener] == "iptables" {
				return problem(409, "受限入口不能切换至内核 NAT")
			}
			if !checked {
				st, e := status(db, node)
				if e != nil {
					return e
				}
				if !slices.Contains(st.Drivers, spec.EntryGateFeature) {
					return problem(409, "入口 "+node+" 需要升级后再应用组调度策略")
				}
				checked = true
			}
		}
	}
	for id := range held {
		if drivers[id] != "" {
			return problem(409, "请先恢复入口组或停用其规则，再解除停用中的组引用")
		}
	}
	return nil
}

// Keep receipt rows only while a stop, a quota or a pending change exists.
// A missing acknowledgement never clears a hold on an unsupported Node.
func clearEntryReceipt(tx *sql.Tx, node string) error {
	var prior entryReceipt
	if err := tgLoad(tx, entryState+node, &prior); err != nil {
		return err
	}
	if prior.At == 0 && prior.Attempts == 0 && prior.Applied == "" && prior.Desired == "" {
		return nil
	}
	_, err := tx.Exec("DELETE FROM kv WHERE k=?", entryState+node)
	return err
}

func (s *Server) entryExchange(tx *sql.Tx, r spec.Report, reply *spec.Reply, now time.Time, d deployment, catalog *heartbeatIndex) error {
	node := r.Status.ID
	if !slices.Contains(r.Status.Drivers, spec.EntryGateFeature) {
		return nil
	}
	targets := catalog.groups[node]
	if d.Job.ID != "" {
		targets = slices.Clone(targets)
		for _, snap := range []snapshot{d.Previous, d.Next} {
			targets = append(targets, entryTopology(snap)[node]...)
		}
	}
	if len(targets) == 0 && r.EntryGate == "" {
		// A final clear can arrive after the last group has been removed.
		return clearEntryReceipt(tx, node)
	}
	if len(r.EntryGate) > 32 {
		return problem(400, "组调度回执格式错误")
	}
	cfg, err := entryControl(tx)
	if err != nil {
		return err
	}
	rules, err := loadDispatch(tx)
	if err != nil {
		return err
	}
	excluded := false
	if rule := rules[node].Rule; rule.Enabled && rule.IncludeEntries {
		set, e := s.excludedNodes(tx, now)
		if e != nil {
			return e
		}
		excluded = set[node]
	}
	want := computeEntryGate(targets, cfg, excluded)
	key := entryState + node
	digest := want.Digest()
	if digest == "" && r.EntryGate == "" {
		return clearEntryReceipt(tx, node)
	}
	var state entryReceipt
	if err = tgLoad(tx, key, &state); err != nil {
		return err
	}
	if digest == r.EntryGate {
		if state.Applied != digest || state.Desired != digest || state.Attempts > 0 {
			state = entryReceipt{Applied: digest, Desired: digest, Stop: want.Stop, Quota: want.Quota, At: now.Unix()}
			return persist.Save(tx, key, state)
		}
		return nil
	}
	if state.Desired != digest || state.Applied != r.EntryGate {
		// If the node restored a snapshot unknown to this controller, keep
		// the affected group's entries private until it confirms the clear.
		if r.EntryGate != "" && r.EntryGate != state.Applied && r.EntryGate != state.Desired {
			for _, t := range targets {
				state.Stop = append(state.Stop, t.Listener)
			}
		}
		state.Applied, state.Desired = r.EntryGate, digest
		state.Attempts = 0
		state.Next = 0
	}

	if state.Next <= now.Unix() {
		state.Stop = append(state.Stop, want.Stop...)
		state.Quota = append(state.Quota, want.Quota...)
		slices.Sort(state.Stop)
		slices.Sort(state.Quota)
		state.Stop = slices.Compact(state.Stop)
		state.Quota = slices.Compact(state.Quota)
		state.Attempts++
		state.Next = now.Unix() + (1 << min(5, state.Attempts))
		if err = persist.Save(tx, key, state); err != nil {
			return err
		}
	}
	// Never delay a required stop until a retry timer. Receipt status is
	// separate from the assignment generation and from a successful SSE write.
	reply.EntryGate = &want
	return nil
}
func groupView(tx *sql.Tx, cur snapshot, group string, settings map[string]entrySetting, now time.Time) (groupOperation, error) {
	g := groupOperation{ID: group, Revision: cur.Revision, entrySetting: settings[group]}
	var members []string
	for _, v := range cur.Catalog.EntryGroups {
		if v.ID == group {
			members = v.Nodes
			break
		}
	}
	if len(members) == 0 {
		return g, problem(404, "未找到入口组")
	}
	templates := map[string]bool{}
	for _, t := range cur.Catalog.Templates {
		if t.EntryGroup == group {
			templates[t.ID] = true
		}
	}
	for _, svc := range cur.Catalog.Services {
		if templates[svc.TemplateID] {
			g.Services++
			if svc.Disabled {
				g.Manual++
			}
		}
	}
	quota, err := entryBlocked(tx, now)
	if err != nil {
		return g, err
	}
	targets := entryTopology(cur)
	for _, id := range members {
		st, err := status(tx, id)
		if err != nil {
			return g, err
		}
		m := entryMemberView{Node: id, Status: "confirmed"}
		var ack entryReceipt
		if e := tgLoad(tx, entryState+id, &ack); e != nil {
			return g, e
		}
		d := quota[id]
		m.Quota = d != nil && d.Excluded && d.IncludeEntries
		want := computeEntryGate(targets[id], settings, m.Quota)
		switch {
		case !st.Enrolled || !st.Online:
			m.Status = "offline"
			m.Error = "未连接，等待重新同步"
		case st.Diverged || st.Error != "":
			m.Status = "failed"
			m.Error = "节点状态异常或版本分歧"
		case !slices.Contains(st.Drivers, spec.EntryGateFeature):
			m.Status = "unsupported"
			m.Error = "需升级入口节点"
		case want.Digest() != ack.Applied || ack.Desired != ack.Applied:
			m.Status = "pending"
		}
		if m.Status != "confirmed" {
			m.Attempts = max(0, ack.Attempts-1)
			m.Retry = ack.Next
		}
		g.Members = append(g.Members, m)
	}
	raw, _ := json.Marshal([]any{group, g.Version, g.Stop, cur.Revision, g.Services, members})
	g.Review = identity.Hash(string(raw))
	return g, nil
}
func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /entry-gates", func(r *http.Request) (any, error) {
			var result groupOperation
			err := s.db.Update(func(tx *sql.Tx) error {
				cur, err := current(tx)
				if err != nil {
					return err
				}
				cfg, err := entryControl(tx)
				if err != nil {
					return err
				}
				result, err = groupView(tx, cur, r.URL.Query().Get("id"), cfg, time.Now())
				return err
			})
			return result, err
		})
		s.adminRoute(mux, "POST /entry-gates", func(r *http.Request) (any, error) {
			var cmd struct {
				ID, Review, Action string
				Confirm            bool
			}
			if err := decode(r, &cmd); err != nil {
				return nil, err
			}
			if !cmd.Confirm || !slices.Contains([]string{"stop", "resume", "retry"}, cmd.Action) {
				return nil, problem(422, "请预览并确认操作")
			}
			var result groupOperation
			s.mu.Lock()
			defer s.mu.Unlock()
			err := s.db.Update(func(tx *sql.Tx) error {
				cur, e := current(tx)
				if e != nil {
					return e
				}
				cfg, e := entryControl(tx)
				if e != nil {
					return e
				}
				d, e := active(tx)
				if e != nil {
					return e
				}
				if d.Job.ID != "" {
					return problem(409, "目录作业进行中，请在完成后重新核对")
				}
				now := time.Now().UTC()
				item, e := groupView(tx, cur, cmd.ID, cfg, now)
				if e != nil {
					return e
				}
				if item.Review != cmd.Review {
					return problem(409, "入口组或目录已变化，请重新核对")
				}
				if cmd.Action != "retry" {
					stop := cmd.Action == "stop"
					if stop == item.Stop {
						return problem(409, "入口组状态已改变")
					}
					if stop {
						for _, m := range item.Members {
							st, e := status(tx, m.Node)
							if e != nil {
								return e
							}
							if !slices.Contains(st.Drivers, spec.EntryGateFeature) {
								return problem(409, "请先升级所有入口，已有业务未改变")
							}
						}
						affected := map[string]bool{}
						for _, rows := range entryTopology(cur) {
							for _, x := range rows {
								if x.Group == cmd.ID {
									affected[x.Listener] = true
								}
							}
						}
						for _, l := range cur.Plan.Listeners {
							if affected[l.ID] && (l.Driver == "nftables" || l.Driver == "iptables") {
								return problem(409, "包含内核 NAT 入口，不支持组停用")
							}
						}
					}
					cfg[cmd.ID] = entrySetting{Version: item.Version + 1, Stop: stop, At: now.Unix()}
					if err := persist.Save(tx, entrySettings, cfg); err != nil {
						return err
					}
				}
				result, e = groupView(tx, cur, cmd.ID, cfg, now)
				if e != nil {
					return e
				}
				for _, m := range result.Members {
					if m.Status != "confirmed" {
						persist.Notify(tx, "task", m.Node)
					}
				}
				return audit(tx, "admin", "entry_group_"+cmd.Action, fmt.Sprintf("%s/%d", cmd.ID, result.Version))
			})
			return result, err
		})
	}})
}
