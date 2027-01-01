package control

import (
	"context"
	"database/sql"
	"maps"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const addressGuardKey = "operator/recovery-v1"

type addressRule struct {
	Executor     string `json:"executor,omitempty"`
	Node         string `json:"node"`
	Check        string `json:"check"`
	Mode         string `json:"mode"`
	Failures     int    `json:"failures"`
	Seconds      int    `json:"seconds"`
	Recoveries   int    `json:"recoveries"`
	Cooldown     int    `json:"cooldown"`
	Daily        int    `json:"daily"`
	AutoSync     bool   `json:"auto_sync"`
	UpdateEgress bool   `json:"update_egress"`
}
type addressEvent struct {
	At      int64  `json:"at"`
	Action  string `json:"action"`
	Request string `json:"request,omitempty"`
}
type addressWatch struct {
	Rule        addressRule    `json:"rule"`
	Version     uint64         `json:"version"`
	Config      string         `json:"config"`
	Host        string         `json:"host"`
	Phase       string         `json:"phase"`
	Previous    string         `json:"previous"`
	Replacement string         `json:"replacement,omitempty"`
	Observed    string         `json:"observed,omitempty"`
	Trigger     int64          `json:"triggered,omitempty"`
	Request     string         `json:"request,omitempty"`
	Job         string         `json:"job,omitempty"`
	Charged     bool           `json:"charged,omitempty"`
	Incident    bool           `json:"incident"`
	Fail        int            `json:"failures"`
	Success     int            `json:"successes"`
	First       int64          `json:"first_failed,omitempty"`
	Latest      int64          `json:"latest,omitempty"`
	NotBefore   int64          `json:"not_before,omitempty"`
	Today       string         `json:"today"`
	Count       int            `json:"requests"`
	Reason      string         `json:"reason,omitempty"`
	History     []addressEvent `json:"history,omitempty"`
}
type addressPolicy struct {
	addressWatch
	ExecutorKey string
	ClaimedAt   int64
	Received    bool
	Token       string
	Adapter     string
	Fingerprint string
	Before      []string
	LastEvent   string
}
type addressBook map[string]*addressPolicy
type addressAction struct {
	Action  string      `json:"action"`
	Version uint64      `json:"version"`
	Rule    addressRule `json:"rule"`
	Review  string      `json:"review"`
	Confirm string      `json:"confirm"`
	Token   string      `json:"token"`
	NewIP   string      `json:"new_ip"`
}

func recoveryPolicies(db persist.DB) (addressBook, error) {
	book := addressBook{}
	e := tgLoad(db, addressGuardKey, &book)
	return book, e
}
func (p *addressPolicy) mark(phase, reason string, now int64) {
	p.Phase = phase
	p.Reason = reason
	p.History = append(p.History, addressEvent{now, phase, p.Request})
	if len(p.History) > 60 {
		p.History = p.History[len(p.History)-60:]
	}
}
func (p *addressPolicy) pending() bool {
	return slices.Contains([]string{"queued", "claimed", "sending", "unknown", "accepted", "unchanged", "observed", "syncing", "sync_failed"}, p.Phase)
}
func (p *addressPolicy) ingest(events []nodeProbeEvent, now int64, interval int) bool {
	if p.pending() || p.Rule.Mode == "off" {
		return false
	}
	for _, x := range events {
		if x.Node != p.Rule.Node || x.ID != p.Rule.Check || x.Config != p.Config || x.At > now || x.At <= p.Latest || x.EventID == "" || x.EventID == p.LastEvent || x.Kind != "ping" && x.Kind != "tcping" {
			continue
		}
		if p.Latest != 0 && x.At-p.Latest > int64(interval*2+15) {
			p.Success = 0
			p.Fail = 0
			p.First = 0
		}
		p.Latest = x.At
		p.LastEvent = x.EventID
		switch x.State {
		case "failed":
			if p.Fail == 0 {
				p.First = x.At
			}
			p.Success = 0
			p.Fail = min(100000, p.Fail+1)
		case "ok":
			p.Success = min(100000, p.Success+1)
			p.Fail = 0
			p.First = 0
			if p.Success >= p.Rule.Recoveries && p.Incident {
				p.Incident = false
				p.mark("healthy", "", now)
			}
		default:
			p.Fail = 0
			p.Success = 0
			p.First = 0
		}
	}
	if p.Fail < p.Rule.Failures || p.Latest-p.First < int64(p.Rule.Seconds) || p.Incident || now-p.Latest > int64(interval+20) {
		return false
	}
	p.Incident = true
	if p.Rule.Mode == "alert" {
		p.mark("alert", "仅告警，未调用供应商", now)
		return false
	}
	if now < p.NotBefore {
		p.mark("alert", "冷却期间，仅告警", now)
		return false
	}
	day := time.Unix(now, 0).UTC().Format(time.DateOnly)
	if day != p.Today {
		p.Today = day
		p.Count = 0
	}
	if p.Count >= p.Rule.Daily {
		p.mark("alert", "本日调用已达上限", now)
		return false
	}
	return true
}
func replacementObservation(st spec.NodeStatus, p *addressPolicy, now time.Time, chosen string) string {
	if !st.Online || st.Diverged || !recentInterfaces(st.Resources, now) || st.Resources.SampledAt.Unix() <= p.Trigger {
		return ""
	}
	pub, _ := interfaceIPs(st.Resources)
	old, e := netip.ParseAddr(p.Previous)
	if e != nil || slices.Contains(pub, old) {
		return ""
	}
	var found string
	for _, ip := range pub {
		if ip.BitLen() != old.BitLen() || !spec.PublicSelfIP(ip) || slices.Contains(p.Before, ip.String()) {
			continue
		}
		if chosen != "" && ip.String() != chosen {
			continue
		}
		if found != "" {
			return ""
		}
		found = ip.String()
	}
	return found
}
func (p *addressPolicy) response(ans addressAnswer, now int64) {
	p.Charged = ans.Charged
	if ans.RequestID != p.Request || ans.State == "unknown" || ans.State == "rejected" && ans.Charged {
		p.mark("unknown", "供应商响应不明确，等待人工对账", now)
		return
	}
	switch ans.State {
	case "changed", "accepted":
		if ans.Address != p.Previous {
			p.Replacement = ans.Address
		}
		p.mark("accepted", "等待新的节点公网地址采样", now)
	case "unchanged":
		p.mark("unchanged", "供应商未更换地址，请核实计费结果", now)
	case "rejected":
		p.mark("rejected", "供应商明确拒绝，待连续恢复后再监测", now)
	default:
		p.mark("unknown", "响应未确认", now)
	}
}

func (p *addressPolicy) approved(tx *sql.Tx, now time.Time) (spec.Node, spec.NodeStatus, error) {
	// A provider acknowledgement can arrive minutes after the initial
	// request. An operator may have revoked the local allowlist or disabled
	// the check in the meantime. Recheck both before touching the catalog
	// and during deployment, including after a controller restart.
	adapters, e := addressProviders(tx)
	if e != nil || p.Rule.Mode != "auto" || !p.bound(adapters[p.Rule.Node]) || p.Adapter == "" || memberHash(adapters[p.Rule.Node]) != p.Adapter {
		return spec.Node{}, spec.NodeStatus{}, problem(409, "供应商授权已撤销或发生变化，请重新核对")
	}
	if p.Rule.Executor != "" {
		if key, err := streamPeerID(tx, p.Rule.Executor); err != nil || key != p.ExecutorKey {
			return spec.Node{}, spec.NodeStatus{}, problem(409, "执行节点身份已变化")
		}
	}
	check, e := checkRecoveryEndpoint(tx, p.Rule)
	if e != nil || check.Config != p.Config {
		return spec.Node{}, spec.NodeStatus{}, problem(409, "探测授权已撤销或发生变化，请重新核对")
	}
	cur, e := current(tx)
	if e != nil {
		return spec.Node{}, spec.NodeStatus{}, e
	}
	n, ok := getNode(cur.Catalog, p.Rule.Node)
	st, e := status(tx, p.Rule.Node)
	if e != nil {
		return n, st, e
	}
	fp, e := streamPeerID(tx, p.Rule.Node)
	if !ok || e != nil || fp != p.Fingerprint || p.Host != memberHash(n) || n.Address != p.Previous || !st.Online || st.Error != "" || st.Diverged || !recentInterfaces(st.Resources, now) {
		return n, st, problem(409, "主机身份、地址或状态已变化，需重新确认")
	}
	return n, st, nil
}
func checkRecoveryEndpoint(db persist.DB, r addressRule) (*healthCheck, error) {
	b, e := readHealth(db, r.Node)
	if e != nil {
		return nil, e
	}
	c := b.find(r.Check)
	if c == nil || !c.Enabled || !b.permits(c.healthCheckSpec) || c.Endpoint.Kind != "ping" && c.Endpoint.Kind != "tcping" {
		return nil, problem(422, "请选择节点本机明确许可的 Ping 或 TCPing 自动检查")
	}
	return c, nil
}
func validateRecovery(db persist.DB, cur snapshot, r addressRule, providers map[string]addressAdapter, now time.Time) (*addressPolicy, error) {
	if r.Mode == "alert" && r.Executor != "" || !slices.Contains([]string{"alert", "auto"}, r.Mode) || r.Failures < 2 || r.Failures > 60 || r.Seconds < 30 || r.Seconds > 86400 ||
		r.Recoveries < 2 || r.Recoveries > 60 || r.Cooldown < 300 || r.Cooldown > 7*86400 || r.Daily < 1 || r.Daily > 10 {
		return nil, problem(422, "请核对失败次数、持续秒数、恢复次数、冷却和日上限")
	}
	check, e := checkRecoveryEndpoint(db, r)
	if e != nil {
		return nil, e
	}
	n, ok := getNode(cur.Catalog, r.Node)
	if !ok {
		return nil, problem(404, "未找到主机")
	}
	fp, e := streamPeerID(db, r.Node)
	if e != nil {
		return nil, e
	}
	p := &addressPolicy{addressWatch: addressWatch{Rule: r, Config: check.Config, Host: memberHash(n), Previous: n.Address, Latest: now.Unix(), Phase: "watching"}, Fingerprint: fp}
	if r.Mode == "auto" {
		a := providers[n.ID]
		if a.Node != n.ID || !spec.HealthIP(n.Address) || n.Bind == n.Address {
			return nil, problem(422, "自动换址需要已授权的供应商、公网主地址和独立的监听绑定")
		}
		if !a.valid() || r.Executor != a.Executor {
			return nil, problem(422, "供应商授权无效")
		}
		st, e := status(db, r.Node)
		if e != nil {
			return nil, e
		}
		if !st.Online || st.Diverged || st.Error != "" || !recentInterfaces(st.Resources, now) {
			return nil, problem(409, "请在节点正常在线且网卡已上报后操作")
		}
		pub, _ := interfaceIPs(st.Resources)
		if !slices.Contains(pub, netip.MustParseAddr(n.Address)) {
			return nil, problem(409, "当前公网地址未匹配节点自报网卡")
		}
		if a.Executor != "" {
			key, err := executorReady(db, a.Executor)
			if err != nil {
				return nil, err
			}
			p.ExecutorKey = key
		}
		p.Adapter = memberHash(a)
	}
	return p, nil
}

type providerDispatch struct {
	Node, Encrypted string
	Adapter         addressAdapter
	Order           addressOrder
}

func (s *Server) recoveryTick(ctx context.Context, now time.Time, adapters map[string]addressAdapter, send func(context.Context, addressAdapter, string, addressOrder) addressAnswer) error {
	if !s.appEnabled("observe") {
		return nil
	}
	var req *providerDispatch
	var syncNode string
	s.mu.Lock()
	e := s.db.Update(func(tx *sql.Tx) error {
		book, e := recoveryPolicies(tx)
		if e != nil || len(book) == 0 {
			return e
		}
		changed := false
		for _, id := range slices.Sorted(maps.Keys(book)) {
			p := book[id]
			if p.Rule.Mode == "off" && p.Phase != "sending" && p.Phase != "syncing" && p.Phase != "claimed" {
				continue
			}
			prior := memberHash(p)
			switch p.Phase {
			case "queued":
				if now.Unix() >= p.Trigger+120 {
					p.mark("unknown", "执行节点未在时限内领取，未派发，请核对本机授权", now.Unix())
				}
			case "claimed":
				if now.Unix() >= p.ClaimedAt+60 {
					p.mark("unknown", "执行节点回执超时，禁止重发，请在商家处核实", now.Unix())
				}
			case "sending":
				// A new worker seeing a claimed but unacknowledged request must
				// never replay it after controller or transport failure.
				p.mark("unknown", "请求中断，请先向供应商核实，未自动重发", now.Unix())
			case "syncing":
				j, e := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", p.Job)
				if e != nil {
					return e
				}
				if j.Status == "succeeded" {
					cur, e := current(tx)
					if e != nil {
						return e
					}
					n, ok := getNode(cur.Catalog, id)
					if ok && n.Address == p.Observed {
						p.Previous = n.Address
						p.Host = memberHash(n)
						p.Latest = now.Unix()
						p.Fail = 0
						p.First = 0
						p.mark("synced", "已确认地址、目录与相邻授权", now.Unix())
						if p.Rule.Executor != "" {
							p.Rule.Mode = "off"
							p.Reason += "，一次性授权已结束"
						}
					} else {
						p.mark("sync_failed", "目录已变动，请核对", now.Unix())
					}
				} else if j.Status == "failed" {
					p.mark("sync_failed", "节点未确认，配置已回退", now.Unix())
				}
			case "accepted":
				_, st, err := p.approved(tx, now)
				if observed := replacementObservation(st, p, now, p.Replacement); err == nil && observed != "" {
					p.Observed = observed
					p.mark("observed", "节点已上报新地址，等待同步", now.Unix())
					if p.Rule.AutoSync {
						syncNode = id
					}
				} else if now.Unix()-p.Trigger >= 600 {
					p.mark("unchanged", "长时间未确认变化，请核实供应商状态和费用", now.Unix())
				}
			case "observed":
				if p.Rule.AutoSync {
					syncNode = id
				}
			case "unknown", "sync_failed", "unchanged":
			default:
				check, e := checkRecoveryEndpoint(tx, p.Rule)
				if e != nil || check.Config != p.Config {
					p.Rule.Mode = "off"
					p.mark("invalid", "探测配置或授权失效，已停止自动操作", now.Unix())
					break
				}
				events, e := nodeProbeEvents(tx, id, p.Latest)
				if e != nil {
					return e
				}
				if !p.ingest(events, now.Unix(), check.Interval) {
					break
				}
				adapter := adapters[id]
				n, st, e := p.approved(tx, now)
				if e != nil || p.Adapter != memberHash(adapter) || !p.bound(adapter) || !spec.HealthIP(n.Address) {
					p.mark("alert", "授权、网卡或主机信息已变化，未调用供应商", now.Unix())
					break
				}
				pub, _ := interfaceIPs(st.Resources)
				if !slices.Contains(pub, netip.MustParseAddr(n.Address)) {
					p.mark("alert", "公网地址已变化，请人工核对", now.Unix())
					break
				}
				p.Before = nil
				for _, v := range pub {
					p.Before = append(p.Before, v.String())
				}
				if err := guardHostOperation(tx, id, p.Rule.Executor); err != nil {
					p.mark("alert", "主机或执行节点存在关机授权，未申请换址", now.Unix())
					break
				}
				p.Request = identity.Random()
				p.ClaimedAt = 0
				p.Received = false
				p.Replacement = ""
				p.Observed = ""
				p.Trigger = now.Unix()
				p.Job = ""
				p.Charged = false
				p.Count++
				p.NotBefore = p.Trigger + int64(p.Rule.Cooldown)
				if adapter.Executor != "" {
					p.mark("queued", "等待指定执行节点领取一次性申请", now.Unix())
					persist.Notify(tx, "task", adapter.Executor)
				} else {
					p.mark("sending", "已登记本次申请，等待供应商回执", now.Unix())
					order := addressOrder{Operation: "replace_public_ip", RequestID: p.Request, Instance: adapter.Instance, Previous: n.Address}
					req = &providerDispatch{id, p.Token, adapter, order}
				}
				if e = audit(tx, "admin", "address_requested", id+"/"+p.Request); e != nil {
					return e
				}
			}
			if prior != memberHash(p) {
				changed = true
				p.Version++
			}
			if req != nil || syncNode != "" {
				break
			}
		}
		if changed {
			return persist.Save(tx, addressGuardKey, book)
		}
		return nil
	})
	s.mu.Unlock()
	if e != nil {
		return e
	}
	if syncNode != "" {
		return applyObservedAddress(s, syncNode, now)
	}
	if req == nil {
		return nil
	}
	token, e := providerToken(s.auth.Root.Key, req.Adapter, req.Encrypted)
	active, e2 := recoveryPolicies(s.db)
	if e2 != nil {
		return e2
	}
	x := active[req.Node]
	if ctx.Err() != nil || !s.appEnabled("observe") || e != nil || x == nil || x.Rule.Mode != "auto" || x.Request != req.Order.RequestID || x.Phase != "sending" {
		return nil
	}
	ans := send(ctx, req.Adapter, token, req.Order)
	return s.db.Update(func(tx *sql.Tx) error {
		book, e := recoveryPolicies(tx)
		if e != nil {
			return e
		}
		p := book[req.Node]
		if p == nil || p.Request != req.Order.RequestID || p.Phase != "sending" {
			return nil
		}
		p.response(ans, now.Unix())
		p.Version++
		if e = persist.Save(tx, addressGuardKey, book); e != nil {
			return e
		}
		return audit(tx, "admin", "address_result", req.Node+"/"+p.Phase)
	})
}
