package spec

const (
	RouteHealthFeature = "route-health-v1"
	MaxFlowRows        = 96
)

// FlowRow is a non-billing counter snapshot for one actual listener. No
// addresses, requests, packet contents, arbitrary messages or credentials.
type FlowRow struct {
	ID          string `json:"id"`
	Network     string `json:"network"`
	Epoch       int64  `json:"epoch"`
	Active      uint64 `json:"active,omitempty"`
	Opened      uint64 `json:"opened,omitempty"`
	Ready       uint64 `json:"ready,omitempty"`
	Long        uint64 `json:"long,omitempty"`
	LongestMS   uint64 `json:"longest_ms,omitempty"`
	Up          uint64 `json:"up,omitempty"`
	Down        uint64 `json:"down,omitempty"`
	UpPackets   uint64 `json:"up_packets,omitempty"`
	DownPackets uint64 `json:"down_packets,omitempty"`
	Dropped     uint64 `json:"dropped,omitempty"`
	ACL         uint64 `json:"acl,omitempty"`
	Limited     uint64 `json:"limited,omitempty"`
	Capacity    uint64 `json:"capacity,omitempty"`
	Protocol    uint64 `json:"protocol,omitempty"`
	Dial        uint64 `json:"dial,omitempty"`
	Timeouts    uint64 `json:"timeouts,omitempty"`
	Setup       uint64 `json:"setup,omitempty"`
	Empty       uint64 `json:"empty,omitempty"`
	FirstUS     uint64 `json:"first_us,omitempty"`
	DialUS      uint64 `json:"dial_us,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	ErrorAt     int64  `json:"error_at,omitempty"`
}
type FlowRuntime struct {
	Heap       uint64 `json:"heap"`
	RSS        uint64 `json:"rss,omitempty"`
	FDs        int    `json:"fds,omitempty"`
	Goroutines int    `json:"goroutines"`
	Queue      int64  `json:"udp_queue"`
	TCP        int    `json:"tcp"`
	UDP        int    `json:"udp"`
}
type FlowReport struct {
	Rows    []FlowRow    `json:"rows,omitempty"`
	Runtime *FlowRuntime `json:"runtime,omitempty"`
	Capture *FlowCapture `json:"capture,omitempty"`
}
type FlowRequest struct {
	Generation int64    `json:"generation"`
	Listeners  []string `json:"listeners"`
	Until      int64    `json:"until"`
	// Empty during normal diagnostics. The only way to observe a rejected
	// address is a temporary grant to one authenticated administrator.
	Ticket string `json:"ticket,omitempty"`
}
type FlowCapture struct {
	Ticket   string `json:"ticket"`
	Listener string `json:"listener"`
	IP       string `json:"ip"`
	Network  string `json:"network"`
	At       int64  `json:"at"`
}
