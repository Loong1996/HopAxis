package spec

import "time"

// Resources is a Node's latest host sample. A nil percentage or count means
// unavailable; zero remains a valid reading. Addresses are interface addresses.
type Resources struct {
	AppliedGeneration int64       `json:"applied_generation,omitempty"`
	SampledAt         time.Time   `json:"sampled_at"`
	CPU               *float64    `json:"cpu,omitempty"`
	Memory            *float64    `json:"memory,omitempty"`
	MemoryBytes       uint64      `json:"memory_bytes,omitempty"`
	Disk              *float64    `json:"disk,omitempty"`
	DiskBytes         uint64      `json:"disk_bytes,omitempty"`
	Load              [3]float64  `json:"load"`
	HasLoad           bool        `json:"has_load,omitempty"`
	TCP               *uint64     `json:"tcp,omitempty"`
	UDP               *uint64     `json:"udp,omitempty"`
	Uptime            uint64      `json:"uptime,omitempty"`
	Addresses         []string    `json:"addresses,omitempty"`
	Public            []string    `json:"public,omitempty"`
	Chain             bool        `json:"chain,omitempty"`
	ProbePort         int         `json:"probe_port,omitempty"`
	LinuxTools        *LinuxTools `json:"linux_tools,omitempty"`
}

// LinuxTools reports local executable discovery only. No command is run.
type LinuxTools struct {
	Traceroute   bool `json:"traceroute"`
	MTR          bool `json:"mtr"`
	TraceEnabled bool `json:"trace_enabled,omitempty"`
}

// TraceBinding binds a one-shot route diagnostic to an applied assignment.
type TraceBinding struct {
	Generation int64  `json:"generation"`
	Operation  string `json:"operation"`
	Node       string `json:"node"`
	Listener   string `json:"listener"`
}

const TraceOutputLimit = 8192
const TraceFeature = "observe-trace-v1"

// TraceEndpoint returns only a deterministic forward edge. A chained entry
// can dial its first relay directly, never the selected exit behind it.
func (l Listener) TraceEndpoint(nextID string) string {
	if l.Driver == "external" || l.ExternalProfile != "" || l.WireGuard != "" || l.RelayHop || nextID == "" || (l.Role != "entry" && l.Role != "transit") {
		return ""
	}
	if len(l.RelayChain) > 0 {
		first := l.RelayChain[0]
		if l.Role == "entry" && first.RelayID == nextID && (l.Strategy == "chain-fixed" || l.Strategy == "chain-failover" || l.Strategy == "chain-round_robin" || l.Strategy == "chain-latency") {
			return first.Endpoint
		}
		return ""
	}
	if l.Strategy != "" || len(l.Alternatives) != 0 {
		return ""
	}
	if l.FXP != nil {
		if l.FXP.LinkID == nextID && l.Role == "entry" {
			return l.FXP.Endpoint
		}
		return ""
	}
	if l.Tunnel == nil {
		return l.Target
	}
	if l.Tunnel.RelayID == nextID {
		return l.Tunnel.Endpoint
	}
	return ""
}

// ProbeCommand is only delivered over the authenticated management channel.
// It carries a listener reference so the Node can verify its own active route.
type ProbeCommand struct {
	Trace      *TraceBinding `json:"trace,omitempty"`
	ID         string        `json:"id"`
	Kind       string        `json:"kind"`
	ListenerID string        `json:"listener_id"`
	Endpoint   string        `json:"endpoint,omitempty"`
	NextPort   int           `json:"next_port,omitempty"`
	NextSecret string        `json:"next_secret,omitempty"`
	Receive    bool          `json:"receive,omitempty"`
	Port       int           `json:"port,omitempty"`
	Peer       string        `json:"peer,omitempty"`
	Secret     string        `json:"secret,omitempty"`
	Expires    time.Time     `json:"expires"`
}

type ProbeResult struct {
	Output   string      `json:"output,omitempty"`
	ID       string      `json:"id"`
	Status   string      `json:"status"`
	Error    string      `json:"error,omitempty"`
	Attempts int         `json:"attempts,omitempty"`
	Received int         `json:"received,omitempty"`
	Average  float64     `json:"average_ms,omitempty"`
	Min      float64     `json:"min_ms,omitempty"`
	Max      float64     `json:"max_ms,omitempty"`
	Upload   *Throughput `json:"upload,omitempty"`
	Download *Throughput `json:"download,omitempty"`
}

type Throughput struct {
	Bytes   int64   `json:"bytes"`
	Seconds float64 `json:"seconds"`
	Mbps    float64 `json:"mbps"`
	Loss    float64 `json:"loss_pct"`
	Jitter  float64 `json:"jitter_ms"`
}
