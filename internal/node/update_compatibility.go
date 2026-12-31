package node

import (
	"errors"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// An authenticated older controller may not know which limits survived on
// this machine. Check local state as well as the current exchange. Docker
// checks twice, before submission and before acknowledging the backup.
func (n *Node) allowUpdate(target string, reply spec.Reply) error {
	if (n.channel.Mode == nodechannel.WSS || n.viaWSS.Load()) && target != nodechannel.MinimumVersion && !updatecenter.Newer(target, nodechannel.MinimumVersion) {
		return errors.New("目标版本不支持 HTTPS 反代管理通道，请先验证直连双向 TLS")
	}
	if target != spec.ContinuityVersion && !updatecenter.Newer(target, spec.ContinuityVersion) {
		if slices.ContainsFunc(n.applied.Listeners, spec.Listener.UsesMeterCredit) {
			return errors.New("请先结清按量离线预留并等待额度归还")
		}
		p := n.continuity.policy
		if p.Restricted() || p.CheckpointSeconds != 0 || reply.OfflinePolicy != nil {
			return errors.New("请先恢复默认失联策略和落盘周期并等待节点确认")
		}
	}
	advanced := func(v spec.AccountLimit) bool { return v.AccountThresholds != (spec.AccountThresholds{}) }
	if target != "v2.4.0" && !updatecenter.Newer(target, "v2.4.0") && (slices.ContainsFunc(n.accountLimits, advanced) || slices.ContainsFunc(reply.AccountLimits, advanced)) {
		return errors.New("请先解除账户截止日与活跃来源门槛并等待节点确认")
	}
	if target != "v2.4.0" && !updatecenter.Newer(target, "v2.4.0") && slices.ContainsFunc(n.applied.Listeners, spec.Listener.Requires24) {
		return errors.New("旧版无法执行访问规则组或新版转发策略，请先迁移并确认节点配置")
	}
	if updatecenter.Newer(target, "v2.2.0") {
		return nil
	}
	for _, l := range n.applied.Listeners {
		if scope := l.LegacyBlock(); scope != "" {
			return errors.New("旧版无法执行" + scope + "，请先迁移线路并确认回执")
		}
	}
	for _, wg := range n.managedWG.states {
		if wg.Key != "" || wg.Active != nil {
			return errors.New("请先撤销本机托管专网并等待确认")
		}
	}
	limited := func(x spec.AccountLimit) bool { return x.MaxIPs > 0 || x.MaxConnections > 0 }
	switch {
	case n.entryDigest != "" || reply.EntryGate != nil && reply.EntryGate.Digest() != "":
		return errors.New("请先处理入口停用或调度限制并等待确认")
	case slices.ContainsFunc(n.accountLimits, limited) || slices.ContainsFunc(reply.AccountLimits, limited):
		return errors.New("旧版无法执行账户 IP 和连接数限制")
	case n.driver != nil && n.driver.SharedActive() || len(reply.SharedLeases) != 0:
		return errors.New("请先等待本机共享额度完成交接")
	case n.ingress.current != nil || n.ingress.installing != nil || reply.Ingress != nil:
		return errors.New("请先清除区域入站授权并等待确认")
	case n.power.offer != nil || reply.Power != nil:
		return errors.New("请先取消待处理的整机关机操作")
	case reply.ManagedWG != nil:
		return errors.New("请等待托管专网操作完成")
	}
	return nil
}
