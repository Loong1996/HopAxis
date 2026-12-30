package spec

const AccountSessionFeature = "account-admission-v1"
const AccountLimitFeature = "account-limits-v1"

// Each reply replaces this Node's entire set, including on an empty reply.
// Pool is an opaque key. Neither personal details nor billing data are sent.
type AccountThresholds struct {
	Expires       int64  `json:"expires,omitempty"`
	ActiveSeconds int    `json:"active_seconds,omitempty"`
	ActiveBytes   uint64 `json:"active_bytes,omitempty"`
}

func (t AccountThresholds) Valid(ips int) bool {
	return t.Expires >= 0 && t.Expires <= 253402300799 && t.ActiveSeconds >= 0 && t.ActiveSeconds <= 86400 && t.ActiveBytes <= 1<<40 && (ips > 0 || t.ActiveSeconds == 0 && t.ActiveBytes == 0)
}

type AccountLimit struct {
	AccountThresholds
	MaxIPs         int      `json:"max_ips,omitempty"`
	MaxConnections int      `json:"max_connections,omitempty"`
	Pool           string   `json:"pool"`
	Entries        []string `json:"entries"`
	Paused         bool     `json:"paused,omitempty"`
	BytesPerSecond uint64   `json:"bytes_per_second,omitempty"`
}

// AccountReport is live feedback, never a durable usage/billing sample.
// Include the applied policy and a counter epoch for each shared pool so a
// restart or a dropped reply cannot be interpreted as a zero-rate interval.
type AccountReport struct {
	Pools []AccountSample `json:"pools"`
}

type AccountSample struct {
	AccountThresholds
	MaxIPs         int    `json:"max_ips,omitempty"`
	MaxConnections int    `json:"max_connections,omitempty"`
	IPs            int    `json:"ips,omitempty"`
	Connections    int    `json:"connections,omitempty"`
	Confirmed      int    `json:"confirmed,omitempty"`
	Pool           string `json:"pool"`
	Epoch          string `json:"epoch"`
	Bytes          uint64 `json:"bytes"`
	Entries        int    `json:"entries"`
	Paused         bool   `json:"paused,omitempty"`
	BytesPerSecond uint64 `json:"bytes_per_second,omitempty"`
}
