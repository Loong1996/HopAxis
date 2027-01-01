package spec

// LegacyBlock explains why a 2.2.0 executor must not reload the persisted
// assignment. Its decoder accepts unknown JSON members but cannot enforce them.
// This list is shared by the scheduler and both Node update paths.
func (l Listener) LegacyBlock() string {
	switch {
	case l.Native != nil:
		return "内置多出口"
	case l.Requires24() && !l.UsesAccess():
		return "新版转发策略"
	case l.UsesAccess():
		return "访问规则组"
	case l.SelfTargets != nil:
		return "自助规则落地限制"
	case len(l.Shared) > 0:
		return "跨入口共享额度"
	case l.NodeLimits.Filtering():
		return "主机协议过滤"
	case l.UsesBonus():
		return "独立赠量"
	case l.WGVersion != 0:
		return "托管专网"
	case l.Stream != nil:
		return "Nginx Stream 隧道"
	case l.FXP != nil && l.FXP.Routed || len(l.FXPAlternates) > 0:
		return "FXP 多跳或策略出口"
	case UsesSourceSelection(l.Strategy):
		return "按来源或随机选路"
	case l.WireGuard != "" && (l.Strategy == "reverse" || l.Strategy == "reverse-accept" || l.Strategy == "reverse-exit"):
		return "WireGuard 回连"
	}
	return ""
}
