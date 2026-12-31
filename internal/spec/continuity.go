package spec

import "errors"

// Both peers advertise support before using the new fields. Reports are
// diagnostic only: the controller never accepts amounts from this summary.
const ContinuityFeature = "continuity-v1"
const ContinuityVersion = "v2.6.0"

type OfflinePolicy struct {
	Mode         string `json:"mode"`
	AfterSeconds int    `json:"after_seconds,omitempty"`
	Mbps         int    `json:"mbps,omitempty"`
	// An explicit interval takes precedence over the active metering default.
	CheckpointSeconds int `json:"checkpoint_seconds,omitempty"`
}

func (p OfflinePolicy) Restricted() bool { return p.Mode == "limit" || p.Mode == "stop" }

func (p OfflinePolicy) Validate() error {
	switch p.Mode {
	case "continue":
		if p.AfterSeconds != 0 || p.Mbps != 0 {
			return errors.New("继续转发时无需设置超时或限速")
		}
	case "limit", "stop":
		if p.AfterSeconds < 30 || p.AfterSeconds > 86400 {
			return errors.New("失联等待时间须为 30 至 86400 秒")
		}
		if p.Mode == "limit" && (p.Mbps < 1 || p.Mbps > 1000000) || p.Mode == "stop" && p.Mbps != 0 {
			return errors.New("限速须为 1 至 1000000 Mbit/s，停服时不设置速率")
		}
	default:
		return errors.New("请选择继续、限速或暂停入口")
	}
	switch p.CheckpointSeconds {
	case 0, 1, 2, 5:
		return nil
	}
	return errors.New("计量落盘周期须为 1、2 或 5 秒")
}

func (l Listener) DirectNAT() bool {
	return l.Driver == "nftables" || l.Driver == "iptables"
}

type UsageQueue struct {
	At                int64         `json:"at"`
	LastAck           int64         `json:"last_ack,omitempty"`
	Rows              int64         `json:"rows"`
	Batches           int64         `json:"batches"`
	EntryBytes        uint64        `json:"entry_bytes"`
	TransitBytes      uint64        `json:"transit_bytes"`
	HostBytes         uint64        `json:"host_bytes"`
	Inflight          bool          `json:"inflight,omitempty"`
	Gap               bool          `json:"gap,omitempty"`
	Policy            OfflinePolicy `json:"policy"`
	Restricted        bool          `json:"restricted,omitempty"`
	CheckpointSeconds int           `json:"checkpoint_seconds"`
}

func (q UsageQueue) Valid() bool {
	return q.At > 0 && q.LastAck >= 0 && q.Rows >= 0 && q.Rows <= 1<<40 && q.Batches >= 0 && q.Batches <= q.Rows &&
		(q.Batches == 0) == (q.Rows == 0) && (!q.Inflight || q.Rows > 0) &&
		(!q.Restricted || q.Policy.Restricted()) && q.Policy.Validate() == nil &&
		(q.CheckpointSeconds == 1 || q.CheckpointSeconds == 2 || q.CheckpointSeconds == 5)
}
