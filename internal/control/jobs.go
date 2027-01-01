package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A pending job pins both versions. Its cursor and the next Node assignment
// are committed together, including during reverse-order compensation.
type deployment struct {
	IX       ixBook `json:"ix_change,omitempty"`
	indexed  bool
	Job      spec.Job
	Next     snapshot
	Previous snapshot
	Deadline time.Time
}

const deadlineReason = "开通任务超时，正在撤销下发，请等待节点确认后核对账单"

func (d *deployment) deadlineMessage() string {
	if d.Job.Actor == ixActor {
		return "中转来源同步超时，正在恢复上次有效的白名单"
	}
	return deadlineReason
}
func (d *deployment) expired(now time.Time) bool {
	return d.Job.Status == "pending" && !d.Deadline.IsZero() && !now.Before(d.Deadline)
}

// The same single-writer transaction serializes expiry and Node ACKs.
// Previously delivered assignments may already have taken effect.
func expireDeployment(tx *sql.Tx) error {
	d, err := active(tx)
	if err != nil || !d.expired(time.Now()) {
		return err
	}
	d.rollback(d.deadlineMessage())
	return d.advance(tx)
}

func (s *Server) preview(actor string, base int64, c spec.Catalog, rollback *int64) (spec.Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out spec.Preview
	cur, e := current(s.db)
	if e != nil {
		return out, e
	}
	if rollback != nil {
		old, err := read[struct{ Catalog spec.Catalog }](s.db, "SELECT body FROM versions WHERE revision=?", *rollback)
		if err != nil {
			return out, err
		}
		base = cur.Revision
		c = old.Catalog
	}
	if base != cur.Revision {
		return out, problem(409, "配置已有更新，请刷新后重新预览")
	}
	var pending bool
	var seeds ixBook
	next, e := checkedCatalogWithIX(s.db, actor, cur, c, &pending)
	if pending && actor == "admin" {
		cur, seeds, e = s.prepareIXDraft(cur, c)
		if e == nil {
			next, e = checkedCatalog(s.db, actor, cur, c)
		}
	}
	if e != nil {
		return out, e
	}
	for id, p := range s.plans {
		if time.Now().After(p.expires) {
			delete(s.plans, id)
		}
	}
	if len(s.plans) >= 128 {
		return out, problem(429, "待确认预览过多，请稍后重试")
	}
	out = spec.Preview{ID: identity.Random(), Plan: next.Plan}
	s.plans[out.ID] = preview{actor: actor, expires: time.Now().Add(5 * time.Minute), base: base, next: next, ix: seeds}
	return out, nil
}

// checkedCatalog is shared by the ordinary preview and the step-by-step
// assistant. It cannot register a plan, consume an approval or submit a job.
func checkedCatalog(db persist.DB, actor string, cur snapshot, c spec.Catalog) (snapshot, error) {
	return checkedCatalogWithIX(db, actor, cur, c, nil)
}
func checkedCatalogWithIX(db persist.DB, actor string, cur snapshot, c spec.Catalog, pending *bool) (snapshot, error) {
	var e error
	if len(c.Nodes) > 1000 || len(c.Services) > spec.MaxServices || len(c.Templates) > 2000 || len(c.Mappings) > 5000 {
		return snapshot{}, problem(400, "本次变更超出资源数量限制")
	}
	c, e = planner.ResolveCatalog(c)
	if e != nil {
		return snapshot{}, problem(422, e.Error())
	}
	if err := authorizeRemoval(db, actor, cur.Catalog, c); err != nil {
		return snapshot{}, err
	}
	plan, e := planner.Build(c, cur.Plan)
	if pending != nil {
		*pending = errors.Is(e, planner.ErrIXPending)
	}
	if e != nil {
		return snapshot{}, problem(422, e.Error())
	}
	if err := checkEntryGuards(db, cur, snapshot{Catalog: c, Plan: plan}); err != nil {
		return snapshot{}, err
	}
	if err := checkSharedPlan(db, plan); err != nil {
		return snapshot{}, err
	}
	if err := guardManagementListeners(db, plan, cur.Plan); err != nil {
		return snapshot{}, err
	}
	plan.Changes = append(plan.Changes, accessChanges(cur.Catalog.AccessGroups, c.AccessGroups)...)
	if !reflect.DeepEqual(c, cur.Catalog) && len(plan.Changes) == 0 {
		plan.Changes = []string{"更新资源目录，不改变当前监听"}
	}

	return snapshot{Catalog: c, Plan: plan}, nil
}

// Removing a registered Node implicitly revokes its certificate. Check twice
// since a pending enrollment may complete between preview and application.
func authorizeRemoval(db persist.DB, actor string, old, next spec.Catalog) error {
	if err := guardForwardChildren(actor, old, next); err != nil {
		return err
	}
	if actor != "admin" && !reflect.DeepEqual(old.AccessGroups, next.AccessGroups) {
		return problem(403, "只有主管理员可以修改共享访问规则组")
	}
	if err := guardAccessRemoval(db, old, next); err != nil {
		return err
	}
	pending, err := pendingSSH(db)
	if err != nil {
		return err
	}
	for id := range pending {
		before, _ := getNode(old, id)
		after, ok := getNode(next, id)
		if !ok || !reflect.DeepEqual(before, after) {
			return problem(409, "节点 "+id+" 正在通过 SSH 接入，请等待结束或取消安装")
		}
	}
	if err := guardStreamProfiles(db, actor, old, next); err != nil {
		return err
	}
	if err := guardWGMembers(db, next); err != nil {
		return err
	}
	if err := guardManagementRelays(db, next); err != nil {
		return err
	}
	if err := guardSelfService(db, actor, old, next); err != nil {
		return err
	}
	if err := guardMetered(db, old, next); err != nil {
		return err
	}
	if err := guardDNSRemoval(db, old, next); err != nil {
		return err
	}
	if err := guardTargetPolicy(db, old, next); err != nil {
		return err
	}
	if err := guardSubscriptions(db, old, next); err != nil {
		return err
	}
	if actor == "admin" {
		return nil
	}
	for _, node := range old.Nodes {
		if _, exists := getNode(next, node.ID); exists {
			continue
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM nodes WHERE id=?", node.ID).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return problem(403, "含身份或登记凭据的节点只能由管理员移除")
		}
	}
	return nil
}

func listeners(p spec.Plan, id string) []spec.Listener {
	var out []spec.Listener
	for _, l := range p.Listeners {
		if l.NodeID == id {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func required(tx *sql.Tx, before, after spec.Plan) ([]string, error) {
	if err := guardManagementListeners(tx, after, before); err != nil {
		return nil, err
	}
	features, err := readFeatures(tx)
	if err != nil {
		return nil, err
	}
	fxpExits := fxpV3PeerChecks(before, after)
	order := slices.Clone(after.Order)
	for _, p := range []spec.Plan{after, before} {
		for _, l := range p.Listeners {
			if !slices.Contains(order, l.NodeID) {
				order = append(order, l.NodeID)
			}
		}
	}
	// Never start a new assignment for a node that may be about to stop.
	// Query once for the whole plan rather than adding a round-trip per node.
	var maintaining map[string]bool
	if len(order) > 0 {
		var err error
		if maintaining, err = pendingMaintenance(tx); err != nil {
			return nil, err
		}
	}
	var comm communicationConfig
	if len(after.Listeners) > 0 {
		if e := tgLoad(tx, communicationKey, &comm); e != nil {
			return nil, e
		}
		if e := guardOfflineRoutes(comm, after); e != nil {
			return nil, e
		}
	}
	var ids []string
	for _, id := range order {
		next, previous := listeners(after, id), listeners(before, id)
		unchanged := reflect.DeepEqual(previous, next)
		if unchanged && !slices.ContainsFunc(next, func(l spec.Listener) bool { return fxpExits[l.ID] }) {
			continue
		}
		if err := features.listeners(id, previous, next); err != nil {
			return nil, err
		}
		n, e := status(tx, id)
		if e != nil {
			return nil, e
		}
		if len(next) > 0 && comm.offline(id).Restricted() && !slices.Contains(n.Drivers, spec.ContinuityFeature) {
			return nil, problem(409, "节点 "+id+" 尚未支持已配置的失联策略")
		}
		if maintaining[id] || n.Update != nil && n.Update.Busy {
			return nil, problem(409, fmt.Sprintf("节点 %s 正在维护，请等任务结束后再下发", id))
		}
		if n.Diverged {
			return nil, problem(409, fmt.Sprintf("节点 %s 版本与控制器不一致，请先核对恢复数据", id))
		}
		if !n.Online {
			return nil, problem(409, fmt.Sprintf("节点 %s 尚未登记或已离线，请先单独保存节点并完成接入", id))
		}
		// Old Nodes ignore restart_token. Require it only for existing
		// listeners whose token changes, including a rollback to an empty token.
		prior := map[string]string{}
		if !slices.Contains(n.Drivers, spec.RestartFeature) {
			for _, l := range previous {
				prior[l.ID] = l.RestartToken
			}
		}
		for _, l := range next {
			if unchanged && !fxpExits[l.ID] {
				continue
			}
			if (l.DrainService != "" || l.Targets.Timed()) && !slices.Contains(n.Drivers, spec.TargetProbeFeature) {
				return nil, problem(409, "节点 "+id+" 需要升级以使用落地健康检查和保留会话")
			}
			if l.HasFamily() && !slices.Contains(n.Drivers, spec.AddressFamilyFeature) {
				return nil, problem(409, "节点 "+id+" 需升级后才能按指定地址族转发")
			}
			if l.Driver == "socat" && l.Protocol != "tcp" && !slices.Contains(n.Drivers, spec.SocatUDPFeature) {
				return nil, problem(409, "节点 "+id+" 未确认 socat 的 UDP 支持")
			}
			if l.UsesAccess() && !slices.Contains(n.Drivers, spec.AccessFeature) {
				return nil, problem(409, "节点 "+id+" 需升级后才能应用访问规则组")
			}
			if l.Native.HasVendor() && !slices.Contains(n.Drivers, spec.VendorExitFeature) {
				return nil, problem(409, "节点 "+id+" 需升级后才能使用商家端口池")
			}
			if l.Native != nil && (!slices.Contains(n.Drivers, spec.NativeExitFeature) || !slices.Contains(n.Drivers, "dispatch-v1")) {
				return nil, problem(409, "节点 "+id+" 需升级后才能使用内置多出口和调度额度")
			}
			if l.Stream != nil && !slices.Contains(n.Drivers, spec.StreamFeature) {
				return nil, problem(409, "节点 "+id+" 未允许 Nginx Stream 隧道")
			}
			if l.SelfTargets != nil && !slices.Contains(n.Drivers, spec.SelfTargetFeature) {
				return nil, problem(409, "节点 "+id+" 尚未支持实际落地地址保护，请先升级")
			}
			if l.ReverseFXP() && (!slices.Contains(n.Drivers, spec.FXPReverseFeature) || !slices.Contains(n.Drivers, "fxp-v2udp")) {
				return nil, problem(409, "节点 "+id+" 不支持 FXP V2 反向连接")
			}
			if l.PrivateFXP() && !slices.Contains(n.Drivers, spec.FXPWGFeature) {
				return nil, problem(409, "节点 "+id+" 缺少 FXP 专网承载授权或能力")
			}
			if feature := l.FXPRouteCapability(); feature != "" && !slices.Contains(n.Drivers, feature) {
				return nil, problem(409, "节点 "+id+" 的 FXP 运行时未通过路径验证 · "+feature)
			}
			if l.WGVersion != 0 && !slices.Contains(n.Drivers, spec.ManagedWGFeature) {
				return nil, problem(409, "节点 "+id+" 不再允许托管 WireGuard")
			}
			if l.FXP != nil && l.FXP.V3Options != nil && !slices.Contains(n.Drivers, spec.FXPOptionsFeature) {
				return nil, problem(409, "节点 "+id+" 不支持逐隧道 FXP V3 连接参数")
			}
			if feature := l.FXP.V3Feature(); feature != "" && !slices.Contains(n.Drivers, feature) {
				return nil, problem(409, "节点 "+id+" 缺少 "+feature+"，请核对 FXP 运行时和两端的明文外层授权")
			}
			if token, ok := prior[l.ID]; ok && token != l.RestartToken {
				return nil, problem(409, "节点 "+id+" 需升级后才能重启线路")
			}
			if l.UsesBonus() && !slices.Contains(n.Drivers, spec.BonusFeature) {
				return nil, problem(409, "节点 "+id+" 需升级以执行独立赠量的到期与核销")
			}
			if l.UsesMeterCredit() && !slices.Contains(n.Drivers, spec.ContinuityFeature) {
				return nil, problem(409, "节点 "+id+" 需要升级后才能执行按量离线保护")
			}
			if len(l.Shared) > 0 && !slices.Contains(n.Drivers, spec.SharedFeature) {
				return nil, problem(409, "节点 "+id+" 需要升级以执行严格共享额度")
			}
			if l.UsesProductRate() && !slices.Contains(n.Drivers, spec.AccountPolicyFeature) {
				return nil, problem(409, "节点 "+id+" 需要升级才能执行商品速率策略")
			}
			if (l.NodeLimits != nil || l.Limits != nil) && !slices.Contains(n.Drivers, "limits-v1") {
				return nil, problem(409, "节点 "+id+" 需要更新才能应用限额策略")
			}
			if l.NodeLimits.ExtendedFilter() && !slices.Contains(n.Drivers, spec.ResponseFilterFeature) {
				return nil, problem(409, "节点 "+id+" 需升级以检查应答和自定义握手窗口")
			}
			if l.NodeLimits.Filtering() && !slices.Contains(n.Drivers, spec.FilterFeature) {
				return nil, problem(409, "节点 "+id+" 需要升级以执行协议拦截")
			}
			if l.NodeLimits.UsesNIC() && (!slices.Contains(n.Drivers, spec.NICLimitFeature) || !slices.Contains(n.Interfaces, l.NodeLimits.Dynamic.Interface)) {
				return nil, problem(409, "节点 "+id+" 需要网卡限速能力及已上报的指定网卡")
			}
			if l.Transport != nil && (!slices.Contains(n.Drivers, "transport-v1") || (l.Transport.FastOpen && !slices.Contains(n.Drivers, "fastopen"))) {
				return nil, problem(409, "节点 "+id+" 缺少所选传输能力")
			}
			if spec.UsesSourceSelection(l.Strategy) && !slices.Contains(n.Drivers, spec.ExitSelectionFeature) {
				return nil, problem(409, "入口 "+id+" 需升级后才能使用随机或来源 IP 哈希出口策略")
			}
			if l.Strategy != "" && !slices.Contains(n.Drivers, "exit-policy-v1") {
				return nil, problem(409, "节点 "+id+" 需更新以支持多出口或反向连接")
			}
			if l.WireGuard != "" && (l.Strategy == "reverse" || l.Strategy == "reverse-accept" || l.Strategy == "reverse-exit") && !slices.Contains(n.Drivers, spec.ReverseWGFeature) {
				return nil, problem(409, "请升级入口和出口以支持 WireGuard 回连")
			}
			if l.WireGuard != "" && !slices.Contains(n.Drivers, "wireguard-v1") {
				return nil, problem(409, "节点 "+id+" 未启用 WireGuard")
			}
			if l.WireGuard != "" && (l.Strategy != "" || l.RelayHop || (l.Role == "transit" && len(l.Allow) > 1)) && !slices.Contains(n.Drivers, "wireguard-mesh-v1") {
				return nil, problem(409, "节点 "+id+" 需升级后才能使用 WireGuard 多节点路径")
			}
			if l.Targets != nil && !slices.Contains(n.Drivers, "targets-v1") {
				return nil, problem(409, "节点 "+id+" 缺少多目标转发能力")
			}
			if l.Tunnel != nil && l.Tunnel.Carrier != "" && l.Tunnel.Carrier != "tls" && !slices.Contains(n.Drivers, "gost-carrier-v1") {
				return nil, problem(409, "节点 "+id+" 需升级后才能使用所选 GOST 承载方式")
			}
			if l.Tunnel.WireGuardCarrier() && !slices.Contains(n.Drivers, spec.GOSTWireGuardFeature) {
				return nil, problem(409, "节点 "+id+" 未上报 "+spec.GOSTWireGuardFeature+"，请核对 WireGuard 双方授权")
			}
			if l.Driver == "fxp-v2udp" && l.FXP != nil && l.FXP.Protocol != "udp" && !slices.Contains(n.Drivers, "fxp-v2-stream-v1") {
				return nil, problem(409, "节点 "+id+" 的 FXP 运行时不支持 V2 TCP 承载")
			}
			if l.RequiresChainV2() && !slices.Contains(n.Drivers, "gost-chain-v2") {
				return nil, problem(409, "节点 "+id+" 需升级后才能使用固定多级、备用中转或组合多落地")
			}
			if len(l.RelayChain) > 0 && !slices.Contains(n.Drivers, "gost-chain-v1") {
				return nil, problem(409, "节点 "+id+" 缺少多级隧道能力")
			}
			if l.Driver == "iptables" && l.Meter && !slices.Contains(n.Drivers, "ipt-meter-v1") {
				return nil, problem(409, "节点 "+id+" 不支持 iptables 计量，请检查版本与内核权限")
			}
			if l.Driver == "nftables" && l.Meter && !slices.Contains(n.Drivers, "nft-meter-v1") {
				return nil, problem(409, "节点 "+id+" 不支持 nftables 计量，请检查版本与内核权限")
			}
			driver := l.Driver
			if l.Tunnel != nil {
				driver = "gost-relay"
			}
			if !slices.Contains(n.Drivers, driver) {
				return nil, problem(409, fmt.Sprintf("节点 %s 未提供 %s 驱动", id, driver))
			}
		}
		if !unchanged {
			ids = append(ids, id)
		}
	}
	if err := checkGOSTWGPeers(tx, after, ids); err != nil {
		return nil, err
	}
	return ids, nil
}

func active(db persist.DB) (deployment, error) {
	return loadDeployment(db, nil)
}
func (s *Server) apply(actor, id string) (spec.Job, error) { return s.applyInSession(actor, id, "") }
func (s *Server) applyInSession(actor, id, session string) (spec.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result spec.Job
	err := s.db.Update(func(tx *sql.Tx) error {
		old, e := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", id)
		if e == nil && old.Actor == actor {
			result = old
			return nil
		}
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		p, ok := s.plans[id]
		if !ok || p.actor != actor || time.Now().After(p.expires) {
			return problem(409, "预览不存在或已过期，请重新预览")
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "另一变更仍在执行或回退中")
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if cur.Revision != p.base {
			return problem(409, "原版本已改变，请重新预览")
		}
		if !sameIXSources(cur.Plan, p.next.Plan, p.ix) {
			return problem(409, "出站来源已有更新，请重新预览")
		}
		if p.session != "" && !time.Now().Before(s.sessions[session]) {
			return problem(401, "登录已过期")
		}
		if err := verifyConsolePlan(tx, cur, p, session); err != nil {
			return err
		}
		if err := authorizeRemoval(tx, actor, cur.Catalog, p.next.Catalog); err != nil {
			return err
		}
		ids, e := required(tx, cur.Plan, p.next.Plan)
		if e != nil {
			return e
		}
		if e := s.confirmPluginOperation(tx, cur, p, ids); e != nil {
			return e
		}
		result, e = startDeploymentIX(tx, actor, id, cur, p.next, ids, p.ix)
		return e
	})
	if err == nil {
		delete(s.plans, id)
	}
	return result, err
}

// Caller owns the writer transaction and has checked the principal, base
// revision, active deployment, protected resources and required nodes.
func startDeployment(tx *sql.Tx, actor, id string, cur, next snapshot, ids []string) (spec.Job, error) {
	return startDeploymentIX(tx, actor, id, cur, next, ids, nil)
}

func startDeploymentIX(tx *sql.Tx, actor, id string, cur, next snapshot, ids []string, ix ixBook) (spec.Job, error) {
	if err := guardTargetPolicy(tx, cur.Catalog, next.Catalog); err != nil {
		return spec.Job{}, err
	}
	if err := checkSharedPlan(tx, next.Plan); err != nil {
		return spec.Job{}, err
	}
	j := spec.Job{ID: id, Status: "pending", Nodes: ids, Changes: next.Plan.Changes, Actor: actor, CreatedAt: time.Now().UTC()}
	row, err := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", id, "{}")
	if err != nil {
		return spec.Job{}, err
	}
	j.Revision, err = row.LastInsertId()
	if err != nil {
		return spec.Job{}, err
	}
	next.Revision = j.Revision
	d := deployment{Job: j, Next: next, Previous: cur, IX: ix}
	if actor == ixActor && len(ix) > 0 {
		d.Deadline = time.Now().Add(60 * time.Second)
	}
	if err = audit(tx, actor, "apply", id); err != nil {
		return spec.Job{}, err
	}
	if err = d.advance(tx); err != nil {
		return spec.Job{}, err
	}
	return d.Job, nil
}

func (s *Server) cancel(actor, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != id || d.Job.Status != "pending" {
			return problem(409, "当前作业不可取消")
		}
		if e = audit(tx, actor, "cancel", id); e != nil {
			return e
		}
		d.rollback("管理员取消变更")
		return d.advance(tx)
	})
}
func (d *deployment) rollback(why string) {
	d.Job.Error = why
	d.Job.Status = "rolling_back"
	// The in-flight Node may have applied without returning its acknowledgement.
	d.Job.Nodes = slices.Clone(d.Job.Nodes[:d.Job.Completed+1])
	slices.Reverse(d.Job.Nodes)
	d.Job.Completed = 0
}
func (d *deployment) advance(tx *sql.Tx) error {
	j := &d.Job
	j.UpdatedAt = time.Now().UTC()
	if j.Completed == 0 && j.Status == "pending" {
		if err := guardForwardChildren(j.Actor, d.Previous.Catalog, d.Next.Catalog); err != nil {
			return err
		}
		if err := checkEntryGuards(tx, d.Previous, d.Next); err != nil {
			return err
		}
		if err := checkMeterBindings(tx, d.Next); err != nil {
			return err
		}
		if err := checkSharedPlan(tx, d.Next.Plan); err != nil {
			return err
		}
	}
	if j.Completed == len(j.Nodes) {
		if j.Status == "pending" {
			if e := commitAddressSync(tx, *d); e != nil {
				return e
			}
			if e := ixPersist(tx, d.IX); e != nil {
				return e
			}
			if e := commitVersion(tx, d.Next, *j); e != nil {
				return e
			}
			j.Status = "succeeded"
		} else {
			j.Status = "failed"
			if e := audit(tx, j.Actor, "rolled_back", j.ID); e != nil {
				return e
			}
		}
		if err := completeForwardJob(tx, *j, j.Status == "succeeded"); err != nil {
			return err
		}
		if d.indexed {
			if _, e := tx.Exec("DELETE FROM kv WHERE k='deployment-progress'"); e != nil {
				return e
			}
		}
		if _, e := tx.Exec("DELETE FROM kv WHERE k='deployment'"); e != nil {
			return e
		}
	} else {
		id := j.Nodes[j.Completed]
		snap, gen := d.Next, 2*j.Revision
		if j.Status == "rolling_back" {
			snap = d.Previous
			gen++
		}
		a := spec.Assignment{Operation: identity.Random(), Generation: gen, Revision: snap.Revision, Listeners: listeners(snap.Plan, id)}
		groups, err := access.Assigned(snap.Catalog.AccessGroups, a.Listeners)
		if err != nil {
			return err
		}
		a.AccessGroups = groups
		if e := hydrate(tx, &a); e != nil {
			return e
		}
		b, e := json.Marshal(a)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO assignments VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", id, b); e != nil {
			return e
		}
		if e = persist.Save(tx, "assignment-head/"+id, summarizeAssignment(a)); e != nil {
			return e
		}
		persist.Notify(tx, "assignment", id)
		if e = d.persistProgress(tx); e != nil {
			return e
		}
	}
	b, e := json.Marshal(jobSummary(*j))
	if e != nil {
		return e
	}
	_, e = tx.Exec("UPDATE jobs SET body=? WHERE id=?", b, j.ID)
	return e
}

type relaySecret struct {
	CA                 string
	Server             identity.Pair
	Username, Password string
}

// Inject per-tunnel secrets only in the specific Node delivery, never into
// the preview, audit trail or the catalog returned to administration clients.
func hydrate(tx *sql.Tx, a *spec.Assignment) error {
	granted := map[string]bool{}
	for i := range a.Listeners {
		l := &a.Listeners[i]
		if l.Native.HasVendor() {
			for _, edge := range l.Native.Branches {
				if edge.Mapping == "" {
					continue
				}
				// Keep eligibility for delayed batches from retired workers. A Node
				// never assigned this supplier cannot steer its quota by reporting it.
				key := vendorGrantKey(l.NodeID, edge.NodeID)
				if !granted[key] {
					if e := persist.Save(tx, key, true); e != nil {
						return e
					}
					granted[key] = true
				}
			}
		}
		if l.Native != nil && l.Protocol != "tcp" {
			// Copy the plan descriptor before adding per-listener probe secrets.
			route := *l.Native
			l.Native = &route
			route.Checks = map[string]string{}
			ids := []string{l.ID}
			if l.Role == "entry" {
				ids = nil
				for _, br := range route.Branches {
					if br.Mapping == "" {
						ids = append(ids, br.ListenerID)
					}
				}
			}
			for _, id := range ids {
				name := "native-check/" + id
				var key string
				err := persist.Load(tx, name, &key)
				if errors.Is(err, sql.ErrNoRows) {
					key = identity.Hash(identity.Random() + identity.Random() + identity.Random())
					err = persist.Save(tx, name, key)
				}
				if err != nil {
					return err
				}
				route.Checks[id] = key
			}
		}
		if l.FXP != nil {
			v := *l.FXP
			l.FXP = &v
			l.FXPAlternates = slices.Clone(l.FXPAlternates)
			for k := -1; k < len(l.FXPAlternates); k++ {
				target := l.FXP
				if k >= 0 {
					target = &l.FXPAlternates[k]
				}
				if target.LinkID == "" || !spec.FXPDriver(l.Driver) {
					return errors.New("FXP 承载未授权")
				}
				key := "fxp-link/" + target.LinkID
				err := persist.Load(tx, key, &target.Key)
				if errors.Is(err, sql.ErrNoRows) {
					target.Key = identity.Hash(identity.Random() + identity.Random() + identity.Random())
					err = persist.Save(tx, key, target.Key)
				}
				if err != nil {
					return err
				}
			}
		}
		if l.Tunnel != nil {
			t := *l.Tunnel
			l.Tunnel = &t
			if err := hydrateTunnel(tx, l.Tunnel); err != nil {
				return err
			}
		}
		l.RelayPaths = slices.Clone(l.RelayPaths)
		for j := range l.RelayPaths {
			branch := &l.RelayPaths[j]
			branch.RelayChain = slices.Clone(branch.RelayChain)
			branch.Exits = slices.Clone(branch.Exits)
			for _, segments := range [][]spec.Tunnel{branch.RelayChain, branch.Exits} {
				for k := range segments {
					if err := hydrateTunnel(tx, &segments[k]); err != nil {
						return err
					}
				}
			}
		}
		l.RelayChain = slices.Clone(l.RelayChain)
		for j := range l.RelayChain {
			if err := hydrateTunnel(tx, &l.RelayChain[j]); err != nil {
				return err
			}
		}
		l.Alternatives = slices.Clone(l.Alternatives)
		for j := range l.Alternatives {
			if err := hydrateTunnel(tx, &l.Alternatives[j]); err != nil {
				return err
			}
		}
	}
	return nil
}
func hydrateTunnel(tx *sql.Tx, t *spec.Tunnel) error {
	key := t.RelayID
	if key == "" {
		return errors.New("找不到隧道出口")
	}
	if t.WireGuardCarrier() {
		if t.HasCredentials() {
			return errors.New("WireGuard 专用承载不能包含 Relay 凭据")
		}
		return nil
	}
	t.ServerName = "relay.hopaxis.internal"
	var secret relaySecret
	err := persist.Load(tx, "relay/"+key, &secret)
	if errors.Is(err, sql.ErrNoRows) {
		ca, e := identity.Authority("HopAxis Relay")
		if e != nil {
			return e
		}
		cert, e := ca.Server(t.ServerName, t.ServerName)
		if e != nil {
			return e
		}
		secret = relaySecret{ca.Cert, cert, identity.Random(), identity.Random()}
		err = persist.Save(tx, "relay/"+key, secret)
	}
	if err != nil {
		return err
	}
	t.Username, t.Password = secret.Username, secret.Password
	if t.Endpoint == "" {
		t.Cert, t.Key = secret.Server.Cert, secret.Server.Key
	} else {
		t.CA = secret.CA
	}
	return nil
}
