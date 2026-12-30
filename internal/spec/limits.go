package spec

import (
	"errors"
	"regexp"
	"time"
)

const FilterFeature = "protocol-filter-v1"
const ResponseFilterFeature = "protocol-response-v1"
const NICLimitFeature = "nic-limit-v1"

// DynamicLimit normally measures application writes per direction. Selecting
// one interface opts into a shared, bidirectional forwarding budget driven by
// that interface's counters, independently of the traffic chart selection.
type DynamicLimit struct {
	TriggerMbps    int    `json:"trigger_mbps"`
	LimitMbps      int    `json:"limit_mbps"`
	ReleaseMbps    int    `json:"release_mbps"`
	TriggerSeconds int    `json:"trigger_seconds"`
	ReleaseSeconds int    `json:"release_seconds"`
	Interface      string `json:"interface,omitempty"`
	Direction      string `json:"direction,omitempty"` // tx (default), rx, max
	BurstMS        int    `json:"burst_ms,omitempty"`
	StepMbps       int    `json:"step_mbps,omitempty"`
}

type NodeLimits struct {
	BlockHTTP      bool          `json:"block_http,omitempty"`
	BlockTLS       bool          `json:"block_tls,omitempty"`
	BlockSOCKS     bool          `json:"block_socks,omitempty"`
	InspectReply   bool          `json:"inspect_reply,omitempty"`
	HandshakeMS    int           `json:"handshake_ms,omitempty"`
	Dynamic        *DynamicLimit `json:"dynamic,omitempty"`
	MaxIPs         int           `json:"max_ips,omitempty"`
	MaxConnections int           `json:"max_connections,omitempty"`
}

func (n *NodeLimits) Filtering() bool      { return n != nil && (n.BlockHTTP || n.BlockSOCKS || n.BlockTLS) }
func (n *NodeLimits) ExtendedFilter() bool { return n != nil && (n.InspectReply || n.HandshakeMS != 0) }
func (n *NodeLimits) UsesNIC() bool {
	return n != nil && n.Dynamic != nil && n.Dynamic.Interface != ""
}

// Clone keeps a planned or running policy independent of later catalog edits.
func (n *NodeLimits) Clone() *NodeLimits {
	if n == nil {
		return nil
	}
	out := *n
	if n.Dynamic != nil {
		d := *n.Dynamic
		out.Dynamic = &d
	}
	return &out
}

var limitInterface = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,14}$`)

// ServiceLimits are evaluated separately at each client's entry Node.
// The multiplier is in thousandths. Zero is the default (1:1).
type ServiceLimits struct {
	ProductRate
	Bonus           *BonusPolicy `json:"bonus,omitempty"`
	MaxIPs          int          `json:"max_ips,omitempty"`
	MaxConnections  int          `json:"max_connections,omitempty"`
	ExpiresAt       string       `json:"expires_at,omitempty"`
	QuotaBytes      uint64       `json:"quota_bytes,omitempty"`
	Direction       string       `json:"direction,omitempty"` // total, upload, download, max
	Reset           string       `json:"reset,omitempty"`     // never, daily, weekly, monthly (UTC)
	ResetDay        int          `json:"reset_day,omitempty"` // day of month, clamped to short months
	MultiplierMilli int          `json:"multiplier_milli,omitempty"`
}

type LimitReport struct {
	ReplyDenied     uint64          `json:"reply_denied,omitempty"`
	HTTPDenied      uint64          `json:"http_denied,omitempty"`
	TLSDenied       uint64          `json:"tls_denied,omitempty"`
	SOCKSDenied     uint64          `json:"socks_denied,omitempty"`
	Unclassified    uint64          `json:"unclassified,omitempty"`
	NIC             *NICLimitReport `json:"nic,omitempty"`
	UploadLimited   bool            `json:"upload_limited"`
	DownloadLimited bool            `json:"download_limited"`
	Connections     int             `json:"connections"`
	IPs             int             `json:"ips"`
	Entries         []LimitUsage    `json:"entries,omitempty"`
	Error           string          `json:"error,omitempty"`
}

type NICLimitReport struct {
	Interface  string `json:"interface"`
	Direction  string `json:"direction"`
	RXRate     uint64 `json:"rx_rate"` // bytes per second
	TXRate     uint64 `json:"tx_rate"`
	CapMbps    int    `json:"cap_mbps"`
	BurstBytes int    `json:"burst_bytes"`
	State      string `json:"state"` // sampling, normal, reducing, limited, recovering, degraded
	Error      string `json:"error,omitempty"`
}

type LimitUsage struct {
	ProductLimited bool   `json:"product_limited,omitempty"`
	ProductBPS     uint64 `json:"product_bps,omitempty"`

	Bonus       *BonusReport `json:"bonus,omitempty"`
	ServiceID   string       `json:"service_id"`
	Connections int          `json:"connections"`
	IPs         int          `json:"ips"`
	UsedBytes   uint64       `json:"used_bytes"`
	Paused      string       `json:"paused,omitempty"` // expired, quota, storage
	NextReset   string       `json:"next_reset,omitempty"`
}

func validateSessionCaps(ips, conns int) error {
	if ips < 0 || ips > 36864 || conns < 0 || conns > 36864 {
		return errors.New("来源 IP 和连接数须在 0–36864 之间")
	}
	return nil
}
func (n *NodeLimits) Validate() error {
	if n == nil {
		return nil
	}
	if n.ExtendedFilter() && (!n.Filtering() || n.HandshakeMS != 0 && (n.HandshakeMS < 100 || n.HandshakeMS > 3000)) {
		return errors.New("请先选择拦截协议，检查窗口可留空或设为 100–3000 毫秒")
	}
	if err := validateSessionCaps(n.MaxIPs, n.MaxConnections); err != nil {
		return err
	}
	if d := n.Dynamic; d != nil {
		if d.TriggerMbps > 1000000 || d.TriggerMbps <= d.LimitMbps || d.LimitMbps <= d.ReleaseMbps || d.ReleaseMbps < 0 {
			return errors.New("动态带宽须满足 0 ≤ 解除值 < 临时限速 < 触发值 ≤ 1000000 Mbit/s")
		}
		if d.TriggerSeconds < 1 || d.TriggerSeconds > 86400 || d.ReleaseSeconds < 1 || d.ReleaseSeconds > 86400 {
			return errors.New("动态限速观察时间须在 1–86400 秒之间")
		}
		if n.UsesNIC() {
			if !limitInterface.MatchString(d.Interface) || d.Interface == "lo" {
				return errors.New("请选择一张有效的非回环网卡")
			}
			switch d.Direction {
			case "", "tx", "rx", "max":
			default:
				return errors.New("网卡方向须为 tx、rx 或 max")
			}
			if d.BurstMS < 0 || d.BurstMS > 100 {
				return errors.New("网卡限速的突发时间须为 1–100 毫秒，0 表示默认值")
			}
			if d.StepMbps < 0 || d.StepMbps > d.TriggerMbps-d.LimitMbps {
				return errors.New("每步调节量不得超过触发值与临时上限之差，0 表示自动")
			}
		} else if d.Direction != "" || d.BurstMS != 0 || d.StepMbps != 0 {
			return errors.New("设置采样方向、突发时间或调节量前，请先选择反馈网卡")
		}
	}
	return nil
}

func (s *ServiceLimits) Validate() error {
	if s == nil {
		return nil
	}
	if err := s.ProductRate.Validate(); err != nil {
		return err
	}
	if err := validateSessionCaps(s.MaxIPs, s.MaxConnections); err != nil {
		return err
	}
	if s.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, s.ExpiresAt); err != nil {
			return errors.New("有效期需要包含时区的 RFC3339 时间")
		}
	}
	if err := s.Bonus.Validate(s.QuotaBytes, s.MultiplierMilli); err != nil {
		return err
	}
	if s.QuotaBytes == 0 {
		if s.Direction != "" || s.Reset != "" || s.ResetDay != 0 || s.MultiplierMilli != 0 {
			return errors.New("设置统计方向、重置周期或倍率前请先指定额度")
		}
		return nil
	}
	if s.QuotaBytes > (1<<53)-1 {
		return errors.New("额度超过控制台可精确表示的字节数")
	}
	if s.MultiplierMilli < 0 || s.MultiplierMilli > 1000000 {
		return errors.New("倍率应在 0.001–1000 之间，0 表示默认值 1")
	}
	switch s.Direction {
	case "", "total", "upload", "download", "max":
	default:
		return errors.New("未知的额度统计方向")
	}
	switch s.Reset {
	case "", "never", "daily", "weekly", "monthly":
	default:
		return errors.New("未知的额度重置周期")
	}
	if s.ResetDay < 0 || s.ResetDay > 31 || s.ResetDay != 0 && s.Reset != "monthly" {
		return errors.New("仅按月重置支持指定 1–31 日")
	}
	return nil
}
