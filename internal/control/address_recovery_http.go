package control

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type recoveryCheck struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Seconds int    `json:"seconds"`
}
type recoveryOverview struct {
	Executor   string          `json:"executor,omitempty"`
	Ready      bool            `json:"executor_ready"`
	Node       string          `json:"node"`
	IP         string          `json:"ip"`
	Review     string          `json:"review"`
	Provider   string          `json:"provider,omitempty"`
	MaxCost    string          `json:"max_cost,omitempty"`
	Restart    bool            `json:"may_reboot"`
	Configured bool            `json:"configured"`
	Checks     []recoveryCheck `json:"checks"`
	Status     addressWatch    `json:"status"`
	Affected   int             `json:"affected"`
}

func recoveryView(tx *sql.Tx, id string, a addressAdapter, watch *addressPolicy) (recoveryOverview, error) {
	var v recoveryOverview
	cur, e := current(tx)
	if e != nil {
		return v, e
	}
	n, ok := getNode(cur.Catalog, id)
	if !ok {
		return v, problem(404, "未找到主机")
	}
	v.Node, v.IP = n.ID, n.Address
	v.Executor = a.Executor
	if a.Executor != "" {
		_, err := executorReady(tx, a.Executor)
		v.Ready = err == nil
	}
	v.Status.Rule = addressRule{Node: id, Failures: 3, Seconds: 120, Recoveries: 2, Daily: 1, Cooldown: 6 * 3600, Mode: "off"}
	if watch != nil {
		v.Status = watch.addressWatch
		v.Configured = watch.bound(a) && watch.Adapter == memberHash(a)
	}
	v.Provider, v.MaxCost, v.Restart = a.Name, a.MaxCost, a.MayReboot
	b, e := readHealth(tx, id)
	if e != nil {
		return v, e
	}
	for _, c := range b.Checks {
		if c.Enabled && b.permits(c.healthCheckSpec) && (c.Endpoint.Kind == "ping" || c.Endpoint.Kind == "tcping") {
			v.Checks = append(v.Checks, recoveryCheck{c.ID, c.Alias, c.Endpoint.Kind, c.Interval})
		}
	}
	for _, l := range cur.Plan.Listeners {
		if l.NodeID == id {
			v.Affected++
		}
	}
	var executorKey string
	if a.Executor != "" {
		executorKey, _ = streamPeerID(tx, a.Executor)
	}
	targetKey, _ := streamPeerID(tx, id)
	v.Review = memberHash([]any{cur.Revision, n, a, v.Status.Version, b.Version, v.Checks, executorKey, targetKey})
	return v, nil
}
func (s *Server) recoveryChange(tx *sql.Tx, c addressAction, adapters map[string]addressAdapter, now time.Time) (recoveryOverview, error) {
	var empty recoveryOverview
	book, e := recoveryPolicies(tx)
	if e != nil {
		return empty, e
	}
	id := c.Rule.Node
	p := book[id]
	a := adapters[id]
	view, e := recoveryView(tx, id, a, p)
	if e != nil {
		return empty, e
	}
	if c.Action != "stop" && (view.Review != c.Review || view.Status.Version != c.Version || c.Confirm != id) {
		return empty, problem(409, "授权或目录已改变，请刷新并输入主机编号确认")
	}
	switch c.Action {
	case "stop":
		if p == nil {
			return view, nil
		}
		p.Rule.Mode = "off"
		p.Rule.AutoSync = false
		p.Token = ""
		if !p.pending() || p.Phase == "queued" {
			p.mark("stopped", "紧急停止，绑定凭据已清除", now.Unix())
		} else {
			p.Reason = "后续操作和自动同步已停止，仍需核实已受理的申请"
		}
	case "configure":
		if e := featureCheck(tx, "address", id); e != nil {
			return empty, e
		}
		if p != nil && p.pending() {
			return empty, problem(409, "已有未核清的换址申请，禁止再次激活")
		}
		cur, e := current(tx)
		if e != nil {
			return empty, e
		}
		cfg, e := validateRecovery(tx, cur, c.Rule, adapters, now)
		if e != nil {
			return empty, e
		}
		if p != nil {
			cfg.Version = p.Version
			cfg.Today = p.Today
			cfg.Count = p.Count
			cfg.NotBefore = p.NotBefore
			cfg.History = p.History
		}
		if c.Rule.Mode == "auto" && a.Executor != "" && c.Token != "" {
			return empty, problem(422, "指定节点执行时禁止上传凭据")
		}
		if c.Rule.Mode == "auto" {
			if e = guardHostOperation(tx, id, a.Executor); e != nil {
				return empty, e
			}
		}
		if c.Rule.Mode == "auto" && a.Executor == "" {
			if c.Token != "" {
				if !validProviderToken(c.Token) {
					return empty, problem(422, "供应商密钥格式无效")
				}
				cfg.Token, e = identity.SealMaterial(s.auth.Root.Key, addressCredential(a), c.Token)
				if e != nil {
					return empty, e
				}
			} else if p != nil && p.Adapter == cfg.Adapter && p.Fingerprint == cfg.Fingerprint {
				cfg.Token = p.Token
			}
			if cfg.Token == "" {
				return empty, problem(422, "请重新提供此主机的供应商密钥")
			}
		}
		p = cfg
		p.mark("watching", "", now.Unix())
	case "sync":
		if p == nil || !slices.Contains([]string{"unknown", "accepted", "observed", "unchanged", "sync_failed"}, p.Phase) || !spec.HealthIP(c.NewIP) || p.Rule.Mode == "off" {
			return empty, problem(409, "请先核对主机、地址和申请状态")
		}
		_, st, e := p.approved(tx, now)
		if e != nil || replacementObservation(st, p, now, c.NewIP) != c.NewIP {
			return empty, problem(409, "请核对节点网卡，新地址未确认或旧地址仍存在")
		}
		p.Observed = c.NewIP
		p.mark("observed", "已人工核实网卡地址", now.Unix())
	case "close":
		if p == nil || !p.pending() || p.Phase == "queued" || p.Phase == "claimed" || p.Phase == "sending" || p.Phase == "syncing" {
			return empty, problem(409, "本申请不能人工结案")
		}
		p.Rule.Mode = "off"
		p.Token = ""
		p.mark("closed", "管理员已在供应商处核实，未自动修改地址", now.Unix())
	default:
		return empty, problem(422, "无效操作")
	}
	p.Version++
	book[id] = p
	if e = persist.Save(tx, addressGuardKey, book); e != nil {
		return empty, e
	}
	if e = audit(tx, "admin", "address_"+c.Action, id); e != nil {
		return empty, e
	}
	return recoveryView(tx, id, a, p)
}
func (s *Server) addressRoutes(m *http.ServeMux) {
	s.adminRoute(m, "GET /address-recovery", func(r *http.Request) (any, error) {
		id := r.URL.Query().Get("node")
		a, _ := addressProviders(s.db)
		var out recoveryOverview
		err := s.db.Update(func(tx *sql.Tx) error {
			book, e := recoveryPolicies(tx)
			if e != nil {
				return e
			}
			out, e = recoveryView(tx, id, a[id], book[id])
			return e
		})
		return out, err
	})
	s.adminRoute(m, "POST /address-recovery", func(r *http.Request) (any, error) {
		var c addressAction
		if e := decode(r, &c); e != nil {
			return nil, e
		}
		a, e := addressProviders(s.db)
		if e != nil && c.Action == "configure" && c.Rule.Mode == "auto" {
			return nil, problem(409, "本机供应商授权文件不可用")
		}
		var out recoveryOverview
		s.mu.Lock()
		e = s.db.Update(func(tx *sql.Tx) error {
			if !time.Now().Before(s.sessions[browserHash(r, cookieName)]) {
				return problem(401, "管理员会话已过期")
			}
			var err error
			out, err = s.recoveryChange(tx, c, a, time.Now())
			return err
		})
		s.mu.Unlock()
		if e == nil && c.Action == "sync" {
			e = applyObservedAddress(s, c.Rule.Node, time.Now())
		}
		return out, e
	})
}
func disableAddressWatch(tx *sql.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	v, e := recoveryPolicies(tx)
	if e != nil {
		return e
	}
	change := false
	for id, p := range v {
		if p != nil && (slices.Contains(ids, id) || slices.Contains(ids, p.Rule.Executor)) {
			p.Token = ""
			p.Rule.Mode = "off"
			p.Rule.AutoSync = false
			p.Version++
			if !slices.Contains(ids, id) && p.pending() && p.Phase != "queued" {
				p.mark("unknown", "身份已撤销，无法继续处理。请核实此前申请和费用后结案", time.Now().Unix())
			} else {
				p.mark("revoked", "原身份已撤销，新节点需单独授权", time.Now().Unix())
			}
			change = true
		}
	}
	if change {
		return persist.Save(tx, addressGuardKey, v)
	}
	return nil
}
func addressAlerts(db persist.DB, next map[string]string) error {
	book, e := recoveryPolicies(db)
	if e != nil {
		return e
	}
	for id, row := range book {
		if row.Rule.Mode != "off" && row.Incident {
			next["recovery/"+id] = id + " · 国内连通检查 · " + row.Phase + " " + row.Reason
		}
	}
	return nil
}
func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("POST /api/v2/node/address-recovery", s.recoveryReceipt)
	}})
	register(module{App: "observe", Routes: (*Server).addressRoutes, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				adapters, _ := addressProviders(s.db)
				if e := s.recoveryTick(ctx, now, adapters, sendAddressOrder); e != nil && ctx.Err() == nil {
					_ = audit(s.db, "system", "address_reconcile_failed", "check storage")
				}
			}
		}
	}})
	registerRollbackCheck("address-recovery", func(db persist.DB) ([]string, error) {
		v, e := recoveryPolicies(db)
		if e != nil {
			return nil, e
		}
		for _, p := range v {
			if p.Rule.Mode == "auto" || p.pending() {
				return []string{"请停止自动换址并核清未确认申请"}, nil
			}
		}
		return nil, nil
	})
}
