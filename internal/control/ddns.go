package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var dnsLock sync.Mutex

type dnsState struct {
	Rule    dnsupdate.Rule       `json:"rule"`
	Last    time.Time            `json:"last"`
	Address string               `json:"address"`
	Error   string               `json:"error"`
	Checked time.Time            `json:"checked"`
	Results map[string]dnsFamily `json:"results,omitempty"`
}

type dnsFamily struct {
	Published []dnsAnswer `json:"published,omitempty"`
	Members   []dnsMember `json:"members,omitempty"`
	Last      time.Time   `json:"last"`
	Error     string      `json:"error,omitempty"`
}
type dnsAnswer struct {
	Node    string     `json:"node"`
	Address netip.Addr `json:"address"`
}
type dnsMember struct {
	dnsAnswer
	Signature string     `json:"signature,omitempty"`
	ProbeAt   *time.Time `json:"probe_at,omitempty"`
	Healthy   bool       `json:"healthy"`
	Eligible  bool       `json:"eligible"`
	Since     time.Time  `json:"since"`
	Reason    string     `json:"reason,omitempty"`
}

func init() {
	register(module{App: "dns", Schema: "CREATE TABLE IF NOT EXISTS ddns(id TEXT PRIMARY KEY,name TEXT UNIQUE NOT NULL,body BLOB NOT NULL);",
		Routes: (*Server).dnsRoutes, Run: func(ctx context.Context, s *Server) {
			tick := time.NewTicker(time.Minute)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					profiles, err := dnsupdate.Profiles()
					if err != nil {
						continue
					}
					rules, err := list[dnsState](s.db, "SELECT body FROM ddns")
					if err != nil {
						continue
					}
					for _, x := range rules {
						if x.Rule.Enabled && ctx.Err() == nil {
							_ = s.syncDNS(ctx, x.Rule.ID, profiles)
						}
					}
				}
			}
		}})
}
func saveDNS(tx *sql.Tx, d dnsState) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO ddns VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body,name=excluded.name", d.Rule.ID, d.Rule.Name+"."+d.Rule.Zone+"/"+d.Rule.Family, b)
	return err
}
func (s *Server) dnsRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /dns", func(r *http.Request) (any, error) {
		rows, e := list[dnsState](s.db, "SELECT body FROM ddns ORDER BY rowid")
		profiles, _ := dnsupdate.Profiles()
		visible := map[string]string{}
		for k, v := range profiles {
			visible[k] = v.Provider
		}
		return map[string]any{"profiles": visible, "rules": rows}, e
	})
	s.adminRoute(mux, "POST /dns", func(r *http.Request) (any, error) {
		var rule dnsupdate.Rule
		if e := decode(r, &rule); e != nil {
			return nil, e
		}
		if !rule.Valid() {
			return nil, problem(422, "请检查域名、节点来源、地址数量和观察窗口。双栈、多值或入口组需绑定线路及 TCPing 或 Ping 结果")
		}
		profiles, e := dnsupdate.Profiles()
		if e != nil || profiles[rule.Profile].Secret == "" {
			return nil, problem(422, "请先在控制器配置对应的 DNS 凭据")
		}
		if p := profiles[rule.Profile].Provider; rule.ManagedSet() && p != "webhook" && p != "cloudflare" {
			return nil, problem(422, "双栈与多值仅支持 Cloudflare 或 HTTPS Webhook")
		}
		dnsLock.Lock()
		defer dnsLock.Unlock()
		e = s.db.Update(func(tx *sql.Tx) error {
			cur, e := current(tx)
			if e != nil {
				return e
			}
			pending, e := active(tx)
			if e != nil {
				return e
			}
			if pending.Job.ID != "" {
				return problem(409, "有变更正在执行，请在完成后再保存 DNS 记录")
			}
			if err := validateDNSBinding(cur, rule); err != nil {
				return err
			}
			rules, err := list[dnsState](tx, "SELECT body FROM ddns")
			if err != nil {
				return err
			}
			var prior dnsState
			for _, x := range rules {
				if x.Rule.ID == rule.ID {
					prior = x
					continue
				}
				if x.Rule.FQDN() != rule.FQDN() {
					continue
				}
				for _, f := range rule.Families() {
					if slices.Contains(x.Rule.Families(), f) {
						return problem(409, "同名同类型记录已被其他任务管理")
					}
				}
			}
			next := dnsState{}
			if rule.ID == "" {
				rule.ID = identity.Random()
			} else if prior.Rule.ID == "" {
				return problem(404, "未找到 DNS 任务")
			} else if p := prior.Rule; p.Profile == rule.Profile && p.Zone == rule.Zone && p.Name == rule.Name && p.Family == rule.Family && p.ManagedSet() == rule.ManagedSet() && p.ServiceID == rule.ServiceID && p.Probe == rule.Probe && p.Enabled && rule.Enabled {
				next = prior
			}
			next.Rule = rule
			if saveDNS(tx, next) != nil {
				return problem(409, "同名记录已被其他任务管理")
			}
			return audit(tx, "admin", "ddns_config", rule.ID)
		})
		return rule, e
	})
	s.adminRoute(mux, "DELETE /dns/{id}", func(r *http.Request) (any, error) {
		dnsLock.Lock()
		defer dnsLock.Unlock()
		_, e := s.db.Exec("DELETE FROM ddns WHERE id=?", r.PathValue("id"))
		if e != nil {
			return nil, e
		}
		return nil, audit(s.db, "admin", "ddns_remove", r.PathValue("id"))
	})
	s.adminRoute(mux, "POST /dns/{id}/sync", func(r *http.Request) (any, error) {
		profiles, e := dnsupdate.Profiles()
		if e != nil {
			return nil, problem(409, e.Error())
		}
		return nil, s.runDNS(r.Context(), r.PathValue("id"), profiles, true)
	})
}

func dnsNodes(c spec.Catalog, r dnsupdate.Rule) []string {
	if r.EntryGroup == "" {
		return r.Nodes
	}
	for _, g := range c.EntryGroups {
		if g.ID == r.EntryGroup {
			return g.Nodes
		}
	}
	return nil
}

func validateDNSBinding(cur snapshot, r dnsupdate.Rule) error {
	nodes := dnsNodes(cur.Catalog, r)
	if len(nodes) == 0 || len(nodes) > 16 {
		return problem(422, "请选择 1 至 16 个节点或同等规模的入口组")
	}
	for _, id := range nodes {
		if _, ok := getNode(cur.Catalog, id); !ok {
			return problem(422, "未找到指定节点")
		}
		if !r.Enabled || r.ServiceID == "" {
			continue
		}
		if !slices.ContainsFunc(cur.Plan.Listeners, func(l spec.Listener) bool {
			return l.ServiceID == r.ServiceID && l.NodeID == id && l.Role == "entry"
		}) {
			return problem(422, "节点 "+id+" 未绑定所选线路的入口监听")
		}
	}
	if r.ServiceID != "" && !slices.ContainsFunc(cur.Catalog.Services, func(s spec.Service) bool { return s.ID == r.ServiceID && (!r.Enabled || !s.Disabled) }) {
		return problem(422, "未找到相应的可用线路")
	}
	return nil
}

// A new device claiming a recycled ID must not inherit control of a
// previously authorized DNS record. Check during preview and again on apply.
func guardDNSRemoval(db persist.DB, old, next spec.Catalog) error {
	removed := map[string]bool{}
	for _, node := range old.Nodes {
		removed[node.ID] = true
	}
	for _, node := range next.Nodes {
		delete(removed, node.ID)
	}
	removedServices := make(map[string]bool, len(old.Services))
	for _, svc := range old.Services {
		removedServices[svc.ID] = true
	}
	for _, svc := range next.Services {
		delete(removedServices, svc.ID)
	}
	invalidGroups := make(map[string]bool, len(old.EntryGroups))
	for _, g := range old.EntryGroups {
		invalidGroups[g.ID] = true
	}
	for _, g := range next.EntryGroups {
		if len(g.Nodes) > 0 && len(g.Nodes) <= 16 {
			delete(invalidGroups, g.ID)
		}
	}
	if len(removed) == 0 && len(invalidGroups) == 0 && len(removedServices) == 0 {
		return nil
	}
	rules, err := list[dnsState](db, "SELECT body FROM ddns")
	if err != nil {
		return err
	}
	for _, x := range rules {
		if invalidGroups[x.Rule.EntryGroup] {
			return problem(409, "动态 DNS 引用的入口组须保留 1 至 16 个成员，请先调整 DNS 任务")
		}
		if id := x.Rule.ServiceID; removedServices[id] {
			return problem(409, "线路 "+id+" 仍用于动态 DNS，请先解除绑定")
		}
		for _, id := range x.Rule.Nodes {
			if removed[id] {
				return problem(409, "节点 "+id+" 仍用于动态 DNS，请先移除该节点的 DNS 引用")
			}
		}
	}
	return nil
}

func dnsAddresses(n spec.Node, st spec.NodeStatus, now time.Time) []netip.Addr {
	addrs := []string{n.Address}
	if x := st.Resources; x != nil && !x.SampledAt.After(now) && now.Sub(x.SampledAt) < 3*time.Minute {
		addrs = append(addrs, x.Public...)
	}
	var out []netip.Addr
	for _, raw := range addrs {
		if ip, e := netip.ParseAddr(raw); e == nil {
			out = append(out, ip)
		}
	}
	return out
}

// Legacy address-only selection remains independent of business probes.
func chooseAddress(r dnsupdate.Rule, st spec.State) (netip.Addr, error) {
	for _, id := range r.Nodes {
		n, ok := getNode(st.Catalog, id)
		if !ok {
			continue
		}
		for _, info := range st.Nodes {
			if info.ID != id || !info.Enrolled || !info.Online || info.Diverged || info.Error != "" {
				continue
			}
			for _, ip := range dnsAddresses(n, info, time.Now()) {
				if dnsupdate.Public(ip, r.Family) {
					return ip, nil
				}
			}
		}
	}
	return netip.Addr{}, errors.New("无在线节点的可用公网地址，保留 DNS 原值")
}

type dnsSource struct {
	node      string
	ips       []netip.Addr
	bind      netip.Addr
	signature string
	probeAt   *time.Time
	reason    string
	hard      bool
}

// Both the controller assignment and the last heartbeat must describe
// the committed listener. A catalog revision alone is insufficient because
// unchanged nodes may legitimately be running an older assignment.
func dnsApplied(l spec.Listener, a spec.Assignment, st spec.NodeStatus) bool {
	return a.Generation > 0 && a.Operation != "" && st.Revision == a.Revision && st.Resources != nil && st.Resources.AppliedGeneration == a.Generation &&
		slices.ContainsFunc(a.Listeners, func(v spec.Listener) bool {
			return v.ID == l.ID && v.Role == l.Role && v.ServiceID == l.ServiceID && v.NodeID == l.NodeID && v.Port == l.Port && v.Bind == l.Bind && v.Protocol == l.Protocol && v.Driver == l.Driver
		})
}

func dnsPaused(svc spec.Service, st spec.NodeStatus, now time.Time) bool {
	limits := svc.Limits
	if limits != nil && limits.ExpiresAt != "" {
		end, e := time.Parse(time.RFC3339, limits.ExpiresAt)
		if e != nil || !end.After(now) {
			return true
		}
	}
	needsUsage := limits != nil && limits.QuotaBytes > 0
	if st.Limits != nil {
		for _, u := range st.Limits.Entries {
			if u.ServiceID == svc.ID {
				return u.Paused != "" || (needsUsage && u.UsedBytes >= limits.QuotaBytes)
			}
		}
	}
	return needsUsage
}

// Dispatch quotas apply to dynamic exit choices, never to fixed relays.
func dnsExitsExhausted(route spec.Route, blocked map[string]bool) bool {
	return len(route.Exits) > 1 && !slices.ContainsFunc(route.Exits, func(b spec.ExitBranch) bool { return !blocked[b.NodeID] })
}

// Same current-path fingerprint and freshness policy as the latency view.
// Never create, reschedule or dispatch a probe from a DNS sync.
func (d *dnsSource) checkProbe(db persist.DB, kind string, route spec.Route, listeners map[string]spec.Listener, now time.Time) error {
	var minutes int
	var reason string
	err := db.QueryRow("SELECT minutes,reason FROM observe_schedule WHERE service=? AND entry=? AND kind=? AND signature=?", route.ServiceID, d.node, kind, d.signature).Scan(&minutes, &reason)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	grace := time.Duration(2*max(minutes, 5)+1) * time.Minute
	p, err := read[probeSummary](db, "SELECT body FROM observe_latency WHERE service=? AND entry=? AND kind=? AND signature=? AND created>=? ORDER BY created DESC LIMIT ?", route.ServiceID, d.node, kind, d.signature, now.Add(-grace).Unix(), 1)
	if errors.Is(err, sql.ErrNoRows) {
		d.reason = "缺少当前路径的有效探测结果"
		return nil
	}
	if err != nil {
		return err
	}
	d.probeAt = &p.Created
	if !p.Finished || p.Kind != kind || p.ServiceID != route.ServiceID || p.Entry != d.node || p.Created.After(now) || now.Sub(p.Created) > grace || len(p.Steps) != len(route.ListenerIDs) {
		d.reason = "探测结果不完整或已过期"
		return nil
	}
	for i, step := range p.Steps {
		res := step.Result
		target := route.Target
		if i < len(route.Via) {
			target = route.Via[i]
		}
		if step.Node != listeners[route.ListenerIDs[i]].NodeID || step.Target != target || res.Status != "done" || res.Attempts < 1 || res.Received < 1 || res.Received > res.Attempts {
			d.reason = "最近一次线路探测存在失败或无响应的分段"
			break
		}
	}
	return nil
}

func (s *Server) dnsSources(tx *sql.Tx, r dnsupdate.Rule, now time.Time) ([]dnsSource, error) {
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	job, e := active(tx)
	if e != nil {
		return nil, e
	}
	if job.Job.ID != "" {
		return nil, problem(409, "变更执行期间暂停 DNS 同步")
	}
	ids := dnsNodes(cur.Catalog, r)
	if !r.Valid() || len(ids) == 0 || len(ids) > 16 {
		return nil, problem(409, "DNS 规则或入口组无效，保留原值")
	}
	var blocked map[string]bool
	if len(ids) > 1 || r.ServiceID != "" {
		blocked, e = s.excludedNodes(tx, now)
		if e != nil {
			return nil, e
		}
	}
	var svc spec.Service
	routes := map[string]spec.Route{}
	listeners := map[string]spec.Listener{}
	if r.ServiceID != "" {
		for _, item := range cur.Catalog.Services {
			if item.ID == r.ServiceID {
				svc = item
				break
			}
		}
		for _, item := range cur.Plan.Routes {
			if item.ServiceID == r.ServiceID {
				routes[item.Entry] = item
			}
		}
		for _, l := range cur.Plan.Listeners {
			listeners[l.ID] = l
		}
	}
	sources := make([]dnsSource, len(ids))
	statuses := map[string]spec.NodeStatus{}
	assignments := map[string]spec.Assignment{}
	for i, id := range ids {
		d := &sources[i]
		d.node = id
		n, ok := getNode(cur.Catalog, id)
		if !ok {
			d.reason, d.hard = "节点已移除", true
			continue
		}
		if blocked[id] {
			d.reason, d.hard = "节点已退出额度调度", true
			continue
		}
		if r.ServiceID == "" {
			st, e := status(tx, id)
			if e != nil {
				return nil, e
			}
			if !st.Enrolled || !st.Online || st.Diverged || st.Error != "" {
				d.reason = "节点未接入、离线或运行异常"
				continue
			}
			d.ips = dnsAddresses(n, st, now)
			continue
		}
		route := routes[id]
		if svc.ID == "" || svc.Disabled || len(route.ListenerIDs) == 0 {
			d.reason, d.hard = "线路未启用或未绑定此入口", true
			continue
		}
		if dnsExitsExhausted(route, blocked) {
			d.reason, d.hard = "动态出口均已退出额度调度", true
			continue
		}
		entry := listeners[route.ListenerIDs[0]]
		d.bind, e = netip.ParseAddr(entry.Bind)
		if e != nil || entry.Role != "entry" || entry.NodeID != id || entry.ServiceID != svc.ID || entry.Port != route.Port {
			d.reason, d.hard = "入口监听不匹配", true
			continue
		}
		d.signature = routeFingerprint(route, listeners)
		for j, lid := range route.ListenerIDs {
			l, ok := listeners[lid]
			if !ok {
				d.reason, d.hard = "线路监听缺失", true
				break
			}
			st, ok := statuses[l.NodeID]
			if !ok {
				st, e = status(tx, l.NodeID)
				if e != nil {
					return nil, e
				}
				statuses[l.NodeID] = st
			}
			if j == 0 && dnsPaused(svc, st, now) {
				d.reason, d.hard = "业务已暂停、到期或缺少额度回报", true
				break
			}
			if !st.Enrolled || !st.Online || st.Diverged || st.Error != "" {
				d.reason = "线路节点未接入、离线或运行异常"
				break
			}
			a, ok := assignments[l.NodeID]
			if !ok {
				a, e = read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", l.NodeID)
				if e != nil && !errors.Is(e, sql.ErrNoRows) {
					return nil, e
				}
				assignments[l.NodeID] = a
			}
			if !dnsApplied(l, a, st) {
				d.reason = "尚未确认线路监听已应用"
				break
			}
			if j == 0 {
				d.ips = dnsAddresses(n, st, now)
			}
		}
		if d.reason == "" {
			if err := d.checkProbe(tx, r.Probe, route, listeners, now); err != nil {
				return nil, err
			}
		}
	}
	return sources, nil
}

// Observe per address family. A failure window may only retain an answer
// actually published for this node and this path. It cannot admit a new one.
func (d dnsSource) observe(family string, r dnsupdate.Rule, prev dnsMember, published []dnsAnswer, now time.Time) dnsMember {
	m := dnsMember{dnsAnswer: dnsAnswer{Node: d.node}, Signature: d.signature, ProbeAt: d.probeAt, Since: now, Reason: d.reason}
	if m.Reason == "" {
		for _, ip := range d.ips {
			if dnsupdate.Public(ip, family) && (!d.bind.IsValid() || (d.bind.BitLen() == ip.BitLen() && (d.bind.IsUnspecified() || d.bind == ip))) {
				m.Address = ip
				break
			}
		}
		if !m.Address.IsValid() {
			m.Reason = "无匹配监听的公网地址"
		}
	}
	m.Healthy = m.Reason == ""
	same := m.Node == prev.Node && prev.Signature == m.Signature
	if same && prev.Healthy == m.Healthy && (!m.Healthy || m.Address == prev.Address) {
		m.Since = prev.Since
	}
	if m.Healthy {
		m.Eligible = now.Sub(m.Since) >= time.Duration(r.RecoverSeconds)*time.Second || (same && prev.Eligible && prev.Address == m.Address)
		if !m.Eligible {
			m.Reason = "恢复观察中"
		}
	} else if !d.hard && same && prev.Eligible && slices.Contains(published, prev.dnsAnswer) && now.Sub(m.Since) < time.Duration(r.FailSeconds)*time.Second {
		m.Eligible = true
		m.Address = prev.Address
		m.Reason += "，故障观察中"
	}
	return m
}

func (f *dnsFamily) selectAnswers(sources []dnsSource, family string, r dnsupdate.Rule, checked, now time.Time) []dnsAnswer {
	previous := map[string]dnsMember{}
	// A controller outage must not count as continuous observation.
	if !now.Before(checked) && now.Sub(checked) <= 150*time.Second {
		for _, m := range f.Members {
			previous[m.Node] = m
		}
	}
	f.Members = nil
	for _, d := range sources {
		f.Members = append(f.Members, d.observe(family, r, previous[d.node], f.Published, now))
	}
	var selected []dnsAnswer
	seen := map[netip.Addr]bool{}
	add := func(m dnsMember) {
		if m.Eligible && !seen[m.Address] && len(selected) < max(1, r.MaxAnswers) {
			selected = append(selected, m.dnsAnswer)
			seen[m.Address] = true
		}
	}
	if r.NoFailback {
		for _, a := range f.Published {
			for _, m := range f.Members {
				if m.Node == a.Node {
					add(m)
				}
			}
		}
	}
	for _, m := range f.Members {
		add(m)
	}
	return selected
}

func (s *Server) syncDNS(ctx context.Context, id string, profiles map[string]dnsupdate.Credential) error {
	return s.runDNS(ctx, id, profiles, false)
}

func (s *Server) runDNS(ctx context.Context, id string, profiles map[string]dnsupdate.Credential, force bool) error {
	dnsLock.Lock()
	defer dnsLock.Unlock()
	x, e := read[dnsState](s.db, "SELECT body FROM ddns WHERE id=?", id)
	if e != nil {
		return e
	}
	if !x.Rule.Enabled {
		return problem(409, "任务未启用")
	}
	now := time.Now().UTC()
	var sources []dnsSource
	if err := s.db.Update(func(tx *sql.Tx) error {
		var err error
		sources, err = s.dnsSources(tx, x.Rule, now)
		return err
	}); err != nil {
		return err
	}
	if x.Results == nil {
		x.Results = map[string]dnsFamily{}
	}
	old := x.Error
	var issues, addresses []string
	wrote := false
	for _, family := range x.Rule.Families() {
		f := x.Results[family]
		next := f.selectAnswers(sources, family, x.Rule, x.Checked, now)
		healthy := slices.ContainsFunc(f.Members, func(m dnsMember) bool { return m.Healthy && slices.Contains(next, m.dnsAnswer) })
		switch {
		case len(next) == 0:
			f.Error = "无可发布的健康地址，保留 DNS 原值"
		case !healthy:
			f.Error = "故障观察中，保留 DNS 原值"
		case !force && slices.Equal(next, f.Published) && f.Error == "" && !now.Before(f.Last) && now.Sub(f.Last) < 30*time.Minute:
			// Keep observing members, including backups, without a provider write.
		default:
			ips := make([]netip.Addr, len(next))
			for i, a := range next {
				ips[i] = a.Address
			}
			limit, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := dnsupdate.ApplySet(limit, profiles[x.Rule.Profile], x.Rule, family, ips)
			cancel()
			if err != nil {
				f.Error = err.Error()
			} else {
				f.Error = ""
				f.Last = now
				f.Published = next
				wrote = true
			}
		}
		if f.Error != "" {
			issues = append(issues, family+" "+f.Error)
		}
		for _, a := range f.Published {
			addresses = append(addresses, a.Address.String())
		}
		x.Results[family] = f
	}
	x.Error = strings.Join(issues, " · ")
	x.Checked = now
	if len(addresses) > 0 {
		x.Address = addresses[0]
	}
	if wrote || x.Error != "" {
		x.Last = now
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		if err := saveDNS(tx, x); err != nil {
			return err
		}
		if wrote || old != x.Error {
			return audit(tx, "system", "ddns_sync", id+" "+strings.Join(addresses, ",")+" "+x.Error)
		}
		return nil
	}); err != nil {
		return err
	}
	if x.Error != "" {
		return problem(502, x.Error)
	}
	return nil
}
