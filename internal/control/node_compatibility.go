package control

import (
	"os"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// Compute once per maintenance batch. Restrictions on unrelated executors
// should not prevent a phased rollback of otherwise compatible Nodes.
func legacyNodeBlocks(db persist.DB) (map[string]string, error) {
	cur, err := current(db)
	if err != nil {
		return nil, err
	}
	blocks := map[string]string{}
	rules, err := accountLimitRules(db)
	if err != nil {
		return nil, err
	}
	limited := map[string]bool{}
	for _, r := range rules {
		if r.Enabled && r.admission() {
			limited["portal-"+r.Account] = true
			limited["selfservice-"+r.Account] = true
		}
	}
	if len(limited) > 0 {
		grants, err := meteredLoad(db)
		if err != nil {
			return nil, err
		}
		for _, g := range grants {
			if g != nil && limited["portal-"+g.Account] {
				limited["metered-"+g.ID] = true
			}
		}
	}
	restricted := map[string]bool{}
	for _, s := range cur.Catalog.Services {
		if limited[s.Owner] {
			restricted[s.ID] = true
		}
	}
	for _, l := range cur.Plan.Listeners {
		if reason := l.LegacyBlock(); reason != "" {
			blocks[l.NodeID] = reason
		} else if l.Role == "entry" && restricted[l.ServiceID] {
			blocks[l.NodeID] = "账户 IP 或连接限制"
		}
	}
	entries, err := entryControl(db)
	if err != nil {
		return nil, err
	}
	quota, err := loadDispatch(db)
	if err != nil {
		return nil, err
	}
	for node, targets := range entryTopology(cur) {
		r := quota[node].Rule
		if gate := computeEntryGate(targets, entries, r.Enabled && r.IncludeEntries); gate.Digest() != "" {
			blocks[node] = "入口组停用或入口额度调度"
		}
	}
	wg, err := loadManagedWG(db)
	if err != nil {
		return nil, err
	}
	for _, g := range wg.Networks {
		for id := range g.Peers {
			blocks[id] = "托管专网"
		}
		for id := range g.Remove {
			blocks[id] = "托管专网清理回执"
		}
	}
	hosts, err := ingressHosts(db)
	if err != nil {
		return nil, err
	}
	for _, id := range hosts {
		x, e := ingressRead(db, id)
		if e != nil {
			return nil, e
		}
		if x.Active != nil || x.Pending != nil {
			blocks[id] = "区域入站授权"
		}
	}
	power, err := powerLoad(db)
	if err != nil {
		return nil, err
	}
	for id, p := range power {
		if p != nil && p.Enabled {
			blocks[id] = "整机关机授权"
		}
	}
	return blocks, nil
}

type maintenanceChecks struct {
	credit        map[string]bool
	communication *communicationConfig
	legacy        map[string]string
	access        map[string]bool
}

// New admission groups have a different version boundary from 2.2 limits.
// Check the affected node only, at both enqueue and actual dispatch.
func checkMaintenanceVersion(db persist.DB, id, target string, cache *maintenanceChecks) error {
	if target != pasteMin && !updatecenter.Newer(target, pasteMin) {
		st, err := status(db, id)
		if err != nil {
			return err
		}
		if st.ViaWSS {
			return channelRollbackBlocked(id)
		}
	}
	if target != spec.ContinuityVersion && !updatecenter.Newer(target, spec.ContinuityVersion) {
		if cache.credit == nil {
			cache.credit = map[string]bool{}
			var index map[string]allocationPolicy
			if err := tgLoad(db, allocationIndexKey, &index); err != nil {
				return err
			}
			for _, a := range index {
				if a.Policy.MeterCredit() {
					for node := range a.Nodes {
						cache.credit[node] = true
					}
				}
			}
		}
		if cache.credit[id] {
			return problem(409, "节点 "+id+" 仍在执行按量离线保护，请先结清")
		}
		if cache.communication == nil {
			var c communicationConfig
			if err := tgLoad(db, communicationKey, &c); err != nil {
				return err
			}
			cache.communication = &c
		}
		if _, ok := cache.communication.Offline[id]; ok {
			return problem(409, "节点 "+id+" 需要先恢复默认失联策略和落盘周期")
		}
	}
	if target == "v2.4.0" || updatecenter.Newer(target, "v2.4.0") {
		return nil
	}
	if !updatecenter.Newer(target, "v2.2.0") {
		blocks := cache.legacy
		if blocks == nil {
			var e error
			if blocks, e = legacyNodeBlocks(db); e != nil {
				return e
			}
			cache.legacy = blocks
		}
		return legacyNodeCheck(db, id, blocks)
	}
	blocks := cache.access
	if blocks == nil {
		cur, e := current(db)
		if e != nil {
			return e
		}
		blocks = map[string]bool{}
		for _, l := range cur.Plan.Listeners {
			if l.Requires24() {
				blocks[l.NodeID] = true
			}
		}
		cache.access = blocks
	}
	if blocks[id] {
		return problem(409, "节点 "+id+" 正在执行访问规则组或新版转发策略，请先迁移并确认配置")
	}
	return nil
}

func legacyNodeCheck(db persist.DB, id string, blocks map[string]string) error {
	if reason := blocks[id]; reason != "" {
		return problem(409, "节点 "+id+" 仍使用"+reason+"，请先处理并确认回执再切换到旧版")
	}
	var g entryReceipt
	if err := tgLoad(db, entryState+id, &g); err != nil {
		return err
	}
	if g.Applied != "" || g.Desired != "" {
		return problem(409, "节点 "+id+" 仍有未解除的入口限制，请等待回执")
	}
	return nil
}

func operatorRollbackWarnings(db persist.DB) ([]string, error) {
	out := []string{}
	p, err := loadBotPolicy(db)
	if err != nil {
		return nil, err
	}
	if p.Version != 0 {
		cfg := appDefaults("full")
		if err = tgLoad(db, appKey, &cfg); err != nil {
			return nil, err
		}
		if cfg.Status["bots"] == "enabled" && (p.Telegram.Paused || p.Discord.Paused ||
			!p.Telegram.Writes && os.Getenv(tgWrites) == "1") {
			out = append(out, "旧版不识别私聊停用与写入限制，请先在应用中心停用个人机器人")
		}
	}
	var pending spec.EntryVisibility
	if err = entryPending(db, &pending); err != nil {
		return nil, err
	}
	if len(pending.Applied) > 0 {
		out = append(out, "请等待所有节点确认解除入口停用与额度调度")
	}
	return out, nil
}

func dispatchLegacyRisk(p dispatchPolicy, at time.Time) bool {
	if !p.Rule.Enabled {
		return false
	}
	if p.Rule.IncludeEntries || p.Rule.StopThreshold > 0 || p.Rule.WarnThreshold > 0 || strings.TrimSpace(p.Rule.Interface) != "" {
		return true
	}
	start, _ := p.Rule.window(at)
	for _, a := range p.Adjustments {
		if a.Period == start && a.Direction == p.Rule.Direction && a.Interface == p.Rule.Interface {
			return true
		}
	}
	return false
}
func init() { registerRollbackCheck("operations", operatorRollbackWarnings) }
