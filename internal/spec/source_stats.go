package spec

// Source statistics are volatile diagnostics. They never enter the usage
// outbox, an assignment, NodeStatus or the accounting batch.
const (
	SourceFeature = "source-stats-v1"
	MaxSourceRows = 512
)

type SourcePolicy struct {
	Session string `json:"session"`
	Ticket  string `json:"ticket"`
}

type SourceRow struct {
	IP       string `json:"ip"`
	Listener string `json:"listener"`
	RX       uint64 `json:"rx"`
	TX       uint64 `json:"tx"`
}

type SourceReport struct {
	Ticket  string      `json:"ticket"`
	Rows    []SourceRow `json:"rows"`
	Limited bool        `json:"limited,omitempty"`
}
