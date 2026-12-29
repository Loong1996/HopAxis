package assistant

import "fmt"

// Check is console-only. Neither suggestions nor routing information enter
// the model or the MCP report.
type Check struct {
	Page string `json:"page"`
	Text string `json:"text"`
}

func (r Report) Checks() []Check {
	checks := []Check{}
	add := func(page, format string, args ...any) {
		checks = append(checks, Check{page, fmt.Sprintf(format, args...)})
	}
	if h := r.Health; h != nil {
		if h.Affected > 0 {
			add("activity", "核对关联节点的心跳、上报错误、配置偏离及计量与限速执行状态。多条线路可能共用同一节点。")
		}
		if h.Unplanned > 0 {
			add("routes", "存在已启用但无计划监听的线路，请核对模板和入口分配。")
		}
	}
	if q := r.Quota; q != nil {
		if q.Excluded+q.Near > 0 {
			add("dispatch-quota", "检查调度候选余量及重置日。退出调度只影响动态候选，不会停用固定线路。")
		}
		if q.Missing+q.Gap > 0 {
			add("activity", "无记录或计量异常时不能推断剩余额度。已确认退出的节点即使后续出现缺口，本周期仍计入退出。")
		}
	}
	if n := r.Nodes; n != nil {
		if n.Offline > 0 {
			add("activity", "%d 个节点离线，核对最后心跳时间，并检查是否集中在同一批变更之后。", n.Offline)
		}
		if n.Errors > 0 {
			add("activity", "在线异常按原因统计（可重叠）：节点错误 %d，计量错误 %d，配置偏离 %d，限制执行错误 %d。请逐项核对节点上报。", n.NodeErrors, n.MeterErrors, n.Diverged, n.LimitErrors)
		}
		if n.Limited > 0 {
			add("resources", "%d 个在线节点处于动态限速，请核对触发阈值和解除条件。", n.Limited)
		}
		if n.Unenrolled > 0 {
			add("resources", "%d 个节点尚未接入，请核对注册进度。待接入节点不计入离线数。", n.Unenrolled)
		}
	}
	if v := r.Routes; v != nil && v.Services > 0 {
		if v.Services == v.Disabled {
			add("routes", "全部 %d 条线路均已停用，请核对预期启用范围。", v.Services)
		} else if v.Routes == 0 || v.Listeners == 0 {
			add("routes", "%d 条线路已启用，计划含 %d 条路径和 %d 个监听。请核对模板与入口分配。", v.Services-v.Disabled, v.Routes, v.Listeners)
		}
	}
	if j := r.Jobs; j != nil {
		if j.Failed+j.RollingBack > 0 {
			add("jobs", "最近 %d 次变更中失败 %d 次，回退中 %d 次。请优先核对回退进度，再检查失败步骤。", j.Total, j.Failed, j.RollingBack)
		}
		if j.Pending > 0 {
			add("jobs", "%d 次变更正在下发。可稍后复查完成进度，结合节点心跳判断是否受阻。", j.Pending)
		}
	}
	if u := r.Usage; u != nil {
		if u.Rows == 0 {
			add("routes", "本期没有入口计量记录，请确认线路模板已开启入口计量。不能据此判断用量为零。")
		} else if u.Incomplete {
			add("activity", "本期 %d 条入口记录中存在计量缺口，请核对节点计量错误。已记录的字节数仅供参考。", u.Rows)
		}
	}
	return checks
}
