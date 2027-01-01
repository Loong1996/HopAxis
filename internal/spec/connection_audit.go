package spec

// Private Node reports. They must not be added to state, general-purpose
// support logs, subscriptions, or a customer's usage and billing batches.
const AuditCollect = "connection-audit-lease-v1"
const AuditFeature = "connection-audit-v1"
const AuditPath = "/api/v2/node/connection-audit"

type ConnectionEvent struct {
	Session  string `json:"session"`
	Phase    string `json:"phase"`
	Start    int64  `json:"start_ms"`
	At       int64  `json:"at_ms"`
	Last     int64  `json:"last_ms,omitempty"`
	Revision int64  `json:"revision"`
	Listener string `json:"listener"`
	Protocol string `json:"protocol"`
	Peer     string `json:"peer"`
	Declared string `json:"declared,omitempty"`
	Local    string `json:"local"`
	Outbound string `json:"outbound,omitempty"`
	Remote   string `json:"remote,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Up       uint64 `json:"up,omitempty"`
	Down     uint64 `json:"down,omitempty"`
}

const AuditWireFeature = "audit-binary-v2"
const AuditBinaryType = "application/vnd.hopaxis.audit-v2"
const AuditReadPath = "/api/v2/node/audit-read"

type AuditLease struct {
	Services  []string   `json:"services,omitempty"`
	Local     bool       `json:"local,omitempty"`
	Months    int        `json:"months,omitempty"`
	LimitKbps int        `json:"limit_kbps,omitempty"`
	Query     *AuditRead `json:"query,omitempty"`
}
type AuditRead struct {
	ID       string  `json:"id"`
	Deadline int64   `json:"deadline"`
	Action   string  `json:"action"`
	Filter   []byte  `json:"filter,omitempty"`
	Ref      string  `json:"ref,omitempty"`
	IDs      []int64 `json:"ids,omitempty"`
}
type AuditUpload struct {
	Stream     string            `json:"stream,omitempty"`
	First      uint64            `json:"first,omitempty"`
	Causes     map[string]uint64 `json:"causes,omitempty"`
	OldestMS   int64             `json:"oldest_ms,omitempty"`
	Sent       uint64            `json:"sent,omitempty"`
	LocalBytes int64             `json:"local_bytes,omitempty"`
	LocalCount int64             `json:"local_count,omitempty"`
	Local      bool              `json:"local,omitempty"`
	Fault      bool              `json:"fault,omitempty"`

	Batch  string            `json:"batch,omitempty"`
	Events []ConnectionEvent `json:"events,omitempty"`
	Lost   uint64            `json:"lost,omitempty"`
	Queued int               `json:"queued"`
	Mode   string            `json:"mode,omitempty"`
}
type AuditAck struct {
	Enabled  bool   `json:"enabled"`
	Received string `json:"received,omitempty"`
}
