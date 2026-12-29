// Package assistant exposes a small, read-only projection of operational state.
// Keep it independent of controller credentials, specs and arbitrary input text.
package assistant

import (
	"fmt"
	"strings"
	"time"
)

type Topic string

const (
	Overview Topic = "overview"
	Nodes    Topic = "nodes"
	Routes   Topic = "routes"
	Jobs     Topic = "jobs"
	Traffic  Topic = "traffic"
	Health   Topic = "health"
	Quota    Topic = "quota"
)

type Query struct {
	Topic  Topic  `json:"topic"`
	Period string `json:"period,omitempty"`
}

func (q Query) Valid() bool {
	switch q.Topic {
	case Nodes, Jobs, Routes, Health, Quota:
		return q.Period == ""
	case Traffic, Overview:
		switch q.Period {
		case "today", "week", "month", "recent":
			return true
		}
	}
	return false
}

// The browser sends only the first word of each matching group. API clients
// may also submit regular questions, classified using the same vocabulary.
var Keywords = [][]string{
	{"额度", "配额", "quota"},
	{"健康", "定位", "巡检", "health"},
	{"流量", "用量", "计量", "traffic", "usage", "bytes"},
	{"作业", "任务", "变更", "部署", "回滚", "回退", "下发", "失败", "job", "deploy", "rollback"},
	{"线路", "路由", "服务", "监听", "转发", "route", "service", "listener"},
	{"节点", "在线", "离线", "接入", "心跳", "限速", "node", "online", "offline"},
	{"概览", "总览", "全局", "overview"},
	{"今天", "今日", "today"},
	{"近7天", "一周", "7 天", "7天", "七天", "week", "7 days"},
	{"近30天", "30 天", "30天", "三十天", "30 days"},
	{"本月", "这个月", "当月", "month"},
	{"再查", "重新", "刷新", "继续", "上次", "上一个", "对比", "比较", "变化", "差异", "异常", "告警", "建议", "原因", "为什么", "再看", "再来", "again", "compare", "refresh", "change", "why"},
}

func Classify(question string) Query { return Resolve(question, Query{}) }

func Resolve(question string, previous Query) Query {
	s := strings.ToLower(question)
	has := func(key string) bool {
		for _, group := range Keywords {
			if group[0] != key {
				continue
			}
			for _, term := range group {
				if strings.Contains(s, term) {
					return true
				}
			}
		}
		return false
	}
	var period string
	switch {
	case has("今天"):
		period = "today"
	case has("近7天"):
		period = "week"
	case has("近30天"):
		period = "recent"
	case has("本月"):
		period = "month"
	}
	var topic Topic
	switch {
	case has("额度"):
		return Query{Topic: Quota}
	case has("健康"):
		return Query{Topic: Health}
	case has("流量"):
		topic = Traffic
	case has("作业"):
		return Query{Topic: Jobs}
	case has("线路"):
		return Query{Topic: Routes}
	case has("节点"):
		return Query{Topic: Nodes}
	case has("概览"):
		topic = Overview
	case previous.Valid() && (period != "" || has("再查")):
		if period == "" || previous.Topic != Traffic && previous.Topic != Overview {
			return previous
		}
		topic = previous.Topic
	case period != "":
		topic = Traffic
	default:
		topic = Overview
	}
	if period == "" {
		period = "month"
	}
	return Query{topic, period}
}

type NodeCounts struct {
	Total       int `json:"total"`
	Online      int `json:"online"`
	Offline     int `json:"offline"`
	Unenrolled  int `json:"unenrolled"`
	Errors      int `json:"online_with_errors"`
	Limited     int `json:"online_rate_limited"`
	NodeErrors  int `json:"node_errors"`
	MeterErrors int `json:"meter_errors"`
	Diverged    int `json:"diverged"`
	LimitErrors int `json:"limit_errors"`
}
type RouteCounts struct {
	Services  int `json:"services"`
	Disabled  int `json:"disabled"`
	Routes    int `json:"routes"`
	Listeners int `json:"listeners"`
}
type HealthCounts struct {
	Active    int `json:"active_services"`
	Affected  int `json:"affected_services"`
	Unplanned int `json:"without_listeners"`
	Nodes     int `json:"listener_nodes"`
	AtRisk    int `json:"at_risk_nodes"`
}
type QuotaCounts struct {
	Enabled  int `json:"enabled"`
	Excluded int `json:"excluded"`
	Near     int `json:"near_threshold"`
	Missing  int `json:"missing"`
	Gap      int `json:"gap"`
}
type JobCounts struct {
	Total       int `json:"total"`
	Succeeded   int `json:"succeeded"`
	Failed      int `json:"failed"`
	Pending     int `json:"pending"`
	RollingBack int `json:"rolling_back"`
}
type EntryUsage struct {
	Start      string `json:"from_utc"`
	End        string `json:"through_utc"`
	Rows       int64  `json:"rows"`
	RX         uint64 `json:"rx_bytes"`
	TX         uint64 `json:"tx_bytes"`
	Incomplete bool   `json:"incomplete"`
}

func UsageWindow(now time.Time, period string) *EntryUsage {
	end := now.UTC()
	start := end.AddDate(0, 0, 1-end.Day())
	switch period {
	case "today":
		start = end
	case "week":
		start = end.AddDate(0, 0, -6)
	case "recent":
		start = end.AddDate(0, 0, -29)
	}
	return &EntryUsage{Start: start.Format(time.DateOnly), End: end.Format(time.DateOnly)}
}

// Only generated dates, booleans and counts cross the trust boundary. Do not
// add names, identifiers, targets, error strings or raw job histories here.
type Report struct {
	At       time.Time     `json:"at"`
	Revision int64         `json:"revision"`
	Nodes    *NodeCounts   `json:"nodes,omitempty"`
	Routes   *RouteCounts  `json:"routes,omitempty"`
	Jobs     *JobCounts    `json:"recent_jobs,omitempty"`
	Usage    *EntryUsage   `json:"entry_traffic,omitempty"`
	Health   *HealthCounts `json:"health,omitempty"`
	Quota    *QuotaCounts  `json:"quota,omitempty"`
}

func (r Report) Summary() string {
	var lines []string
	if h := r.Health; h != nil {
		lines = append(lines, fmt.Sprintf("已启用 %d 条线路，%d 条关联异常节点，%d 条没有计划监听。承载监听的 %d 个节点中，%d 个离线、待接入或在线异常。\n按当前计划的监听关系去重，含备用节点。关联异常不代表端到端故障，未主动探测。", h.Active, h.Affected, h.Unplanned, h.Nodes, h.AtRisk))
	}
	if q := r.Quota; q != nil {
		lines = append(lines, fmt.Sprintf("已启用调度额度的节点 %d 个，按当前规则预估退出调度 %d 个，接近阈值 %d 个。无记录 %d 个，计量异常 %d 个。\n按各节点 UTC 周期、方向和主机流量计算。接近指达到退出阈值的 80%% 且尚未退出。仅预览，不更新调度。", q.Enabled, q.Excluded, q.Near, q.Missing, q.Gap))
	}
	if n := r.Nodes; n != nil {
		line := fmt.Sprintf("共 %d 个节点，在线 %d 个，离线 %d 个，待接入 %d 个。在线节点中 %d 个上报异常，%d 个处于动态限速。", n.Total, n.Online, n.Offline, n.Unenrolled, n.Errors, n.Limited)
		if n.Offline+n.Errors > 0 {
			line += "请在节点诊断中核对最后心跳和异常状态。"
		}
		lines = append(lines, line)
	}
	if v := r.Routes; v != nil {
		lines = append(lines, fmt.Sprintf("已配置 %d 条线路，其中 %d 条停用。当前计划含 %d 条路径、%d 个监听。", v.Services, v.Disabled, v.Routes, v.Listeners))
	}
	if j := r.Jobs; j != nil {
		line := fmt.Sprintf("最近 %d 次变更中，成功 %d 次，失败 %d 次，下发中 %d 次，回退中 %d 次。", j.Total, j.Succeeded, j.Failed, j.Pending, j.RollingBack)
		if j.Failed+j.RollingBack > 0 {
			line += "请在变更记录中核对失败步骤和回退进度。"
		}
		lines = append(lines, line)
	}
	if u := r.Usage; u != nil {
		line := fmt.Sprintf("入口流量（UTC %s 至 %s）", u.Start, u.End)
		if u.Rows == 0 {
			line += "暂无计量记录。"
		} else {
			line += fmt.Sprintf("接收 %s，发送 %s。", formatBytes(u.RX), formatBytes(u.TX))
			if u.Incomplete {
				line += "部分计量缺失，实际用量可能更高。"
			}
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func formatBytes(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		v /= 1024
		if v < 1024 || unit == "EiB" {
			return fmt.Sprintf("%.2f %s", v, unit)
		}
	}
	return ""
}
